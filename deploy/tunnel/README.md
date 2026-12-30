# 随行助手的 Tailscale 私网入口

在仓库根目录组合 06 的 `compose.yaml` 与 [覆盖文件](../compose.tunnel.yaml)。要求 Linux 容器、支持长格式 `depends_on.restart` 和 `config --format json` 的 Docker Compose v2（2.17+）、Python 3。先完成下文的访问策略。所有在线操作均留给获授权的部署人员。

```text
已授权的私网客户端
  → https://<节点实际完整域名>/  TCP 443
  → edge 内的 Tailscale Serve 终止 TLS
  → http://127.0.0.1:8080  app 内 Nginx
  → http://127.0.0.1:9000  app 内 Go
```

`app` 通过 `network_mode: service:edge` 共享回环。06 需保留两个回环监听，不设置 `app.networks`、宿主端口或主机网络。Nginx 对所有路径保留原始 Host（`proxy_set_header Host $http_host`）和 Origin，不用代理目标地址替换 Host，不补造 Origin。外部请求的 Host 只含实际域名，Origin 必须等于 `PUBLIC_ORIGIN`。浏览器与手机端均使用这个 HTTPS 源，不带 `:443`、路径、尾点或尾斜杠。

## 1　先限制私网访问

1. 在专用 tailnet 或已有网络内启用 MagicDNS、HTTPS 证书。使用无个人信息的节点名，证书透明度日志可能公开完整 DNS 名。禁用该节点的 Funnel 授权，禁止共享给外部用户、发布家庭子网、批准路由或设置出口节点。不要给 NAS 或路由器开端口。
2. 按 [策略示例](policy.example.json) 在管理控制台合并规则。将两个虚构邮箱分别换成已授权和未授权的测试成员。由管理员分配专用标签 `tag:suixing`，仅允许访问组连接该标签节点的 TCP 443。管理员如需访问也须入组。保留其他合法策略，逐项排除同时命中此节点的全放行 ACL、grants、标签和 Funnel 的 `nodeAttrs`。授权会叠加，`tests.deny` 用于断言，不会覆盖既有放行。请勿整份替换生产策略。
3. 在策略编辑器运行合并后的测试。验证组内仅允许 TCP 443、拒绝 22/80/8080/9000 及 UDP 443，组外拒绝访问。**通过后再启动**。userspace 可将私网入站连接转到本地回环，单靠回环监听不足以保护上游端口。应用登录、邀请、同源校验仍生效。

## 2　离线复现

在仓库根目录执行。第一项需要 PyYAML，第二项使用 POSIX sh。测试只用临时的 06 替身和本地函数，不拉镜像、不联系控制平面、不运行容器。

```sh
python3 -B qa/tunnel/test_config.py
sh qa/tunnel/test-ready.sh
```

替身只模拟本合同用到的映射合并和变量取值，检查数据卷、密钥卷、网络、同源和 Serve 配置。有 Compose 时还运行实际 `config --format json`，同时检查缺少源会报错。缺少 CLI 时该项明确跳过。策略 JSON 结构检查不能代替管理控制台的授权测试。

## 3　配置并手工授权

以下在受信任、无录屏或命令跟踪的管理终端执行。示例域名仅供说明，先按节点名和本网络 DNS 后缀填写预计域名。使用 06 原来的 Compose 项目名与数据卷。不要将实值提交到仓库。

```sh
export TS_HOSTNAME=suixing
export PUBLIC_ORIGIN=https://suixing.example.ts.net
suixing_compose() {
  docker compose -f compose.yaml -f deploy/compose.tunnel.yaml "$@"
}
suixing_compose config --quiet &&
  suixing_compose config --format json | python3 -B qa/tunnel/check.py
```

确认上述检查成功，且本机 06 的 `DATA_DIR=/var/lib/suixing/data`、`KEY_DIR=/var/lib/suixing/private`、`PORT=9000` 不变。检查器只在内存中读取合并配置，避免打印或保存完整环境。若基础文件另有端口映射或显式网络，先由 06 纠正并复测。

```sh
suixing_compose up -d edge
suixing_compose exec -T edge tailscale status --peers=false
```

首次 `NeedsLogin` 时状态命令可能返回非零。若进程刚启动，稍后重试状态命令。在本机私密查看一次性授权链接，由具备标签分配权限的管理员在可信浏览器中核对节点并登录，按需单独批准设备。不复制到聊天、日志或报告。启动超时为 10 分钟，超时重启后重新读取当前链接。Docker 日志驱动设为 `none`，无需填写认证密钥。

确认控制台中只有 `tag:suixing`、没有子网或出口路由。检查以下状态，确认实际域名及唯一上游。

```sh
suixing_compose exec -T edge tailscale status --peers=false
suixing_compose exec -T edge tailscale serve status
suixing_compose exec -T edge /bin/sh /etc/suixing-tunnel/ready.sh
suixing_compose ps
```

