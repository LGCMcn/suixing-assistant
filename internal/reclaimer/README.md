# 超时回收与核对模拟

`reclaimer` 只读调用方给出的虚构快照，在内存中返回退还建议和核对记录。包内没有网络、云 SDK、凭据、计时器、购机或退还执行入口。`Simulated` 必须为 `true`。结果只描述资源，不能推断任务成功、费用结清或允许新购机。

## 最小复现

在工程根目录运行以下命令。测试只使用标准库与本目录的虚构样例。

```powershell
go test -p 2 ./internal/reclaimer -count=1
go test -p 2 ./internal/reclaimer -run '^(ExampleInspector_Inspect|TestJSONPlan|TestBurst)$' -count=1 -v
```

[完整 Go 示例](example_test.go) 从 [输入 JSON](testdata/expired.json) 读取一台恰好到期的竞价实例。`TestJSONPlan` 会逐字节对照格式化后的 [输出 JSON](testdata/plan.json)。配置范围由模拟场景独立给定，同一场景复用同一个 `Inspector`。

```go
scope := reclaimer.Scope{
    Account: "lab-account", Region: "lab-east", Network: "lab-net",
    Project: "demo", Deployment: "demo-a",
}
patrol := reclaimer.New(scope)
first := patrol.Inspect(s)  // s 是已解码的 reclaimer.Snapshot
again := patrol.Inspect(s)  // again.Replay 为 true，Records 为空
```

首轮计划的 `Records` 如下。`FreezePurchases` 为 `true`，`Alerts` 包含 `expired_unreleased`。下次提供更新的完整库存，若仍在运行就转入核查，若明确为 `RELEASED` 才按终态确认。

```json
[
  {
    "Attempt": "try-1",
    "InstanceID": "vm-1",
    "Decision": "suggest_return",
    "Status": "releasing",
    "Reason": "lease_expired"
  }
]
```

## 输入与信任范围

所有时间都是整数 Unix 秒。`Now` 表示本轮模拟时钟，`ObservedAt` 表示这批库存的采集时刻，`LastPatrolAt` 表示独立巡检上次成功时间。示例用相同的两只时钟，场景可分别设置。

| 字段 | 核对方式 |
| --- | --- |
| `Role.Scope` | 账号、地域、专用网络、项目、部署逐项精确匹配预设 `Scope`。空值和通配符 `*` 不授予权限。 |
| `Role` | `CanList`、`CanReadLeases`、`CanRecord` 缺一就冻结并停止本轮判断。缺 `CanReturn` 仍可核对终态，禁止产生退还建议。 |
| `Complete` | 仅当范围内的所有分页及租约均齐备时为真。空清单传 `[]`。省略、`null`、局部清单或无权限均不能证明已释放。 |
| `Leases[]` | 每个 `Attempt` 唯一，对应一个范围、镜像、闭区间 `[CreateFrom, CreateUntil]` 和固定的 `ExpiresAt`。已绑定的 `InstanceID` 必须一致。`Return` 可取空串、`pending`、`lost-reply`、`failed`。 |
| `Inventory[]` | 核对 `ID`、账号、地域、网络、`Tags.Project/Deployment/Attempt`、`Image`、`CreatedAt` 和 `ChargeType=SPOTPAID`。`State` 为虚构库存状态。`HeartbeatAt` 为任务最近心跳，0 表示缺失。 |

创建回执丢失时，`InstanceID` 可为空。只有唯一匹配的库存能补全绑定，后续不能换机或延长租期。已知外部项目的库存不进入计划。若它与本项目记录共用一个 ID，则阻断该记录的认领与缺失证明。缺标签、无租约、绑定冲突和重复候选均触发告警。

## 输出与复查

`Plan.Records` 按尝试号、实例 ID 和原因排序。`Status` 沿用 R01 资源状态，`Reason` 标出依据。`Alerts` 是去重后的告警原因。`FreezePurchases` 表示建议暂停新购机，仍可核对已存在的资源。

| Decision | 含义与处理 |
| --- | --- |
| `wait` | 尚未到期，实例运行中且心跳正常。 |
| `verify` | 需核查。连续 30 秒无任务心跳、时间跨过截止边界、单次缺失、退还待确认等均保持占用。丢失退还回执时报告 `cleanup_failed`，保留核查状态。 |
| `suggest_return` | 归属唯一、权限完整、两个时间均已到期，且未见在途或历史建议。`releasing` 仅表示模拟清理阶段。 |
| `released` | 归属核实后看到明确终态 `RELEASED`，或已绑定 ID 在创建窗口结束后连续两次从更新的完整清单中消失。 |
| `alert` | 归属不明、租约变化、权限拒绝、退还失败、已释放实例重新出现等情况都需保留证据。 |

- `STOPPED`、`SHUTDOWN` 和 `TERMINATING` 都不能证明释放。前两者过期后仍需清理，后者只复查。退还丢确认后，即使后续省略回执也不会再提议。实例重新出现会撤销旧确认，需重新核实。
- 独立巡检无心跳、上次成功距今达到 360 秒或时间在未来时，暂停新购机，仍可给出到期清理建议。任务心跳不改变租约。两只时钟相差超过 30 秒时冻结本轮，等待可信快照。
- 每个 `ObservedAt` 代表一份不可变的完整快照。相同时间的并发重放返回 `Replay=true` 和空记录，不增加缺失次数。调用方保留首轮记录。更早的库存及不完整快照会中断连续缺失计数。更新证据时应递增采集时间。
- `TestBurst` 用 8,192 条混合库存与 64 次并发巡检检查重放、跨项目隔离、顺序独立、下一轮新到期资源及去重。历史仅在单个 `Inspector` 生命周期内有效，重启恢复、跨进程协调、真实云权限及账单均不在本包范围内。
