# 随行助手 · 离线预算账本

本包只记录调用方给出的**模拟金额**。所有金额均为整数分，所有时间均为调用方传入的 Unix 秒。账项和余额返回 `Simulated=true`。包内没有价格表、查价、采购、模型调用或线上路由。

## 最小复现

在工程根目录使用现有 Go 工具链和已缓存的依赖运行以下命令。

```powershell
go test -p 2 ./internal/budget -run '^ExampleLedger$' -v -count=1
go test -p 2 ./internal/budget -count=1
```

[可执行示例](example_test.go) 使用单连接内存 SQLite。模拟日限额 100 分、月限额 300 分。Go 会逐行核对示例输出。

```text
模拟 reserve 变动 +80 分，日剩余 20 分
模拟 estimate 变动 -35 分，日剩余 55 分
模拟 settle 变动 -6 分，日剩余 61 分
```

## 接入与输入输出

使用 `personal.assistant/settings/internal/budget`。调用方按示例引入工程已有的 SQLite 驱动和嵌入资源，负责打开、配置和关闭专用测试数据库。`:memory:` 需设置 `db.SetMaxOpenConns(1)`。需要恢复时请使用临时目录中的文件库。

| 调用 | 输入和结果 |
| --- | --- |
| `New(ctx, db)` | 创建或复用 `budget_limits`、`budget_events` 及索引，返回账本。重新打开同一文件不会重置额度和账项。 |
| `SetLimits(ctx, userID, limits)` | 写入该用户的 `DailyCents` 和 `MonthlyCents`。零额度阻止新增预留，负数无效。未配置时返回 `ErrNoLimits`。调整限额保留原有占用。 |
| `Apply(ctx, at, event)` | 返回 `Entry` 和错误。成功时 `DeltaCents` 为本次占用变化，`At` 为首次处理时间，`BookedAt` 为账期归属时间。 |
| `Balance(ctx, userID, at)` | 返回 `Day` 和 `Month` 两个账期，分别列出限额、预留、暂估、结算。调用 `RemainingCents()` 取得剩余额度。 |
| `History(ctx, key)` | 按提交顺序列出该尝试已落库的决定，包含额度拒绝。没有记录时返回空切片。 |
| `Pending(ctx, userID)` | 列出该用户仍在预留或待出账的尝试，供重启后逐项核对。不会触发任务重跑。 |

`Event.Key` 由正整数 `UserID` 和非空字符串 `ProjectID`、`TaskID`、`AttemptID` 组成。用户身份和项目归属由调用方核验。一个用户的全部项目和重试共用日、月限额。新的执行尝试使用新的尝试号。

## 入账规则

`Event.Cents` 始终填写该尝试的**新总额**。每个尝试只保留一笔当前占用，旧记录仍可查。

| `Kind` | 允许的上一步 | 作用 |
| --- | --- | --- |
| `Reserve` | 尚无成功预留 | 预留正数金额，日、月两项额度都足够才通过。 |
| `Estimate` | `Reserve` | 任务结束后以已发生的暂估总额替换预留。 |
| `Settle` | `Estimate` 或 `Reserve` | 用模拟账单总额替换暂估或直接结算预留。 |
| `Correct` | `Settle` 或 `Correct` | 用新账单总额校正已结算金额，支持上调、下调和归零。 |
| `Release` | `Reserve` | 仅在确认无费用时传 0，释放全部预留。已产生费用时用暂估或结算。 |

- 按 UTC 自然日和自然月计算。未解除的预留跨日、跨月继续占用新账期额度。暂估归入首次暂估日，直接结算归入首次结算日。迟到的账单和校正沿用原费用账期。查询旧账期显示按当前限额和最新校正计算的结果。审计原始决定请查 `History`。
- 剩余额度等于限额减去预留、暂估和结算之和。仅新增预留受限额拦截。已发生的费用如实入账，超支或调低限额可使余额为负。资源退还与账本释放独立，退还待核实时保留预留，退还已确认也要保留待结算费用。
- 用项目锁定的 `go-sqlite3` 驱动，`sql.LevelSerializable` 在读余额前获取 SQLite 写锁。额度检查、替换、事件记录在同一个事务中完成。金额合计超出 `int64` 会返回 `ErrOverflow` 并回滚。
- 用户内以 `Event.ID` 去重。相同四级键、类型和金额重放时返回原决定及 `Replayed=true`，传入的处理时间可变化。不同内容复用 ID 返回 `ErrConflict`。新增预留超额返回 `ErrInsufficient`，`DeniedBy` 为 `day` 或 `month`，两者都不足时先报日限。拒绝结果也会持久化。额度恢复后重新申请须使用新事件 ID。
- 仅首次预留成功且 `Replayed=false` 时允许调用方继续模拟流程。响应丢失时用原 ID 重试并核对任务状态。输入错误、非法状态转换和时间倒退分别返回 `ErrInvalid`、`ErrTransition`、`ErrClock`，不消耗事件 ID。时间范围为 0 至 253402300799 秒。新预留不得早于该用户最近的成功入账时间，后续事件不得早于本次尝试的上一笔。
- [并发和恢复测试](persistence_test.go) 通过两个独立连接池访问同一临时文件，并用关闭重开验证恢复。[账本测试](ledger_test.go) 覆盖跨年、迟到结算、限额、校正、隔离、乱序和溢出。验证范围限于本机离线模拟。
