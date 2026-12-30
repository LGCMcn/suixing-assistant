# 随行助手 · SuiXing Assistant

在手机上和自己的模型对话，把账号、对话和密钥留在家中 NAS。需要运行 Linux 命令时，管理员可审核脚本并单独确认使用腾讯云竞价实例。项目采用 MIT 许可。

**v0.3.0 单镜像预览**　Intel / AMD 64 位 NAS 的一个容器包含 Go、SQLite、Nginx、樱花 FRP 官方 Linux AMD64 启动器及 WebUI、手机网页和可下载的 Flutter Android APK。另有 iOS 工程源码。新卷首次启动不连接任何隧道，实际购机默认关闭。尚未完成真实云账单和手机真机验证。第三方启动器及 frpc 遵循各自的许可和使用条款。

## 从本地开始

使用 [go.mod](go.mod) 中的 Go 版本，在根目录运行以下命令。

```sh
go mod download
go run .
```

1. 在同一台电脑打开 `http://127.0.0.1:19830`，从服务启动时显示的本机文件位置读取初始化码，创建管理员。初始化后该文件会删除。
2. 进入「账号管理」生成一次性邀请码，或者选择开放或关闭注册。每个账号分别配置自己的连接。管理员能停用普通账号，不能从页面导出别人的密钥。
3. 在「大模型」添加 DeepSeek、OpenAI、Claude、百炼或兼容服务。填入 HTTPS 基础地址、密钥和模型 ID。支持 Chat Completions、Responses、Messages。自定义地址需同时加入服务端 `MODEL_ALLOWLIST`，多个地址用英文逗号隔开。只加入自己信任的基础地址。
4. 选好默认模型后进入「对话」。历史对话绑定原连接和模型。切页不会取消后台生成。断网后从历史重新进入，避免重复发起付费请求。
5. 「资料库」支持独立的加密记忆和小文件。单个文件最大 20 KiB。网页可以显式将文本带入新对话草稿，编辑后再发送。资料不会自动发送到模型服务。
6. 「云服务器」保存腾讯云 SecretId / SecretKey 或阿里云 AccessKey ID / Secret。云凭据和模型 API Key 独立保存。阿里云当前有凭据管理和离线选型，不会启动 ECS。

## NAS 与手机

- [单镜像 NAS 部署](NAS部署.md) 说明如何导入和更新。只映射樱花官方面板的 `7102/tcp` 到 NAS 管理网地址，打开 `https://NAS内网IP:7102`。在 NAS 终端用 `docker exec suixing sakura-panel` 查看证书指纹和面板密码。Compose 默认只绑定宿主回环，可用 `SUI_PANEL_BIND` 指定 NAS 管理网 IPv4 地址。
- 登录启动器后，在「设置」输入樱花访问密钥，在「隧道」将随行助手指向容器内的 `127.0.0.1:8080`（HTTP）。Go 只监听 `127.0.0.1:9000`。勿穿透 7102 和 9000。
- 手机通过可信 HTTPS 打开服务，在登录页或「我的账号」点「下载 Android 安装包」。也可直接访问 `/download/suixing.apk`。首次连接填与 `PUBLIC_ORIGIN` 一致的地址。[Flutter 工程](mobile/README.md) 提供客户端源码。
- [多用户设计与接口](docs/architecture-v2.md) · [对话协议](docs/r01-api.md) · [竞价配置](docs/cvm-config.md) · [SSH 执行](docs/cvm-ssh.md) · [许可](LICENSE)

## 临时云任务

「模拟任务」可直接离线体验。实际「云任务」默认关闭。部署者核对腾讯云权限、隔离的 VPC 和子网、安全组、安装 TAT 的 Linux 镜像、地域、价格及预算后，才能配置 `SUI_CVM_ENABLED=1`。使用独立云账号或最小权限子账号，不要使用主账号密钥。实例无需公网 IP。不要给它访问 NAS 或敏感内网的权限。

网页和手机支持把模型给出的 Shell 代码带到云任务审核页，也可以直接输入命令。请逐行核对，避免把任何凭据写入命令。只有管理员手动确认付费后才会请求一台竞价实例。镜像预选 SSH，先通过腾讯云自动化助手核对主机公钥，再经私网执行命令，获取结果并尝试销毁。需提前打通 NAS 到云 VPC 的私网路由。也可显式选择 TAT。NAS 不执行脚本。输出可手动带回聊天草稿。

本地额度按每次预留累计，只用于限制新任务。云厂商实际账单可能包含磁盘等额外费用。**NAS 断电、失联或权限不足时实例可能继续计费。** 收到「回收未确认」应立即在腾讯云控制台按实例 ID 或任务标识检查。不要将重启恢复作为唯一费用保护。在完成小额真实验证前保持关闭。

## 配置与开发

| 变量 | 用途 |
| --- | --- |
| PORT | 本地 Go 端口，独立运行时为 19830 |
| PUBLIC_ORIGIN | 客户端看到的完整源地址，含非默认端口，末尾无斜杠 |
| SUI_FRP_ENABLED | 完整镜像默认 `panel`，由官方 WebUI 管理。用 `0` 关闭，`1` 沿用单隧道文件模式 |
| SUI_PANEL_BIND、SUI_PANEL_PORT | Compose 的宿主绑定地址及端口，默认 `127.0.0.1:7102` |
| DATA_DIR、KEY_DIR | 数据与主密钥目录，必须持久化并分开备份 |
| MODEL_ALLOWLIST | 精确允许的自定义 HTTPS 模型基础地址 |
| SUI_CVM_* | [云任务参数](docs/cvm-config.md)，凭据只在个人连接页录入 |

```sh
go test -p 2 ./...
go vet -p 2 ./...
go build -o assistant .
```

在安装 Chrome、Playwright 和 PowerShell 的开发机上可执行 `pwsh -File qa/e2e/run.ps1 -Suite Full`。测试使用隔离数据库和模拟上游。密钥文件、初始化码、Cookie、数据库、带登录权限的地址及真实业务日志均不得提交。

