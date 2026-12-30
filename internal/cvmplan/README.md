# 腾讯云 CVM 离线竞价选型

`cvmplan.Select` 用虚构库存和单价为一台波动型竞价实例做单次估算。调用方显式传入模拟时钟。包只用 Go 标准库，不读云配置或凭据，不访问网络，不预留库存、不下单。示例中的机型、可用量和金额全部为模拟值。

## 复现

在模块根目录运行以下命令。第二条会打印实际选择理由、误差说明和四种拒绝记录。完整的虚构快照和预期输出见 [ExampleSelect](example_test.go)。

```powershell
go test -p 2 ./internal/cvmplan -count=1
go test -p 2 ./internal/cvmplan -count=1 -v -run 'TestRankByTotal|TestAllOffersRejectedTogether|ExampleSelect'
```

项目内的最小调用示例如下。`now` 是固定的 Unix 模拟秒数。

```go
import (
    "fmt"
    "personal.assistant/settings/internal/cvmplan"
)

func demo() {
    const now = 1_800_000_000
    r := cvmplan.Request{
        Region: "ap-guangzhou", Zones: []string{"ap-guangzhou-3"},
        CPU: 2, MemoryGiB: 4, DiskType: "DEMO_SSD", DiskGiB: 20,
        BandwidthMbps: 2, DurationSeconds: 900, MaxCostFen: 13,
    }
    o := cvmplan.Offer{
        Simulated: true, Region: r.Region, Zone: r.Zones[0],
        InstanceType: "DEMO.A", ChargeType: cvmplan.SpotPaid, Available: 2,
        CPU: 2, MemoryGiB: 4, DiskType: r.DiskType, MinDiskGiB: 20, MaxDiskGiB: 100,
        MaxDurationSeconds: 3600, MaxBandwidthMbps: 5, QuotedAt: now, ExpiresAt: now + 60,
        Rates: cvmplan.Rates{ComputeFenPerHour: 24, DiskFenPerGiBHour: 1, BandwidthFenPerMbpsHour: 3},
    }
    out, err := cvmplan.Select(r, []cvmplan.Offer{o}, now)
    if err != nil {
        fmt.Println(err, out.Rejected)
        return
    }
    fmt.Println(out.Ranked[0].Reason, out.Uncertainty, out.Exclusions)
}
```

## 输入与决策

- `Request` 指定单个地域和非空可用区白名单。模拟区名采用地域加连字符和数字的形式，按完整字符串匹配。CPU 核数、内存 GiB 为正数下限。磁盘类型须相同，配置容量在候选的闭区间内。公网带宽单位为 Mbps，0 表示仅内网。
- `Offer` 是一个独立快照。只接受 `Simulated=true`、明确的 `SPOTPAID`、非空机型及正库存。`DurationSeconds` 为预计的**总占用秒数**，包括准备、运行和传输，须大于 0 且不超过候选的 `MaxDurationSeconds`。后者只是模拟限制，竞价实例仍可能提前回收。
- `QuotedAt`、`ExpiresAt` 和 `now` 均为正 Unix 秒。有效区间为 `[QuotedAt, min(ExpiresAt, QuotedAt + 60))`。60 秒是本地报价策略，与任务时长无关。使用旧选项之前以新的 `now` 和原始快照重新调用 `Select`。到期后需换新快照，不能改写原时间续期。
- 合格项按总价从低到高排列。同价时先选库存多的，再按可用区、机型的字典序排列。完全相同的排序键保留输入顺序。成功时读取 `Ranked[0]`，每项返回原快照、选定资源、`Cost` 分项、`ValidUntil` 和 `Reason`。`Result.Simulated` 恒为真。展示时同时保留误差和未含项。
- 用 `errors.Is` 区分 `ErrInvalidRequest` 和 `ErrNoMatch`。前者表示请求或时钟无效，后者包括空快照和全部被拒。`Rejected` 按输入顺序给出从 0 开始的 `Index`、机型、可用区和 `Reasons`。先收集资格问题，仅对满足条件的候选计算费用。程序可读取 `Issue.Code`，界面可展示 `Detail`。任何失败都不会放宽条件。

## 金额与误差

单价和金额以人民币分为单位，用 `int64` 存储。每项按 `向上取整(每小时单价 × 数量 × 占用秒数 ÷ 3600)` 计算。计算单价仅含 CPU 与内存，磁盘和带宽单列。上述 900 秒示例的**模拟费用**分解如下。

| 项目 | 每小时单价 | 数量 | 分项 |
| --- | ---: | ---: | ---: |
| 计算 | 24 分/台 | 1 台 | 6 分 |
| 磁盘 | 1 分/GiB | 20 GiB | 5 分 |
| 带宽 | 3 分/Mbps | 2 Mbps | 2 分 |
| 合计 | | | **13 分** |

`MaxCostFen` 包含等号，0 分上限会拦截所有正价。它约束本次模拟合计费用，不代表每小时最高出价。使用任意精度整数计算中间乘积和总和，再检查 `int64` 范围。计费项须有正单价，只有不用公网时带宽单价允许为 0。

- 对给定输入，每项向上舍入误差小于 1 分，三项合计小于 3 分。此界限只涵盖舍入。单价或库存变化、实际时长、最低收费、折扣及结算粒度差异可能造成更大偏差。
- 未含付费镜像、流量、额外云盘及快照、对象存储、模型、税费、回收重试及超时占用。没有模拟账户冻结、配额或余额。估算不能作为真实账单或保证可购的依据。

## 拒绝样例

| 改动（沿用示例） | 拒绝代码 | 原因 |
| --- | --- | --- |
| 计算降至每小时 1 分，计费改为 `POSTPAID_BY_HOUR` | `charge_type` | 拒绝按量回退 |
| 在 `1800000060` 重用原快照 | `expired` | 已到截止秒 |
| 库存为 0 | `stock` | 无可用实例 |
| 计算改为每小时 28 分 | `budget` | 合计 14 分，超出 1 分 |
| 需要 6 Mbps 或 3601 秒 | `bandwidth` 或 `duration` | 超出对应模拟上限 |
| 缺失磁盘单价或分项合计超过整数范围 | `rates` 或 `overflow` | 无法可靠计价 |

## 官方概念依据

- [竞价实例机制](https://cloud.tencent.com/document/product/213/17816)区分波动型与计划型。波动型按秒计费、按小时结算，存在回收风险。竞价折扣范围限于计算资源。
- [查询机型配置信息](https://cloud.tencent.com/document/api/213/17378)支持按可用区、实例计费模式等条件筛选，`SPOTPAID` 代表竞价。
- [创建实例询价](https://cloud.tencent.com/document/api/213/15726)说明计费模式、磁盘、网络等参数及省略计费模式的默认值。本包要求明确指定竞价，示例没有调用这些接口。模拟费率、舍入、有效期、库存与排序均由本包定义。
