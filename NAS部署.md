# 随行助手 NAS 部署

## 导入一个镜像

适用于 Intel / AMD 的 Linux x86-64 NAS。单个容器内包含随行助手、SQLite、手机网页、Android APK、Nginx、SSH 执行模块和**樱花官方 Linux 64 位完整启动器**。镜像已解包安装官方 3.1.9 的全部文件，包含带 WebUI 的 `natfrp-service` 和配套的 `frpc`。启动时无需另下载客户端或拉取其他镜像。

在 NAS 本地终端进入镜像所在目录，或者用 NAS 容器管理器导入同一个 tar 文件。

```sh
docker load -i 随行助手-v0.3.0-linux-amd64.tar
docker image inspect suixing-assistant:0.3.0 --format '{{.Os}}/{{.Architecture}}'
docker run --rm --network none --entrypoint cat suixing-assistant:0.3.0 /opt/suixing/NAS部署.md
```

### 用 NAS 图形界面创建容器

| 设置项 | 填写内容 |
| --- | --- |
| 容器名和网络 | `suixing`，使用桥接网络，保持默认启动命令，不用特权或 host 网络 |
| 唯一端口映射 | **NAS 管理网 IPv4 地址的 7102 → 容器 7102/TCP**。例如 `192.168.71.20:7102:7102`，请替换成自己 NAS 的实际内网 IP。端口冲突可只改宿主端口 |
| 樱花配置卷 | `suixing_sakura` → `/var/lib/suixing/sakura`，读写，单独保存面板密码、访问密钥、证书和隧道配置 |
| 业务数据卷 | `suixing_data` → `/var/lib/suixing/data`，读写 |
| 密钥卷 | `suixing_private` → `/var/lib/suixing/private`，读写 |
| 启动模式 | 完整镜像默认 `SUI_FRP_ENABLED=panel`，无需在容器里填樱花 Token 或隧道 ID。实际购机默认关闭 |
| 手机服务地址 | 已有 HTTPS 域名时将 `PUBLIC_ORIGIN` 设为手机实际访问的地址。尚未创建隧道时留用镜像默认值，仍可访问面板 |

**仅在可信管理网开放 7102，勿在路由器上转发此端口，也不要为它开樱花隧道。** 如 NAS 界面仅能绑定所有网卡，先在 NAS 防火墙限制管理端口的访问来源，或使用下方命令指定内网 IP。若仅需本机管理，可把绑定 IP 换成 `127.0.0.1`。业务的 8080 和 9000 保持容器回环监听，不做宿主映射。

### 用命令行创建同一容器

图形界面创建成功后跳过此段。替换示例内网 IP。已知手机域名时，可在镜像名之前加入 `-e PUBLIC_ORIGIN=https://你的实际域名`，保留非默认端口。

```sh
docker run -d --name suixing --restart unless-stopped --stop-timeout 40 \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp:rw,noexec,nosuid,nodev,size=32m,mode=0700,uid=10001,gid=10001 \
  -p 192.168.71.20:7102:7102/tcp \
  -v suixing_sakura:/var/lib/suixing/sakura \
  -v suixing_data:/var/lib/suixing/data \
  -v suixing_private:/var/lib/suixing/private \
  -e SUI_CVM_ENABLED=0 \
  suixing-assistant:0.3.0
docker port suixing
docker inspect --format '{{.State.Health.Status}}' suixing
```

### 登录樱花面板并创建隧道

1. 等待容器为 `healthy`。在 NAS 管理终端运行下方命令。若已经进入容器终端，只输入 `sakura-panel`。它仅显示 WebUI 的证书 SHA-256 指纹和本机随机密码，不输出账号访问密钥。不要公开截图、配置文件或输出。

   ```sh
   docker exec suixing sakura-panel
   ```

2. 在同一可信内网用浏览器打开 **`https://192.168.71.20:7102`**，按实际映射替换 IP 和端口。启动器会生成自签名证书。首次使用先在浏览器查看证书，与终端的 SHA-256 指纹逐字核对，一致后再继续。有差异请停止登录、检查地址和挂载。输入 **Web UI 访问密码**，点「连接」。
3. 在「设置 → 账户 → 访问密钥」输入樱花账号的访问密钥并登录。面板密码、樱花访问密钥和随行助手管理员初始化码各有用途。镜像不会将面板密码写入 Docker 日志。
4. 在「隧道」创建或选择业务隧道。**本地 IP 填 `127.0.0.1`，本地端口填 `8080`，后端协议为 HTTP**。樱花和 Nginx 位于同一容器。外部使用有可信证书的 HTTPS 入口，确保转发至后端时已终止 TLS。保留原始 Host（含非默认端口）、Origin、Cookie、Set-Cookie 和 X-Assistant。不要将 TLS 字节流直接发给 HTTP 后端。
5. 把最终手机入口写入 NAS 容器环境变量 `PUBLIC_ORIGIN`，例如 `https://assistant.example.invalid:8443`，不带路径和尾斜杠。如果创建容器后才得到地址，请在 NAS 管理器编辑并重新创建容器，沿用同一组三个卷。仅重启不会更新环境变量。确认配置后启用隧道，在「日志」查看连接状态，再从手机用外网验证。面板地址不填入手机应用。
6. 面板密码、证书、登录状态和启动器保存的自动启动列表随樱花卷保留。启动器退出会触发整个容器退出，按重启策略恢复。临时关闭隧道请用「隧道」里的开关。保管好樱花卷及备份，不要把它放进公共文件共享。

