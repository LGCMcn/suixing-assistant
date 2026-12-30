# 阿里云 ECS 抢占式候选与费用模拟

`ecsplan.Evaluate(req, snap, now)` 只读入参，返回按费用排序的候选和逐项拒绝记录。所有输出都带 `"simulated":true`。包只依赖 Go 标准库，不读取云连接、凭据或系统时钟，不发网络请求，不包含购买、重试和释放逻辑。

## 最小示例

从工程根运行以下命令。可执行的成功和超预算样例在 [example_test.go](example_test.go)，多候选与缺货场景在 [plan_test.go](plan_test.go)。

```sh
go test -p 2 ./internal/ecsplan -count=1
go test -p 2 -run '^ExampleEvaluate$' -v ./internal/ecsplan -count=1
```

在工程内导入 `personal.assistant/settings/internal/ecsplan`。以下代码放在调用函数内，地域、规格、磁盘、带宽及价格均为虚构值。

```go
req := ecsplan.Request{
    RegionID: "demo-bay", SpotStrategy: ecsplan.SpotWithPriceLimit,
    MaxSpotHourlyFen: 39, DurationSeconds: 900, BudgetFen: 15,
    MinVCPU: 2, MinMemoryGiB: 4, SystemDiskGiB: 40, BandwidthMbps: 2,
}
snap := ecsplan.Snapshot{
    CapturedAt: 1798588800,
    Offers: []ecsplan.Offer{{
        RegionID: "demo-bay", ZoneID: "demo-bay-a", InstanceType: "ecs.demo.small",
        InstanceChargeType: "PostPaid", SpotStrategy: ecsplan.SpotWithPriceLimit,
        ZoneStatus: "Available", InstanceStatus: "Available",
        VCPU: 2, MemoryGiB: 4, SystemDiskCategory: "demo-ssd",
        SystemDiskGiB: 40, BandwidthMbps: 2,
        InstanceHourlyFen: 39, DiskHourlyFen: 9, BandwidthHourlyFen: 5,
    }},
}
result := ecsplan.Evaluate(req, snap, 1798588810)
if result.Status == "planned" {
    first := result.Candidates[0]
    fmt.Println(result.Simulated, result.Status, first.Offer.ZoneID, first.Cost.TotalFen, result.ExpiresAt)
}
req.BudgetFen = 14
blocked := ecsplan.Evaluate(req, snap, 1798588810)
fmt.Println(blocked.Simulated, blocked.Status, len(blocked.Candidates), blocked.Rejected[0].Code)
```

引入标准库 `fmt` 后，上例输出 `true planned demo-bay-a 15 1798588860` 和 `true blocked 0 over_budget`。拒绝数组下标只适用于此固定样例，通用调用方应先判断长度。

## 输入和计价规则

- `CapturedAt`、`now`、`ExpiresAt` 使用 Unix 秒。快照从采集时刻起有效 60 秒，到期即拒绝。重复评估不会顺延。采集时间非正、来自未来或计算到期时间溢出时，返回 `blocked` 和 `ExpiresAt=0`。
- `RegionID` 严格相等，可用区和规格的库存状态都须为 `Available`。CPU、内存按最低配置匹配，零表示无额外下限。系统盘容量和带宽按预先计价的组合精确匹配，零带宽只能匹配零带宽费。
- 只接受 `PostPaid` 且抢占策略与请求相同的候选。显式限价用 `SpotWithPriceLimit`，跟随市场用 `SpotAsPriceGo`。两者都要求正数的本地实例小时价上限 `MaxSpotHourlyFen`。跟随市场时此上限只过滤当前快照。缺省策略、`NoSpot`、其他策略或普通按量候选一律拒绝。
- 全部金额为人民币整数分。三个小时价分别覆盖实例、整块系统盘、整档带宽，互不包含，无需再乘容量或带宽。实例和磁盘小时价必须为正。有公网带宽时对应小时价必须为正。
- 每项按 `ceil(小时价 × DurationSeconds / 3600)` 向上取整，分项相加后与 `BudgetFen` 比较。时长必须为正，预算为零不放行，等于限价或预算时允许。样例中 900 秒分别计 10、3、2 分。单项或总额超出 int64 会被拒绝。
- 60 秒时效和分项取整是本地模拟约定。费用只覆盖单次运行，未模拟最低计费时长、价格变化、按流量计费、付费镜像、额外数据盘、重试或结算差异。

## 结果和失败样例

`planned` 时首选为 `Candidates[0]`，含 `Offer` 和分项 `Cost`，`Reason` 给出库存、限价和预算依据。先按总费用升序，同价依次按实例小时价、可用区 ID、实例规格排序，仍相同则保留输入顺序。没有候选时状态为 `blocked`、`Candidates=[]`。请求或快照整体无效时查看 `Reason`，此时没有逐项记录。

`Rejected` 按输入顺序保留各失败项的首个拒绝码，`Index` 是 `Offers` 中从零起算的下标。仅超预算项附带估算总额 `TotalFen`。下表各行独立修改上例原始输入。

| 变化 | 结果 |
| --- | --- |
| 候选地域改为 `demo-bay-2` | `region_mismatch` |
| 可用区或规格为 `SoldOut` 或未知 | `unavailable` |
| 低价候选改为 `NoSpot` 或另一抢占策略 | `strategy_mismatch` |
| 缺少实例标识或磁盘类型 | `invalid_offer` |
| CPU 不足、磁盘容量或带宽不符 | `spec_mismatch` |
| 缺少磁盘费或带宽价格矛盾 | `invalid_price` |
| 小时价上限改为 38 分 | `price_limit` |
| 预算改为 14 分 | `over_budget`，所需 15 分 |
| 分项或求和溢出 | `cost_overflow` |
| 评估时刻为 1798588860 | 整份报价已过期，需新快照 |

## 接入与字段来源

本轮独立测试，不导入其他模拟包，不接线上路由。main 可在 07 离线模拟器的显式 ECS 规划步骤调用 `Evaluate`，仅传虚构快照和预算。遇到 `blocked` 停止，超预算记录可对应 07／32 的 `over-budget` 场景。`planned` 只表示有候选，后续步骤前要复核有效期。若与 17 对账，使用首选的 `Cost.TotalFen`，避免重复加总磁盘和带宽。禁止从普通对话隐式触发。

阿里云官方资料仅用于核对字段语义。这里的 Go 结构为离线输入，不可直接用作云接口请求。

- [RunInstances](https://help.aliyun.com/zh/ecs/developer-reference/api-ecs-2014-05-26-runinstances) 对应 RegionId、ZoneId、InstanceType、InstanceChargeType、SpotStrategy、SpotPriceLimit、SystemDisk.Category、SystemDisk.Size 和 InternetMaxBandwidthOut。限价模式把 SpotPriceLimit 的语义映射为实例小时价上限。
- [DescribeAvailableResource](https://help.aliyun.com/zh/ecs/developer-reference/api-ecs-2014-05-26-describeavailableresource/) 对应可用区与目标规格两层 Status。示例把两层分别写入 ZoneStatus 和 InstanceStatus。
- [DescribeSpotPriceHistory](https://help.aliyun.com/zh/ecs/developer-reference/api-ecs-2014-05-26-describespotpricehistory) 区分 SpotPrice 和 OriginPrice。示例只用虚构抢占价格，绝不以普通价格补缺。
- [抢占式实例](https://help.aliyun.com/zh/ecs/spot-instance) 说明实例规格与附属资源的计价范围。
