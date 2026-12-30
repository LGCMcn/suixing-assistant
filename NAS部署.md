# 随行助手 NAS 部署

基础版只供容器内自检。应用服务 `app` 在同一个容器内依次经过 Nginx `127.0.0.1:8080` 和 Go `127.0.0.1:9000`。宿主机和局域网都没有业务端口。手机访问需要另配私网入口。

## 准备

使用 Linux 容器、BuildKit 和支持 `up --wait` 的 Docker Compose v2。在仓库根目录执行命令，先确认 Docker 上下文指向本机。以下示例固定项目名 `suixing`，换名会换一组卷。每份数据库只运行一个 app 实例。

- 构建阶段用 Go 1.26.3，关闭 CGO 和工具链自动切换。可在原生 amd64 或 arm64 主机构建。跨架构构建还需要能执行目标架构的 Alpine 命令。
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

## 接入私网

按 16 模块的 `deploy/tunnel/README.md` 配好 edge，再使用两个文件。示例域名仅为占位。16 的覆盖文件尚未合入时只用基础版。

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
python3 -B qa/docker/smoke.py --assistant ./tmp/assistant --temp ./tmp --mock-nginx
```

静态检查验证 YAML、脚本和关键代理指令。冒烟测试只在临时副本中重定位挂载和配置路径，使用合成数据。带 `--mock-nginx` 时使用回环转发替身。已安装 Nginx 时去掉这个参数，用真实 Nginx 检查语法、请求体边界、进程退出和 8 秒模拟长轮询。两种模式都不访问模型。容器权限、卷和 Tini 仍须用基础版命令验证。