[Serve 文件](config/serve.json) 中的 `${TS_CERT_DOMAIN}` 原样保留，由官方容器在运行时展开。若重名导致自动改名，按实际完整域名修正 `PUBLIC_ORIGIN`，重新检查配置并执行 `suixing_compose up -d edge`。保持项目名、状态卷和已注册的节点身份一致。等到检查退出 0、edge 为 healthy 才执行下列命令。

```sh
suixing_compose up -d app
suixing_compose ps
```

## 4　验证与恢复

在获授权且已连接私网的客户端设置同一个 `PUBLIC_ORIGIN`，使用受信任的系统证书库。以下命令只显示状态码，不带 Cookie，也不输出响应正文。

```sh
curl --noproxy '*' -sS -o /dev/null -w '%{http_code}\n' "$PUBLIC_ORIGIN/"
curl --noproxy '*' -sS -o /dev/null -w '%{http_code}\n' \
  -H "Origin: $PUBLIC_ORIGIN" -H 'Content-Type: application/json' \
  -H 'X-Assistant: settings-v1' --data '{}' "$PUBLIC_ORIGIN/api/state"
```

- 两项应为 200。去掉第二项的 Origin 应为 403。组外或断开私网的客户端不能加载页面。确认 `suixing_compose ps` 无宿主端口发布，Serve 显示仅私网 HTTPS 443 到 `127.0.0.1:8080`。不要忽略 TLS 校验。
- 403 时核对精确的 Host、Origin、客户端请求头与 06 的 Nginx 转发。502 时看 `app` 健康状态和网络命名空间，保持 8080 为唯一上游，禁止改指 Go。若 DNS 或证书异常，检查客户端私网、系统时钟、实际域名、MagicDNS 与 HTTPS 授权。
- 断网后先恢复 NAS 的正常出网和客户端连接，等待自动重连，再重复第 3 节状态检查与本节两次请求。若节点过期、授权被撤或一直不健康，先停 `app`，核实管理员意图后再按第 3 节处理。不要自动重新授权或重发业务请求。
- `service_healthy` 只约束 Compose 启动。健康状态变化不会自动停止运行中的应用，不能证明 TLS 已签发或私网规则正确。若策略异常，立即停用入口并撤销相关授权。升级镜像前复核 [ready.sh](config/ready.sh) 对固定版本 CLI JSON 字段和顺序的要求。edge 被重建后，应用可能仍在旧网络空间。停止 app，等 edge 检查通过，再执行 `suixing_compose up -d --force-recreate app`，复验同源请求。

## 5　保管、停止与退出

`TS_USERSPACE=true`，无需 TUN、特权模式或额外网络权限。状态、节点登录材料和证书保存在仅供 edge 使用的命名卷 `edge_state`，与 06 的数据库和主密钥卷分开。只读挂载整个 [config 目录](config)，不写入登录文件。禁止共用、克隆或上传节点身份卷。限制 Docker 和宿主存储管理权限。

- 暂停时依次执行 `suixing_compose stop app` 和 `suixing_compose stop edge`。恢复时按第 3 节先起 edge 再起 app。同一卷的有效身份可复用。
- 正式退出时先撤销访问组到节点的授权并停 app。在仍在线的 edge 执行 `suixing_compose exec -T edge tailscale logout`，随后立即 `suixing_compose stop edge`，从管理控制台移除节点、复核无可用入口。若本地无法登出，先在控制台撤销设备，再保持两服务停止。
- 退回 06 单独运行时确认数据与主密钥卷已有独立备份。使用原项目名执行 `suixing_compose down`，恢复原来的 `PUBLIC_ORIGIN` 设置，按 06 文档仅用 `compose.yaml` 启动。不要加 `-v`。退役的状态卷仍含敏感材料，由管理员按保留策略单独处置。

## 官方依据

- Tailscale [容器参数](https://tailscale.com/docs/features/containers/docker/docker-params)、[Serve](https://tailscale.com/docs/features/tailscale-serve)、[标签](https://tailscale.com/docs/features/tags)与[策略测试](https://tailscale.com/docs/reference/syntax/policy-file)。
- 固定版本的[域名替换](https://github.com/tailscale/tailscale/blob/v1.106.5/cmd/containerboot/serve.go)、[Host 处理](https://github.com/tailscale/tailscale/blob/v1.106.5/ipn/ipnlocal/serve.go#L944-L949)和[回环转发](https://github.com/tailscale/tailscale/blob/v1.106.5/wgengine/netstack/netstack.go#L1714-L1718)。
- Docker Compose [网络模式](https://docs.docker.com/compose/how-tos/networking/)、[启动顺序](https://docs.docker.com/compose/how-tos/startup-order/)与[配置展开](https://docs.docker.com/reference/cli/docker/compose/config/)。
