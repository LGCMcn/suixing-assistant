# 随行助手 NAS 部署

## 用一个镜像安装

适用于 Intel / AMD 的 Linux x86-64 NAS。一个容器包含服务端、SQLite、手机网页、Android 客户端安装包、Nginx、樱花 FRP 客户端及 SSH 执行模块。仅 Nginx `127.0.0.1:8080` 和 Go `127.0.0.1:9000` 在容器内监听。无需安装 Compose，勿加 `-p` 或使用宿主网络。

在 NAS 本地终端进入镜像所在目录，执行下面的命令。已导入的镜像可跳过第一行。

```sh
docker load -i 随行助手-v0.2.0-linux-amd64.tar
docker image inspect suixing-assistant:0.2.0 --format '{{.Os}}/{{.Architecture}}'
docker run --rm --network none --entrypoint cat suixing-assistant:0.2.0 /opt/suixing/NAS部署.md
```

### 准备手机的 HTTPS 入口

1. 在樱花 FRP 控制台创建**一条**指向 `127.0.0.1:8080` 的隧道。后端使用 HTTP。外部使用带可信证书的 HTTPS 域名，可使用已绑定域名和有效证书的自动 HTTPS 反代。确保只允许 HTTPS 进入应用。不要把直接透传的 TLS 发到 HTTP 端口，也不要把 9000 暴露给外部。
2. 保留外部 Host、Origin、Cookie、Set-Cookie 和 X-Assistant。若使用非默认端口，Host 和地址都必须包含该端口。公网地址和隧道策略由控制台决定，容器不能自动核实其证书和转发目的地。优先限制访问来源。
3. 在 NAS 的私有目录保存单行樱花访问密钥。示例路径为 `/srv/suixing-secrets/sakura_token`。用文件编辑器写入密钥，无引号、无前后空格。把文件属主设为 `10001:10001`，权限设为 `0400`。仅挂载这一个文件。请勿把密钥写进命令、Docker 环境参数、代码或镜像。
4. 把下面的示例域名、端口和隧道编号替换为控制台的实际值。未准备好入口时，可以删去两行 `SUI_FRP_` 变量、令牌挂载行和 `PUBLIC_ORIGIN` 行，先在容器内自检。此时手机无法联网访问。

```sh
docker run -d --name suixing --restart unless-stopped --stop-timeout 40 \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp:rw,noexec,nosuid,nodev,size=32m,mode=0700,uid=10001,gid=10001 \
  -v suixing_data:/var/lib/suixing/data \
  -v suixing_private:/var/lib/suixing/private \
  -e PUBLIC_ORIGIN=https://assistant.example.invalid:8443 \
  -e SUI_FRP_ENABLED=1 \
  -e SUI_FRP_TUNNEL_ID=123456 \
  --mount type=bind,src=/srv/suixing-secrets/sakura_token,dst=/run/secrets/sakura_token,readonly \
  -e SUI_CVM_ENABLED=0 \
  suixing-assistant:0.2.0
docker inspect --format '{{.State.Health.Status}}' suixing
```

健康检查先显示 starting，随后应为 healthy。检查只走容器回环，隧道是否畅通要从手机验证。启动脚本仅将令牌交给 frpc 子进程。FRP 原始输出不进容器日志，异常退出时可查看退出码。启用时必须有可读的 0400 令牌文件、单个数字隧道 ID 和小写 HTTPS 域名。未配置时默认关闭。

### 初始化和安装

- 在可信 NAS 终端运行 `docker exec suixing cat /var/lib/suixing/private/initialize.txt`。初始化码仅供本人首次创建管理员，成功后自动删除。不要公开终端截图或发送初始化码。
- 手机打开 `PUBLIC_ORIGIN`，在登录页或「我的账号」下载 Android APK。直接路径为 `/download/suixing.apk`，允许未登录设备下载。核对页面的 SHA-256，安装后填写相同的 HTTPS 地址。发布模式不接受 HTTP。使用受信任的证书，遇到证书告警应先修正入口。
- 即使未启用隧道，NAS 管理员也能用 `docker cp suixing:/opt/suixing/suixing.apk ./suixing.apk` 从容器取出 APK。版本更新必须使用原签名证书才能覆盖安装。私钥不在镜像内。
- 通过「账号管理」生成一次性邀请码。各账号在「大模型」填写自己的 API 端点、密钥和模型 ID。在「云服务器」单独填写腾讯云或阿里云凭据。自定义模型地址需在部署时配置 `MODEL_ALLOWLIST`。阿里云暂不创建 ECS。

### 让管理员通过 SSH 使用临时腾讯云实例

默认禁止购机。手机到 NAS 的樱花隧道只处理网页和 API 请求。NAS 到腾讯云 VPC 还需独立的私网路由。实例不分配公网 IP。没有私网路由时请保持购机关闭。

1. 阅读镜像内 `/opt/suixing/cvm-config.md` 和 `/opt/suixing/cvm-ssh.md`。用 `docker exec suixing cat` 加上文件路径即可查看。预先核对专用子账号权限、竞价库存、网络、费用、TAT 和自动生成 Ed25519 主机密钥的 Linux 镜像。
2. 在对应地域配置专用 CVM 登录密钥对。私钥文件须为 UID 10001 可读的 0400 普通文件。重建容器时沿用原来两个命名卷，在镜像名之前附加以下参数。将示例 ID 和用户替换成实际值。`cvm.env` 仅存放竞价计划十项参数，不能包含凭据。

