# 随行助手 v0.4.0 · NAS 部署与升级

适用于 Intel / AMD 64 位 Linux NAS。两种方式任选一种。两者包含相同的手机网页、已签名 Android APK、樱花官方 Linux AMD64 启动器 3.1.9、frpc 和管理面板。业务服务仅监听回环。初次部署不购买云机。第三方程序遵循各自许可。

**已有 v0.3.0 的用户**请先看下方升级步骤。保留原来的数据、密钥和樱花目录。未确认公网证书可信、域名匹配前，先用内网设置入口。

## 方式一 · 免 Docker

先从 NAS 防火墙限制 7101、7102 只能由可信内网访问。在本机 Linux 文件系统用普通用户解压并运行。需要 Bash、curl、GNU coreutils、util-linux 和系统 CA 证书。

~~~sh
tar -xzf 随行助手-v0.4.0-linux-amd64.tar.gz
cd suixing-0.4.0-linux-amd64
./start.sh
./status.sh
~~~

打开 `https://NAS内网IP:7101`。核对浏览器证书 SHA-256 与启动输出一致。没有预置管理员时，从启动提示所列的 `initialize.txt` 读取一次性初始化码。服务数据默认独立保存在 `~/.local/share/suixing`。停止用 `./stop.sh`。需要自启动可安装随包提供的 systemd 用户服务。详见[便携版说明](deploy/native/README.md)或包内 README.md。

## 方式二 · 单 Docker 镜像

在 NAS 图形界面导入 `随行助手-v0.4.0-linux-amd64.tar`，选择 `suixing-assistant:0.4.0` 新建容器。使用桥接网络，按下表配置持久卷和端口。不要开启特权模式或 Host 网络。

| 类型 | NAS 端 | 容器端 |
| --- | --- | --- |
| 应用设置 HTTPS | 管理网 IP 的 7101 | 7101/tcp |
| 樱花官方 WebUI | 管理网 IP 的 7102 | 7102/tcp |
| 数据卷 | 独立持久卷 | /var/lib/suixing/data |
| 密钥卷 | 独立持久卷 | /var/lib/suixing/private |
| 樱花卷 | 独立持久卷 | /var/lib/suixing/sakura |

端口仅向管理内网放行。如果 NAS 只能绑定全部网卡，请先配置防火墙。8080 和 9000 留在容器内部。目录绑定时提前授予 UID/GID 10001 读写权限，权限建议 0700。用 Docker 命名卷时由镜像提供初始权限。

### 可选的首次环境变量

在 NAS 的「环境变量」中填写。未使用的变量直接省略，不要设置为空字符串。用户名和密码成对使用。

| 变量 | 首次启动时的用途 |
| --- | --- |
| `SUI_ADMIN_USER` | 初始管理员用户名，2–40 个汉字、字母、数字、点、横线或下划线 |
| `SUI_ADMIN_PASSWORD` | 初始管理员密码，去除首尾空白后至少 12 个字符，原文最多 512 字节 |
| `SUI_FRP_WEBUI_PASSWORD` | 樱花 WebUI 独立密码，至少 8 个字符，原文最多 512 字节，单行 |
| `SUI_FRP_TOKEN` | 樱花账号访问密钥。也可留到 7102 官方面板中录入 |

每项均支持对应的 `_FILE` 变量，指向已经只读挂载到容器内的绝对路径。两种来源只能选一种。建议用私有单行文件，避免明文出现在容器检查信息中。首次初始化成功后可移除这些变量并保留三个卷重建。已有管理员和已有樱花配置不会因改变这些变量被覆盖。

### 用命令行部署

下面的 IP 请替换成 NAS 管理网实际地址。示例使用新命名卷。已有安装请使用实际卷名。

~~~sh
docker load -i 随行助手-v0.4.0-linux-amd64.tar
docker run -d --name suixing --restart unless-stopped --stop-timeout 40 \
  --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  --tmpfs /tmp:rw,noexec,nosuid,nodev,size=32m,mode=0700,uid=10001,gid=10001 \
  -p 192.168.71.20:7101:7101 -p 192.168.71.20:7102:7102 \
  -v suixing-data:/var/lib/suixing/data \
  -v suixing-private:/var/lib/suixing/private \
  -v suixing-sakura:/var/lib/suixing/sakura \
  suixing-assistant:0.4.0
docker exec suixing cat /var/lib/suixing/private/console.sha256
~~~

打开 `https://NAS内网IP:7101`，核对浏览器证书 SHA-256 与上面命令或 NAS 容器日志中的指纹一致。若不一致，不要登录。没有预置管理员时，在可信本机终端用 `docker exec suixing cat /var/lib/suixing/private/initialize.txt` 查看初始化码。创建管理员成功后自动删除。不要分享终端截图。

## 在网页完成配置

