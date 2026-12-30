# 本地作业检查点

`internal/checkpoint` 只记录顺序作业的进度和成功回执，重启时给出逐步恢复建议。它不执行任务、不发网络请求，也不改变对话服务的重启策略。作业成功和资源释放由上层分别判断。

## 最小示例

在仓库根目录执行 `go test -p 2 ./internal/checkpoint -run '^ExampleStore_Recover$' -v -count=1`。完整可运行的 [Go 示例](example_test.go) 在临时目录模拟中断、重开和第二次尝试。

以下节选用于已获得本地绝对路径 `dir` 和上下文 `ctx` 的函数。包路径为 `personal.assistant/settings/internal/checkpoint`。示例中的作业和回执均为虚构数据。

```go
store, err := checkpoint.Open(dir)
if err != nil {
    return err
}
defer store.Close()

job := checkpoint.Job{Owner: 21, Project: "demo", Task: "demo-job", InputVersion: "v1"}
plan := []checkpoint.Step{
    {ID: "read", Policy: checkpoint.Safe},
    {ID: "send", Policy: checkpoint.External},
}
if err := store.Register(ctx, job, plan); err != nil {
    return err
}
ok, err := store.Start(ctx, job, "read", 1)
if err != nil {
    return err
}
if ok {
    if err := store.Progress(ctx, job, "read", 1, 60); err != nil {
        return err
    }
    // 本地模拟已校验产物，记录对应的回执编号。
    if err := store.Complete(ctx, job, "read", 1, "demo-file-1"); err != nil {
        return err
    }
}
states, err := store.Recover(ctx, job)
if err != nil {
    return err
}
for _, step := range states {
    fmt.Println("demo", step.ID, step.Action, step.Latest().Progress)
}
return nil
```

空库首次运行打印以下结果。无回执的外部步骤停在人工处理阶段。

```text
demo read reuse 100
demo send review 0
```

## 接入与恢复

1. 从可信身份取正整数 `Owner`，核实项目和任务归属。用 `Owner + Project + Task + InputVersion` 定位作业。不同输入版本互不继承。新建作业时用 `Register` 固定步骤顺序、唯一 ID 和策略。相同计划可重复登记，改变顺序、增删步骤或改变策略会返回 `ErrConflict`。
2. 重启后打开原目录，以原作业键调用 `Recover`。遇到 `ErrNotFound` 先查明目录、身份和版本，不用空记录替代丢失的历史。返回值按计划排序，每步 `Attempts` 保留各次尝试的最后进度、回执编号和 Unix 秒 `Updated`。`Latest()` 在未开始时返回零值。
3. 按下表处理当前步骤。任一时刻至多有一个 `run` 或 `review`。只在领取结果为 `(true, nil)` 后执行。相同尝试重复领取返回 `(false, nil)`。写入报错时暂停，重新核对已提交状态。
4. 进度用 `Progress` 写入 0–100 的整数。相同值可重放，同一次尝试不能回退。100% 仍需回执。校验产物或业务结果后，按原步骤和尝试号调用 `Complete`。相同回执幂等，替换回执或完成后再写进度会被拒绝。每次完成后重新读取状态。

| Action | 调用方处理 |
| --- | --- |
| `Reuse` | 复用已核验回执，保留原尝试号。不能再次领取。 |
| `Run` | 仅限 `Safe`。确认旧执行者已停、成果可用且满足授权、预算和时限，再用 `Start` 登记尝试。 |
| `Review` | 仅限 `External`。未开始时须先取得明确授权，调用 `StartExternal` 持久化意图。已开始但无回执时，人工核实原业务记录，确认成功后按原尝试号补录 `Complete`。结果不明时保持暂停。 |
| `Wait` | 前序步骤尚未成功，不能越序领取。 |

尝试号为调用方分配的正整数。同一次作业执行的多个步骤可以共用尝试号，后续步骤不能退回更早的编号。中断的安全步骤用更大编号重新领取，新进度从零开始。旧尝试的迟到结果返回 `ErrConflict`，由上层记录异常。外部步骤不能靠递增尝试号重发，若人工确认从未生效且确需重做，由上层另行审批新任务。

## 持久化与边界

- 使用项目现有 SQLite 驱动。向 `Open` 提供服务端控制的本地私有绝对目录，不接受相对路径或 UNC 路径。仅使用独立的 `checkpoints.sqlite` 及其 SQLite 辅助文件。身份、步骤 ID 和回执编号均作为数据存储，不参与文件命名。字符串标识须为 1–256 字节的有效 UTF-8，无首尾空白和控制字符。只存脱敏编号，避免写入凭据、正文或原始回执。
- 每次变更先在 SQLite 写事务中核对计划和历史，提交后才返回成功。启用 `synchronous=FULL`。恢复读取一致快照。按作业读取全部尝试，适用于本地小型顺序计划。备份前停写并关闭库，或使用 SQLite 一致性备份。
- 空库初始化为 `user_version=1`，已有 v1 记录可续写。未知版本、非空无版本库、缺少策略或违反执行顺序的历史会阻止恢复。基线没有旧检查点契约，兼容测试使用独立构造的 v1 数据和模拟旧应用库。
- 用 `errors.Is` 判断 `ErrInvalid`（输入无效）、`ErrNotFound`（无此作业或步骤）、`ErrConflict`（冲突或乱序）、`ErrReview`（需核对外部步骤）、`ErrIncompatible`（不支持的历史）。存储和上下文错误向上返回。遇到任何错误都不要发起动作。
- 调用方负责身份验证、旧执行者停机确认、尝试号分配、外部业务唯一号与回执核验。进度只供展示。检查点不保存进程、文件内容或资源释放证明，不保证外部系统恰好执行一次。

## 离线验证

```text
go test -p 2 ./internal/checkpoint -count=1
go test -p 2 ./internal/checkpoint -run '^TestPowerLoss$' -count=1 -v
```

`TestPowerLoss` 在临时库写入意图和进度后，让子进程在成功回执所在事务提交前退出。父进程重新打开带回滚日志的库并检查恢复状态。该测试模拟进程中断，未覆盖硬件掉电或磁盘控制器故障。