**升级自 v0.2.0** 时保留原来的数据、密钥卷和手机入口，新增樱花卷与 7102 映射。删除原容器配置中的 `SUI_FRP_ENABLED=1`、`SUI_FRP_TUNNEL_ID` 和令牌文件挂载，或显式设置 `SUI_FRP_ENABLED=panel`。在新面板重新登录樱花账号。切换前先停止旧容器，防止两套进程同时写数据库或连接同一隧道。

**可选模式**　只运行应用时设 `SUI_FRP_ENABLED=0`。旧版无面板单隧道模式仍支持 `SUI_FRP_ENABLED=1`，还需设置小写 HTTPS 的 `PUBLIC_ORIGIN`、纯数字 `SUI_FRP_TUNNEL_ID` 并只读挂载单行令牌到 `/run/secrets/sakura_token`（属主 `10001:10001`，权限 `0400`）。这两种模式均无需发布 7102。Compose 用户应同时删除或重置面板端口映射。

官方参考资料见 [樱花启动器安装指南](https://doc.natfrp.com/launcher/usage.html#docker) 和 [核心服务手册](https://doc.natfrp.com/launcher/manual.html)。升级官方客户端时需重新构建镜像。

### 初始化和安装

- 在可信 NAS 终端运行 `docker exec suixing cat /var/lib/suixing/private/initialize.txt`。初始化码仅供本人首次创建管理员，成功后自动删除。不要公开终端截图或发送初始化码。
- 手机打开 `PUBLIC_ORIGIN`，在登录页或「我的账号」下载 Android APK。直接路径为 `/download/suixing.apk`，允许未登录设备下载。核对页面的 SHA-256，安装后填写相同的 HTTPS 地址。发布模式不接受 HTTP。使用受信任的证书，遇到证书告警应先修正入口。
- 即使未启用隧道，NAS 管理员也能用 `docker cp suixing:/opt/suixing/suixing.apk ./suixing.apk` 从容器取出 APK。版本更新必须使用原签名证书才能覆盖安装。私钥不在镜像内。
- 通过「账号管理」生成一次性邀请码。各账号在「大模型」填写自己的 API 端点、密钥和模型 ID。在「云服务器」单独填写腾讯云或阿里云凭据。自定义模型地址需在部署时配置 `MODEL_ALLOWLIST`。阿里云暂不创建 ECS。

### 让管理员通过 SSH 使用临时腾讯云实例

默认禁止购机。手机到 NAS 的樱花隧道只处理网页和 API 请求。NAS 到腾讯云 VPC 还需独立的私网路由。实例不分配公网 IP。没有私网路由时请保持购机关闭。

1. 阅读镜像内 `/opt/suixing/cvm-config.md` 和 `/opt/suixing/cvm-ssh.md`。用 `docker exec suixing cat` 加上文件路径即可查看。预先核对专用子账号权限、竞价库存、网络、费用、TAT 和自动生成 Ed25519 主机密钥的 Linux 镜像。
2. 在对应地域配置专用 CVM 登录密钥对。私钥文件须为 UID 10001 可读的 0400 普通文件。重建容器时沿用原来的三个命名卷，在镜像名之前附加以下参数。将示例 ID 和用户替换成实际值。`cvm.env` 仅存放竞价计划十项参数，不能包含凭据。

```sh
  --env-file /srv/suixing-secrets/cvm.env \
  -e SUI_CVM_TRANSPORT=ssh \
  -e SUI_CVM_SSH_KEY_ID=skey-demo0001 \
  -e SUI_CVM_SSH_USER=ubuntu \
  --mount type=bind,src=/srv/suixing-secrets/cvm_login,dst=/run/secrets/cvm_login,readonly \
```

3. 检查安全组只允许来自服务端私网地址的 22 端口连接。确认准备承担费用后才将原命令里的 `SUI_CVM_ENABLED=0` 改为 `1`。在「云任务」逐条审核和确认。TAT 用于查询主机公钥，SSH 校验通过后才发命令。失败不会改用其他方式重发。任务完成、取消或失败都会尝试回收。
4. NAS 断电或云接口失败可能导致实例继续计费。遇到回收未确认，立即核查腾讯云控制台。不要依赖本地预算代替实际账单。更换容器前先核对运行中任务，停止旧容器，确认已备份全部三个卷。重建只替换容器，保留全部三个卷。

## 开发者从源码构建

使用 Linux 容器、BuildKit 和支持 `up --wait` 的 Docker Compose v2。在仓库根目录执行命令，先确认 Docker 上下文指向本机。以下示例固定项目名 `suixing`，换名会换一组卷。每份数据库只运行一个 app 实例。

- 构建阶段用 Go 1.26.3。完整镜像目标为 linux/amd64。先将自行验签的 Flutter Android 安装包复制到 `deploy/bundle/suixing.apk`，该文件被 Git 忽略。Dockerfile 固定樱花客户端版本和 SHA-256。跨架构构建需要能执行目标架构的 Alpine 命令。
- 只做服务端开发可运行 `docker build --target server -t suixing-dev .`，此目标跳过樱花和 APK。仓库内 Compose 也可直接运行已经导入的完整镜像，跳过下面的 build 命令并使用 `up --no-build`。旧版单隧道模式或 SSH 需要通过本地 Compose 覆盖文件增加对应的只读密钥挂载。面板模式由启动器自己管理令牌。
- 首次构建需要基础镜像、Go 模块和 Alpine 软件包。断网环境需预先准备完整构建缓存或已验收的匹配架构镜像。Go 版本或生产代码目录变更时同步检查 Dockerfile 和 `.dockerignore` 白名单。
- 建议将环境变量放在 NAS 的私有部署设置里。可配置源、面板映射和可选的模型地址白名单，勿填登录信息、访问令牌或模型密钥。不要把含私有域名的配置输出或日志原样公开。

| 配置 | 用法 |
| --- | --- |
| `PUBLIC_ORIGIN` | 默认 `http://127.0.0.1:8080` 只用于容器内。私网改成浏览器看到的完整 HTTPS 源，如 `https://assistant.example.invalid:8443`。使用小写域名，保留非默认端口，省略默认 443、路径、查询和尾斜杠 |
| `MODEL_ALLOWLIST` | 可留空。多个自定义 HTTPS 模型基础地址用英文逗号分隔，避免在地址里夹带凭据 |
| `PORT` | 固定为 `9000`，仅供 Nginx 在回环上使用 |
| `DATA_DIR` | `/var/lib/suixing/data`，独立可写卷 `data` 存放 SQLite 数据库、会话和对话等敏感信息 |
| `KEY_DIR` | `/var/lib/suixing/private`，独立可写卷 `private` 存放 `master.key` 与首次初始化文件 `initialize.txt` |
| `SUI_PANEL_BIND` | Compose 发布地址默认 `127.0.0.1`。需要局域网管理时，设为 NAS 真实内网 IPv4 地址 |
| `SUI_PANEL_PORT` | Compose 在 NAS 上占用的端口，默认 7102。容器端固定 `7102/tcp` |
| `SUI_FRP_ENABLED` | 完整镜像默认 `panel`。持久化目录为 `/var/lib/suixing/sakura` |

## Compose 启动和自检

```sh
# 将示例 IP 替换为 NAS 管理网地址，或不设置此变量以限定本机访问
export SUI_PANEL_BIND=192.168.71.20
export PUBLIC_ORIGIN=http://127.0.0.1:8080
docker compose -p suixing -f compose.yaml config --quiet
docker compose -p suixing -f compose.yaml build app
docker compose -p suixing -f compose.yaml up -d --wait app
docker compose -p suixing -f compose.yaml ps
docker compose -p suixing -f compose.yaml exec -T app sh -ec '
  test "$(id -u)" = 10001
  test -w "$DATA_DIR"
  test -w "$KEY_DIR"
  test -w /tmp
  test -w /var/lib/suixing/sakura
  sakura-panel check
  test -s "$DATA_DIR/assistant.sqlite"
  test -s "$KEY_DIR/master.key"
  nginx -e stderr -t -c /etc/nginx/nginx.conf
  /usr/local/bin/healthcheck.sh
  netstat -lnt
'
```

预期 app 为 healthy，PORTS 只发布 7102，8080 和 9000 仅在 IPv4 回环上监听。可用 `docker compose -p suixing exec app sakura-panel` 查看面板密码。镜像健康检查每 30 秒经 Nginx 请求首页和同源 `POST /api/state`，两次均须返回 200。探针跳过代理环境变量，不跟随重定向，不打印响应或读取初始化码。面板模式还会比对本机 TLS 证书并校验 WebUI 首页。检查无法证明隧道、登录、模型或对话可用。

## 可选的其他私网入口

以下旧版双容器配置只供已有 Tailscale 部署使用。使用内置樱花 FRP 时跳过本节。需要 Tailscale 时保持 `SUI_FRP_ENABLED=0`，按 `deploy/tunnel/README.md` 配好 edge。示例域名仅为占位。

```sh
export PUBLIC_ORIGIN=https://assistant.example.invalid:8443
docker compose -p suixing -f compose.yaml -f deploy/compose.tunnel.yaml config --quiet
docker compose -p suixing -f compose.yaml -f deploy/compose.tunnel.yaml up -d --wait
docker compose -p suixing -f compose.yaml -f deploy/compose.tunnel.yaml exec -T app /usr/local/bin/healthcheck.sh
```

- 后续管理沿用相同项目名、环境和文件组合。edge 提供 HTTPS，app 通过 `network_mode: service:edge` 共享网络命名空间。仅将入口转发到 `http://127.0.0.1:8080` 的根路径，不加端口映射、Host 网络或子路径。只让受信任的隧道组件共享该网络，它也能访问 9000。
- 保留外部 Host（含非默认端口）、Origin、X-Assistant、Cookie 和 Set-Cookie。不要伪造同源头、缓存或重试 POST。403 时检查浏览器的实际源和每一跳的头部。修改环境后用 `up -d` 重建配置，单纯 restart 不会加载新值。
- Nginx 先接收并限制请求体为 32768 字节，超限返回 413。响应关闭缓冲并发送 `Cache-Control: no-store`。watch 最长等待 8 秒，Go 写入时限 25 秒，Nginx 上游读取时限 30 秒，外层入口应留出至少 30 秒。
- 首次使用时，管理员仅在 NAS 受信任的本地终端私下查看 private 卷中的 `initialize.txt`，在私网 HTTPS 页面完成初始化。成功后该文件由程序移除。勿将内容复制进脚本、环境变量、日志或工单。

## 权限、停机和恢复

app 固定使用 UID/GID `10001:10001`，丢弃所有 capabilities，禁止提权。根文件系统只读。保留可写的 `/tmp` 内存盘供 Nginx 使用，三个命名卷也必须可写。新卷使用镜像中的目录属主和 0700 权限。改用 NAS 绑定目录时，预先创建三个不同的私有目录，核对 UID 映射、ACL 及 SQLite 文件锁支持。优先使用本机文件系统。不要让普通共享用户访问这些目录，不要通过给所有人写权限或让应用以 root 运行来绕过错误。

- 使用 Compose 的 `stop app` 停机。Tini 将 TERM 交给入口脚本，先停止樱花，再让 Nginx 停接新请求并等待最多 30 秒，再向 Go 发送 TERM。Compose 预留 40 秒。正在后台生成的回答仍可能中断。任一进程意外退出会终止同伴并让容器以非零状态结束。仅变成 unhealthy 不会触发 Docker 重启，先核对源、挂载、权限和进程。
- 更新前先停 app，对三个卷做同一时间点的完整备份，分开加密保管。记录对应镜像或代码版本与项目名。不要执行 `down -v` 或清理仍需保留的卷。
- 回退时停止 app，先保存现场，再恢复匹配的镜像、数据卷、密钥卷和樱花卷，保持权限并重新执行自检。已有数据库缺失或错配主密钥时服务会拒绝启动。不要生成替代密钥，也不要用空数据库覆盖旧数据。

## 离线回归

在同架构 Linux 主机上使用 Go 1.26.3、本地 Go 模块缓存、Bash 5.1 以上、curl、Python 3.10 以上和 PyYAML。确认回环 8080 和 9000 空闲。下面的临时目录可换成分配的独立测试目录。

```sh
mkdir -p ./tmp
GOTOOLCHAIN=local GOPROXY=off CGO_ENABLED=0 go build -p 2 -mod=readonly -trimpath -buildvcs=false -o ./tmp/assistant .
python3 -B qa/docker/check.py
python3 -B qa/docker/sakura.py
python3 -B qa/docker/smoke.py --assistant ./tmp/assistant --temp ./tmp --mock-nginx
```

静态检查验证 YAML、脚本和关键代理指令。冒烟测试只在临时副本中重定位挂载和配置路径，使用合成数据。带 `--mock-nginx` 时使用回环转发替身。已安装 Nginx 时去掉这个参数，用真实 Nginx 检查语法、请求体边界、进程退出和 8 秒模拟长轮询。两种模式都不访问模型。容器权限、卷和 Tini 仍须用基础版命令验证。
