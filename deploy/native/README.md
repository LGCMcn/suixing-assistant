# 随行助手 Linux amd64 便携版

普通用户可直接运行。Go 已内嵌网页，业务只听 IPv4 回环。无需 Docker、Nginx、root、Python 或在线安装器。本文中的命令均在解压后的包根执行。

## 首次启动

1. 选用受信任的普通用户和本地 Linux 文件系统。需要 /bin/bash（建议 4.4 或更新）、procfs、curl、GNU coreutils（含 realpath、sha256sum、stat）、util-linux 的 flock 和支持 -w 的 setsid。系统需有可用的 CA 根证书。当前用户要能执行包内程序，状态目录要支持 0700、0600、目录锁和 SQLite 文件锁。不要把私有目录放进公开共享、同步盘或解压目录。
2. **先限制管理端口**。默认 7101、7102 监听所有 IPv4 网卡。仅向可信管理网放行，禁止路由转发、外网映射和隧道暴露。无法限制时先用下方的本机配置。
3. 在可信终端运行以下命令。若解压丢失可执行位，先执行第一行。

~~~bash
chmod +x ./*.sh ./bin/assistant ./bin/sakura-panel ./bin/natfrp-service ./bin/frpc
./start.sh
./status.sh
~~~

只用本机回环管理、暂不启用樱花时，首次启动命令改用下面这一行。单次环境覆盖在下次启动时失效，长期设置请写入私有配置。

~~~bash
SUI_FRP_ENABLED=0 SUI_CONSOLE_ADDR=127.0.0.1:7101 ./start.sh
~~~

- 用内网 IP 访问 `https://内网IP:7101/`，仅本机管理时用 `https://127.0.0.1:7101/`。在浏览器里核对证书 SHA-256 与启动或状态输出的指纹，一致后再输入信息。指纹来自 `$KEY_DIR/console.sha256`。未能核实指纹时暂停登录。
- 未预置管理员时，按输出提示在可信终端本地读取 `$KEY_DIR/initialize.txt`，在管理入口创建首个管理员。创建成功后初始化码文件自动删除。终端启动和状态输出只显示位置。
- 访问 `https://内网IP:7102/` 前，用脚本提示的命令查看樱花面板证书指纹和密码，默认命令为 `./suixing.sh panel`。该命令要求交互式终端并会显示密码，勿录屏、重定向、贴到聊天或日志。
- 樱花隧道的本地目标填 `http://127.0.0.1:8080`，调整 PORT 时同步修改目标端口。外部入口用可信 HTTPS，保留原 Host 和 Origin。在管理页设置相应的公网源。自定义公网源生效后，直接访问回环首页可能得到 403。
- 停机用 `./stop.sh`。升级、备份和迁移前先停止业务，确认没有进行中的任务。启动脚本不会替你取消云资源。

## 目录和私有设置

默认 `SUI_HOME=$HOME/.local/share/suixing`。自定义时先导出绝对路径，启动、状态、停止、面板和安装命令使用同一用户及同一个 SUI_HOME。各目录自动按 0700 创建。已存在的目录也需当前用户独占，脚本不会自动改权限。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| PORT | 8080 | Go 业务端口，固定回环 |
| PUBLIC_ORIGIN | `http://127.0.0.1:$PORT` | 初始来源，已保存的公网设置可覆盖 |
| SUI_CONSOLE_ADDR | `0.0.0.0:7101` | HTTPS 管理入口，可改为本机或内网 IP 和端口 |
| DATA_DIR | `$SUI_HOME/data` | SQLite 等业务数据 |
| KEY_DIR | `$SUI_HOME/private` | 主密钥、初始化码、管理证书和指纹 |
| SUI_FRP_HOME | `$SUI_HOME/sakura` | 樱花登录、隧道、密码、证书 |
| SUI_FRP_ENABLED | panel | 设 0 关闭面板和启动器 |
| SUI_CVM_ENABLED | web | 新安装默认不购机，由网页显式配置。设 0 禁用 |
| SUI_CVM_TRANSPORT | ssh | 便携版使用 SSH |
| MODEL_ALLOWLIST | 空 | 可选初始模型端点列表 |

私有配置文件为 `$SUI_HOME/config.env`，可省略。使用 UTF-8，每行写一个 `KEY=value`，空行和以 # 开头的行忽略。等号后按字面读取，不加引号，不写 export，不展开变量、反引号或命令。进程环境优先于同名配置，未知项、重复项会报错。示例仅启用本机管理。

~~~ini
SUI_FRP_ENABLED=0
SUI_CONSOLE_ADDR=127.0.0.1:7101
SUI_CVM_ENABLED=0
~~~

首次创建时用 `umask 077`，已存在的文件先检查所有者和权限。配置与下表中的凭据文件必须为当前用户拥有的普通文件，权限 0600 或 0400，禁用符号链接。凭据文件使用绝对路径，放在包外私有目录，内容为单行文本。每项选择直接变量或对应的 `_FILE` 其一。建议优先用文件，避免密码进入命令历史或长期进程环境。

| 直接变量 | 对应的文件变量 | 接收者 |
| --- | --- | --- |
| SUI_ADMIN_USER | SUI_ADMIN_USER_FILE | assistant |
| SUI_ADMIN_PASSWORD | SUI_ADMIN_PASSWORD_FILE | assistant |
| SUI_FRP_WEBUI_PASSWORD | SUI_FRP_WEBUI_PASSWORD_FILE | sakura-panel init |
| SUI_FRP_TOKEN | SUI_FRP_TOKEN_FILE | sakura-panel init |

管理员用户名和密码须成对设置。首次预置后可从配置和环境中移除这些一次性选项，再妥善处理凭据文件。已有账号、面板配置不会因再次提供初始值而重置。樱花登录信息可在面板内设置，启动器可能自动恢复已有隧道。旧数据库中可能保存了已启用的云设置，需禁用时显式设 SUI_CVM_ENABLED=0。

## 运行和排障

- `./start.sh` 等待 `GET http://127.0.0.1:$PORT/healthz` 返回 HTTP 200，随后才启动樱花。探针使用 curl 原生回环 Host，不使用代理、不跟随重定向、不输出响应体。面板模式另执行 `sakura-panel check` 核对本地证书和首页。总就绪等待约 40 秒。检查不会登录隧道或调用云接口。
- `./status.sh` 读取本次启动的端口和路径，并重新探活。就绪返回 0，已停止返回 3，过渡状态或检查异常返回 1。`./stop.sh` 重复调用安全。不要编辑或删除 `$SUI_HOME/run` 下的运行标记。
- `./suixing.sh run` 在前台监管进程，适合 systemd 和排障。仅输出阶段性错误，不转发原始子进程输出。启动失败请检查端口占用、目录权限、摘要格式、管理员及樱花预置值、数据库与密钥是否成对。
- 手动停机通过私有目录的实例标记请求监管进程退出。监管进程核对直接子进程身份，先停官方启动器，再停 Go。任一意外退出会触发另一方清理。若监管进程被强制杀死，先人工核实本用户的残留进程及目录锁，避免盲目杀进程或并发写入。

## 可选的 systemd 用户服务

只在具备 systemd 用户管理器的会话使用。先把需要持久化的选项写入私有配置，停止手动实例。安装程序只在单元中记录包路径和 SUI_HOME。不要把凭据写入单元。安装会启用并立即启动，先用 --print 可仅预览。

~~~bash
./install-systemd.sh --print
./install-systemd.sh
./status.sh
systemctl --user status suixing-native.service
systemctl --user stop suixing-native.service
systemctl --user start suixing-native.service
~~~

用户服务随用户管理器启动。注销后继续运行和开机即启动取决于主机的用户管理器及 linger 策略，安装脚本不会修改系统策略。无需服务时执行 `./install-systemd.sh --uninstall`，保留配置和数据。

## 升级与接线

1. 停止旧实例。离线备份数据、密钥、樱花目录及私有配置，包含所有自定义路径。数据和对应主密钥必须配套保存，备份需独立保护。
2. 新版本解压到独立目录。保留原有包外状态路径。手动运行时从新目录启动。使用 systemd 时先用 systemctl 停止旧服务，再从新目录重新安装。验证状态和管理证书后再移除旧包。回退时恢复匹配版本的程序及成套备份。
3. 打包时将 `deploy/native/` 内的五个脚本直接复制到包根，保留 LF 和 0755 执行位。本说明可改名为 `README.native.md`。四个 Linux amd64 程序放进包根 bin 目录并赋执行权限。APK 放在包根，校验文件只含 64 个小写十六进制字符，可带末尾 LF。脚本固定设置 `SUI_APK_PATH` 为此 APK 的绝对路径，并将 `SUI_FRP_HOME` 和 `SUI_FRP_ENABLED` 传给 assistant。不要把私有设置或运行目录打进包。

~~~text
start.sh   stop.sh   status.sh   suixing.sh   install-systemd.sh
bin/assistant        bin/natfrp-service     bin/frpc     bin/sakura-panel
suixing.apk          suixing.apk.sha256
~~~

仓库中的离线回归见 `qa/native/README.md`。
