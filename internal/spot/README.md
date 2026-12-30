# 离线竞价云机演示

`cmd/spotdemo` 只修改指定目录的 `spot-demo.sqlite`。它用三份虚构输入模拟一个任务，没有云 SDK、外部请求、命令执行入口或真实凭据。普通对话不会调用它。

## 从仓库根目录复现

以下 PowerShell 命令为每种情景分配一个独立目录。在同一目录重跑同一情景，将按原请求 ID 续跑或返回已保存的结果。新建目录可从头演示。

```powershell
go test -p 2 ./internal/spot ./cmd/spotdemo
$root = Join-Path ([IO.Path]::GetTempPath()) ("spotdemo-" + [guid]::NewGuid().ToString("N"))
foreach ($s in 'success','cancel','preempt','lost-reply','over-budget','cleanup-failed') {
    go run -p 2 ./cmd/spotdemo -scenario $s -dir (Join-Path $root $s) -json
}
```

省略 `-json` 可查看逐条事件，省略 `-scenario` 默认运行 `success`。`-dir` 必填，请使用独立可写的本地临时目录。程序退出码 0 表示已得到情景结果，包含预期的预算拦截和清理失败。参数错误返回 2，账本错误、名额占用或冻结导致无法推进时返回 1。

| 情景 | result | release_status | 重点观察 |
| --- | --- | --- | --- |
| success | succeeded | released | 三份检查点，一份成果，核实退还 |
| cancel | cancelled | released | 首份完成即取消，保留已发生费用 |
| preempt | succeeded | released | 第二份后中断，旧机释放后第二次尝试只处理第三份 |
| lost-reply | succeeded | released | 按唯一匹配租约认领原实例，只有一个采购意图 |
| over-budget | blocked | not_created | 10 分预算低于 30 分预留，零创建、零费用 |
| cleanup-failed | succeeded | cleanup_failed | 成果已校验，退还遭拒，冻结新建并保留 30 分 |

JSON 的 `simulated` 固定为 true。`state` 是调度状态，`result` 是工作结果，`released` 仅在明确核实已释放后为 true。未创建实例时也可通过 `release_status` 识别。`events` 按任务内的 `seq` 排序，`at` 为 Unix 秒，`done` 是已校验输入数。`attempts` 保存每次意图、报价、绑定与释放时间。重放不追加事件。

## 最小 Go 示例

在本仓库内导入 `personal.assistant/settings/internal/spot`，传入专用目录。仅 `RunDemo` 自动提供模拟审批。

```go
func demo(dir string) (spot.Job, error) {
    ledger, err := spot.Open(dir)
    if err != nil {
        return spot.Job{}, err
    }
    defer ledger.Close()
    return ledger.RunDemo("preempt")
}
```

需要逐步测试时，用 `DemoPlan` 取得计划并在 `Submit` 前指定唯一的 `RequestID`。用同一份计划执行 `Approve`，再按 ID 调用 `Step`。可随时通过 `Get` 读取，通过 `Cancel` 请求取消。取消后尚在 `releasing` 时仍需调用 `Step` 核实退还。关闭并重新打开账本后，用同一 ID 继续操作。没有后台计时器。

同目录只允许一个计费名额，创建结果未知、退还待查和恢复期间保持占用。出现 `cleanup_failed` 时，新购返回 `ErrFrozen`。在 Go 端显式调用 `RetryCleanup(id)` 模拟权限恢复，再执行 `Step(id)` 核实。归属缺失、冲突或终态不明时继续冻结。命令行不会自动解冻。

## 时间与费用

- 以本机 Unix 时间和账本虚拟时钟的较大值推进。模拟启动、每份输入和退还复查分别推进 30、60、30 秒。报价有效 60 秒，只接受批准的 CPU 竞价组合，最多检查三个模拟可用区。
- 单任务时限 900 秒，留 60 秒收尾，最多恢复一次，共用原截止时间和预算。每小时含盘 120 分，累计所有尝试的分秒乘积后除以 3600 并向上取整。费用为模拟估算，未对接账单。
- 单任务、UTC 日、UTC 月上限分别为 100、500、5000 分。`reserved_fen` 是含已发生部分的整笔占用，不能与 `cost_fen` 相加。未解决的预留跨期保留，结束后按最后事件所在账期计入估算。
- 账本使用工程已有的 SQLite 驱动。每次状态推进在同一写事务中保存完整演示快照，适用于小规模本地复现。请勿接入线上调度、密钥库或用户数据。
