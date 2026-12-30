# 临时 CVM 的 SSH 执行方式

`POST /api/jobs/config` 用 `Transport` 返回 `tat` 或 `ssh`。前端同时检查 `Enabled`，仅管理员能启用的任务才允许提交。交付镜像和 Compose 预选 SSH，直接运行 Go 且未设置执行方式时沿用 TAT。非法执行方式返回空字符串并禁用提交。创建任务的请求体仍为 `ProfileID`、`Command`、`RequestID`、`Confirm`，不接受主机、实例 ID、端口、登录凭据或执行方式。

## 网页配置

完整镜像与便携版默认使用 `SUI_CVM_ENABLED=web`。在「系统设置」填写实例、私网、预算参数，选择「私网 SSH」，输入密钥对 ID 和镜像用户名，上传 24 KiB 以内的无口令私钥。新上传的凭据加密保存在数据库。保留私钥原件，页面不会回显。也可选用部署者已挂载的服务端密钥。更改设置须输入管理员密码，开启付费前要额外确认。

## 环境变量配置

保留[竞价计划的十项必填设置](cvm-config.md)和管理员个人连接中的腾讯云 API 凭据。以下四项仅用于 SSH，由部署者传入服务端。请使用与管理员连接同账号、同地域的专用 CVM 登录密钥对。

| 变量 | 要求 |
| --- | --- |
| `SUI_CVM_TRANSPORT` | 选择 `ssh`。显式填写 `tat` 可使用原执行方式。 |
| `SUI_CVM_SSH_KEY_ID` | 腾讯云已有登录密钥对 ID，格式为 `skey-` 后接 1 至 32 位小写字母或数字。 |
| `SUI_CVM_SSH_PRIVATE_KEY_FILE` | 对应私钥在容器中的绝对路径。Linux 下使用权限 0400 的普通文件，只读挂载，最大 64 KiB。支持 Go SSH 库可解析的无口令私钥。 |
| `SUI_CVM_SSH_USER` | 镜像接受该公钥的 Linux 登录用户。使用小写字母或下划线开头，其后可含数字和连字符，总长最多 32。按镜像设置，优先使用权限受限的专用账号。 |

下面的 Compose 覆盖片段使用虚构配置，保持云任务关闭。在容器外单独保管私钥，宿主文件应由容器内 UID 10001 可读。请勿把私钥放入仓库、镜像、环境变量、资料库或数据库卷。

```yaml
services:
  app:
    environment:
      SUI_CVM_ENABLED: "0"
      SUI_CVM_TRANSPORT: "ssh"
      SUI_CVM_SSH_KEY_ID: "skey-demo0001"
      SUI_CVM_SSH_PRIVATE_KEY_FILE: "/run/secrets/cvm_login"
      SUI_CVM_SSH_USER: "ubuntu"
    volumes:
      - type: bind
        source: /srv/suixing-secrets/cvm_login
        target: /run/secrets/cvm_login
        read_only: true
        bind:
          create_host_path: false
```

- 选择可信 Linux 镜像，确保 TAT 在线、sshd 可用，每台实例首次启动都生成独立的 Ed25519 主机密钥。禁止克隆带有相同主机私钥的镜像。确认预置登录密钥会分发给所选用户。
- 保证服务容器已有通往指定 VPC 子网的私网路由，地址段与 NAS 所在网络不重叠。安全组只对服务端私网来源放行 TCP 22，并隔离实例到 NAS、管理网络和其他敏感目标的访问。服务不会开通公网、建立隧道或修改路由。
- 账号需有指定资源范围内的 CVM 创建、查询、销毁权限和 TAT 客户端状态查询、执行及结果查询权限。核实竞价、镜像、路由和预算后，再从网页开启或显式设置 `SUI_CVM_ENABLED=1` 使用环境配置。本地配置检查无法确认实际库存、权限、登录密钥是否配对或网络可达性。购机后连接失败也可能计费。

## 执行和回收

1. 管理员确认付费后，服务在预留额度和购机前检查本地设置及私钥。购机只请求一台无公网 IP 的竞价实例，`LoginSettings.KeyIds` 只含预置 KeyId。私钥只在本机用于 SSH 签名。配置接口、任务计划、错误信息均不包含登录密钥、私钥路径或登录用户。
2. 实例和 Linux TAT 就绪后，按购机返回的实例 ID 查询。核对唯一任务名、计费方式、可用区、机型、镜像、VPC、子网、安全组和绑定密钥。仅接受单一 RFC 1918 IPv4，拒绝带公网地址或 IPv6 的实例。
3. TAT 仅执行固定的 `/bin/cat /etc/ssh/ssh_host_ed25519_key.pub`。回执必须同时匹配实例 ID 和本次执行 ID，退出码为零，内容为单个 Ed25519 主机公钥。SSH 握手严格匹配此公钥。发送任务前再次查询并确认实例归属和地址。任何核验失败都会停止执行。
4. 只有该 SSH 会话会接收审核过的任务原文，一次提交。无本机命令执行、失败降级或自动重投。合并输出最多保留 8192 字节，按 UTF-8 边界截取，沿用任务输出加密存储。请勿在命令或输出中放入敏感信息。
5. 取消或超时会断开连接，远端进程可能继续到实例销毁为止。回收使用独立超时，先核对实例归属。服务重启、回收重试和购机回执丢失只走核查与回收，无需重新挂载 SSH 私钥。出现 `attention` 时，管理员须按任务提示核查控制台和计费。关闭开关不阻止已有任务回收。

## 离线验证

保持 `SUI_CVM_ENABLED=0`，在工程根目录运行 `go test -mod=readonly -p 2 -count=1 -run 'Test(Cloud|Job|SSH|TAT|Config)' . ./internal/tencent`。测试只使用模拟云 API、临时密钥和本机回环 SSH 服务。
