# CVM 竞价计划配置

完整镜像和便携包默认启用 `SUI_CVM_ENABLED=web`。管理员在「系统设置 → 腾讯云竞价与执行计划」填写下表参数，选择私网 SSH 或 TAT，输入当前密码保存。新安装不会自动购买实例。开启付费必须显式勾选确认，启动具体任务还要逐笔确认。保存的计划和网页上传的 SSH 凭据按管理员账号加密存储，读取接口不返回私钥。设为 `0` 可强制禁止新购机，`1` 使用环境配置。停用不会取消已经提交的任务。

环境配置模式下，`internal/tencent.Config(region)` 只读本进程的十项环境变量，返回 `Plan`、单次预留分、每日预算分和错误。全部必填，无默认值。拒绝空值、空白、控制字符和非规定格式，不会修剪输入或回显配置值。任意一项失败时返回空计划、两个零和包含字段名的错误。

调用方 main 负责检查 `SUI_CVM_ENABLED` 并为采购意图生成 `Plan.Token`。本函数不读开关，返回的 Token 始终为空，不访问凭据或调用云接口。

## 配置项

下表仅用虚构值说明输入格式。字段长度、数值精度与范围是本项目的本地校验规则。

| 环境变量 | 示例 | 校验及用途 |
| --- | --- | --- |
| `SUI_CVM_ZONE` | `ap-guangzhou-3` | 可用区总长最多 63 个字符，最后一段为 1 至 999 的整数编号 |
| `SUI_CVM_TYPE` | `S5.MEDIUM4` | 机型族和规格用一个点相连。机型族以大写字母开头，最多 16 位字母数字。规格由可选的 1 至 3 位数字、大写字母及最多 27 位大写字母或数字组成 |
| `SUI_CVM_IMAGE` | `img-demo0001` | 镜像 ID，前缀 `img-` |
| `SUI_CVM_VPC` | `vpc-demo0002` | 私有网络 ID，前缀 `vpc-` |
| `SUI_CVM_SUBNET` | `subnet-demo0003` | 子网 ID，前缀 `subnet-` |
| `SUI_CVM_SG` | `sg-demo0004` | 单个安全组 ID，前缀 `sg-` |
| `SUI_CVM_MAX_PRICE` | `0.1200` | 正十进制竞价出价，整数最多 8 位，可选小数部分为 1 至 6 位。原样保留为字符串 |
| `SUI_CVM_MINUTES` | `15` | 计划时长，2 至 60 分钟，含两端 |
| `SUI_CVM_RESERVE_FEN` | `100` | 单次预留，正整数分 |
| `SUI_CVM_DAILY_FEN` | `500` | 每日预算，正整数分，至少覆盖一次预留 |

地域以两个小写字母开头，后接一个或多个用连字符分隔的段，每段以小写字母开头且仅含小写字母和数字。`region` 为空字符串时，从可用区去掉最后的连字符及编号得到地域。非空时必须逐字匹配完整地域。例如 `ap-shanghai-fsi-1` 对应 `ap-shanghai-fsi`，传入 `ap-shanghai` 会被拒绝。

资源 ID 前缀后要求 1 至 32 个 ASCII 小写字母或数字。数字字段不允许符号、冗余前导零、科学计数法或非有限值。两项分值上限均为 2147483647。竞价出价和本地预算分别传递，调用方须另行核对报价、费用预留、可用区和资源归属。

## 离线验证

在含 main 提供的 `Plan` 定义的工程根目录运行 `go test -p 2 ./internal/tencent -run '^TestConfig' -count=1`。测试在进程内设置虚构值，覆盖参数映射、完整地域匹配、分钟上下限、数值溢出、错误脱敏和失败清零。

字段对应腾讯云 CVM 官方 API 文档中的 [RunInstances](https://cloud.tencent.com/document/api/213/15730)、[DescribeZones](https://cloud.tencent.com/document/api/213/15707) 和 [SpotMarketOptions](https://cloud.tencent.com/document/api/213/15753)。本地校验不确认云端资源存在、可售或价格有效。