1. **我的账号**可改登录名、昵称、头像和密码。**账号管理**可改站点昵称、注册方式、邀请码和账号状态。头像只上传裁切压缩后的 JPEG。站点名称对访客可见。
2. **系统设置 → 访问与模型**填写完整公网 HTTPS 源，例如 `https://assistant.example.com:8443`。保留非默认端口，省略 443、路径、查询和尾斜线。填入受信任的自定义模型基础地址，每行一个。保存须验证管理员密码，新设置立即生效。改错后仍能用 7101 修正。
3. **系统设置 → 樱花内网穿透**可打开官方面板、核对面板证书指纹、查看端口状态和更改面板密码。新密码写入樱花卷私有文件，重启后应用并清除。原密码和令牌不会从网页接口返回。没有预置密码时，Docker 在可信终端用 `docker exec suixing sakura-panel` 查看，便携版用 `./suixing.sh panel`。面板端口已就绪只表示监听正常。
4. 打开 `https://NAS内网IP:7102`，按上一步核对指纹，使用独立 WebUI 密码连接。在官方设置中登录樱花，选择或创建隧道。**本地 HTTP 目标用 `127.0.0.1:8080`**。Docker 内由 Nginx 反代至回环 9000，便携版由 Go 直接监听 8080。勿穿透 7101、7102 或 9000。
5. 在公网入口配置可信证书链，证书 SAN 必须包含实际域名。自签名、证书过期或域名不匹配时，请先修正隧道端的证书或换用有匹配证书的域名。修改应用的公网地址不会签发证书。保留原 Host、Origin 和非标准端口，避免自动重试 POST。403 时检查公网地址、代理转发和登录状态。不要关闭客户端的 TLS 验证。
6. **大模型**支持每个账号单独配置 DeepSeek、OpenAI、Claude 等的 API Key、协议、端点和模型。自定义端点要先获管理员允许。**云服务器**保存各账号自己的腾讯云或阿里云密钥。不要把真实密钥粘贴到对话或命令中。
7. 手机在公网证书有效后打开网页，从登录页或「我的账号」下载 APK，核对页面 SHA-256。APK 连接地址使用相同公网源。Docker 也可执行 `docker cp suixing:/opt/suixing/suixing.apk ./suixing.apk`。新管理界面和多步计划使用手机浏览器，包内 APK 沿用前版。

## 云任务和费用

在「系统设置」填写腾讯云地域对应的可用区、机型、Linux 镜像、VPC、子网、安全组、出价、时长、单次预留分和每日预算分，选择 SSH 或 TAT。SSH 需 NAS 可达云机私网、镜像已安装 TAT 与 sshd、每台实例有独立主机密钥。上传专用密钥对的无口令私钥时限制 24 KiB。也可使用服务端只读挂载的 SSH 凭据。详见镜像内 /opt/suixing 或便携包根目录的 cvm-config.md、cvm-ssh.md。

- 完整镜像和便携包默认 `SUI_CVM_ENABLED=web`，新安装默认关闭购机。管理员明确勾选、验证密码开启后，每笔提交仍要确认。设为 `0` 强制禁止新购机。Docker 兼容 `1` 环境变量模式。已有任务仍会尝试回收。
- 「云任务 → 多步计划」可让模型规划或手工编辑 1–5 步，审核后在一台临时云机顺序执行，失败即停。请事先在可信镜像中准备工具和项目。没有自动上传本地目录。执行结束后获取最多 8 KiB 合并输出，选择片段并确认后可发给模型分析。真实模型调用也可能计费。
- 使用最小权限云子账号。只从服务端私网放行所需 SSH 连接，隔离云机对 NAS 管理网络的访问。阿里云只有凭据管理和离线选型。预留并非账单上限，断网、断电或云接口失败可能导致继续计费。出现「回收需处理」请立即在腾讯云控制台核对实例和账单。

## 升级、回退和环境覆盖

- 从 v0.3.0 升级时，先确认没有运行中或待回收任务，停止旧服务，备份旧镜像和三个持久卷。新容器继续挂载**原来的卷**，新增 7101 映射，保留 7102。沿用原 PUBLIC_ORIGIN。旧容器如显式设置了 `SUI_CVM_ENABLED=0`，网页只能查看，改为 `web` 并重建容器可开放配置。切勿启动两个实例共写一套数据。
- 从 Docker 迁移到免 Docker 时，停机后将三个卷内容分别复制到包外同一 SUI_HOME 下的 data、private、sakura。不要额外嵌套一层目录。仅在副本上把所有者调整为运行用户，确保目录权限 0700，密钥文件 0600。写入环境配置时保留既有公网地址，首次迁移建议 `SUI_CVM_ENABLED=0`。用原账号登录验证后再恢复隧道。出现创建管理员页请先检查数据路径。
- 公网源和端点列表首次使用 `PUBLIC_ORIGIN` 和 `MODEL_ALLOWLIST`。网页保存后以数据库配置为准。公网源留空回到启动环境地址。存储路径、端口映射、开机自启及强制禁用开关仍在宿主机配置。自签名管理证书存放在 private 卷，三年有效。到期后停机，备份并移走 console.pem，再启动并重新核对新指纹。保留 master.key。
- `SUI_FRP_ENABLED=0` 可关闭樱花。`panel` 是完整包默认模式。Docker 仍支持旧单隧道模式 `1`，需配置 HTTPS 的 PUBLIC_ORIGIN、数字 SUI_FRP_TUNNEL_ID 和只读挂载的单行 /run/secrets/sakura_token，属主 10001、权限 0400。

## Compose 和源码构建

导入镜像后在仓库根执行，可使用 Compose 的 `SUI_CONSOLE_PORT`、`SUI_PANEL_PORT` 改宿主端口。默认绑定回环，示例改为 NAS 内网地址。部署环境修改后用原项目名重建。

~~~sh
export SUI_PANEL_BIND=192.168.71.20
docker compose -p suixing -f compose.yaml config --quiet
docker compose -p suixing -f compose.yaml up -d --no-build --wait app
docker compose -p suixing -f compose.yaml ps
~~~

健康检查通过 Nginx 请求回环 /healthz 并检查数据库响应。面板模式另核对樱花证书和首页。该检查不验证公网隧道或云账单。

从源码构建时先把自行验签的 APK 放在 deploy/bundle/suixing.apk。使用支持 BuildKit 的引擎运行 `docker build --platform linux/amd64 -t suixing-assistant:0.4.0 .`。构建阶段下载并核验官方启动器压缩包。开发用 `--target server` 可跳过樱花与 APK。便携版可用 `bash scripts/release/native-amd64.sh 四个程序所在目录 已签名APK 新输出.tar.gz` 打包。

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