```sh
  --env-file /srv/suixing-secrets/cvm.env \
  -e SUI_CVM_TRANSPORT=ssh \
  -e SUI_CVM_SSH_KEY_ID=skey-demo0001 \
  -e SUI_CVM_SSH_USER=ubuntu \
  --mount type=bind,src=/srv/suixing-secrets/cvm_login,dst=/run/secrets/cvm_login,readonly \
```

3. 检查安全组只允许来自服务端私网地址的 22 端口连接。确认准备承担费用后才将原命令里的 `SUI_CVM_ENABLED=0` 改为 `1`。在「云任务」逐条审核和确认。TAT 用于查询主机公钥，SSH 校验通过后才发命令。失败不会改用其他方式重发。任务完成、取消或失败都会尝试回收。
4. NAS 断电或云接口失败可能导致实例继续计费。遇到回收未确认，立即核查腾讯云控制台。不要依赖本地预算代替实际账单。更换容器前先核对运行中任务，停止旧容器，确认已备份两个卷。重建只替换容器，保留两个卷。

## 开发者从源码构建

使用 Linux 容器、BuildKit 和支持 `up --wait` 的 Docker Compose v2。在仓库根目录执行命令，先确认 Docker 上下文指向本机。以下示例固定项目名 `suixing`，换名会换一组卷。每份数据库只运行一个 app 实例。

- 构建阶段用 Go 1.26.3。完整镜像目标为 linux/amd64。先将自行验签的 Flutter Android 安装包复制到 `deploy/bundle/suixing.apk`，该文件被 Git 忽略。Dockerfile 固定樱花客户端版本和 SHA-256。跨架构构建需要能执行目标架构的 Alpine 命令。
- 只做服务端开发可运行 `docker build --target server -t suixing-dev .`，此目标跳过樱花和 APK。仓库内 Compose 也可直接运行已经导入的完整镜像，跳过下面的 build 命令并使用 `up --no-build`。启用樱花或 SSH 时通过本地 Compose 覆盖文件增加对应的只读密钥挂载。
- 首次构建需要基础镜像、Go 模块和 Alpine 软件包。断网环境需预先准备完整构建缓存或已验收的匹配架构镜像。Go 版本或生产代码目录变更时同步检查 Dockerfile 和 `.dockerignore` 白名单。
- 建议将环境变量放在 NAS 的私有部署设置里。只配置源和可选的模型地址白名单，勿填登录信息、访问令牌或模型密钥。不要把含私有域名的配置输出或日志原样公开。

| 配置 | 用法 |
| --- | --- |
| `PUBLIC_ORIGIN` | 默认 `http://127.0.0.1:8080` 只用于容器内。私网改成浏览器看到的完整 HTTPS 源，如 `https://assistant.example.invalid:8443`。使用小写域名，保留非默认端口，省略默认 443、路径、查询和尾斜杠 |
| `MODEL_ALLOWLIST` | 可留空。多个自定义 HTTPS 模型基础地址用英文逗号分隔，避免在地址里夹带凭据 |
| `PORT` | 固定为 `9000`，仅供 Nginx 在回环上使用 |
| `DATA_DIR` | `/var/lib/suixing/data`，独立可写卷 `data` 存放 SQLite 数据库、会话和对话等敏感信息 |
| `KEY_DIR` | `/var/lib/suixing/private`，独立可写卷 `private` 存放 `master.key` 与首次初始化文件 `initialize.txt` |

## 基础版启动和自检

```sh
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
  test -s "$DATA_DIR/assistant.sqlite"
  test -s "$KEY_DIR/master.key"
  nginx -e stderr -t -c /etc/nginx/nginx.conf
  /usr/local/bin/healthcheck.sh
  netstat -lnt
'
```

预期 app 为 healthy，PORTS 无发布项，8080 和 9000 仅在 IPv4 回环上监听。镜像健康检查每 30 秒经 Nginx 请求首页和同源 `POST /api/state`，两次均须返回 200。探针跳过代理环境变量，不跟随重定向，不打印响应或读取初始化码。它只验证基础服务，无法证明隧道、登录、模型或对话可用。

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

app 固定使用 UID/GID `10001:10001`，丢弃所有 capabilities，禁止提权。根文件系统只读。保留可写的 `/tmp` 内存盘供 Nginx 使用，两个命名卷也必须可写。新卷使用镜像中的目录属主和 0700 权限。改用 NAS 绑定目录时，预先创建两个不同的私有目录，核对 UID 映射、ACL 及 SQLite 文件锁支持。优先使用本机文件系统。不要让普通共享用户访问这些目录，不要通过给所有人写权限或让应用以 root 运行来绕过错误。

- 使用 Compose 的 `stop app` 停机。Tini 将 TERM 交给入口脚本，先让 Nginx 停接新请求并等待最多 30 秒，再向 Go 发送 TERM。Compose 预留 40 秒。正在后台生成的回答仍可能中断。任一进程意外退出会终止同伴并让容器以非零状态结束。仅变成 unhealthy 不会触发 Docker 重启，先核对源、挂载、权限和进程。
- 更新前先停 app，对两个卷做同一时间点的完整备份，分开加密保管。记录对应镜像或代码版本与项目名。不要执行 `down -v` 或清理仍需保留的卷。
- 回退时停止 app，先保存现场，再恢复匹配的镜像、数据卷和密钥卷，保持权限并重新执行自检。已有数据库缺失或错配主密钥时服务会拒绝启动。不要生成替代密钥，也不要用空数据库覆盖旧数据。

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
