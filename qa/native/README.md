# 便携包离线回归

从仓库根执行。使用普通 Linux 用户、Python 3.10+ 及便携包运行依赖。指定可写的专用临时目录，需支持执行、目录锁、0700 和 0600 权限。测试会在其中创建临时子目录，使用合成 APK、假凭据、本地回环服务和模拟 systemctl。请在隔离网络的空闲环境运行，避免与已使用的 8080、7101、7102 端口冲突。

~~~bash
export TMPDIR=/absolute/path/to/private-test-directory
python3 -B qa/native/check.py
~~~

默认六组脚本回归覆盖后台与前台运行、面板开关、重复启动、业务端口占用、过期运行标记、子进程异常退出、升级保留、凭据隔离、配置权限、探活、指纹和用户单元安装卸载。另两组需指定本机架构可执行的 Go 二进制和本地 openssl。使用仓库匹配的 Go 工具链和预热的离线模块缓存。

~~~bash
export GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 GOTMPDIR="$TMPDIR"
export SUI_NATIVE_TEST_ASSISTANT="$TMPDIR/assistant"
export SUI_NATIVE_TEST_PANEL="$TMPDIR/sakura-panel"
go build -mod=readonly -buildvcs=false -o "$SUI_NATIVE_TEST_ASSISTANT" .
go build -mod=readonly -buildvcs=false -o "$SUI_NATIVE_TEST_PANEL" ./cmd/sakura-panel
python3 -B qa/native/check.py
~~~

Go 联调验证首次未预置的初始化码位置、四个文件选项、APK 下载、管理证书握手指纹、通过 HTTPS 管理接口保存测试公网源及重启后回环探活。樱花官方守护进程始终由测试程序替代，模拟面板仅绑定 127.0.0.1，供真实 `sakura-panel check` 验证临时自签证书及页面。不会访问示例域名、登录樱花或创建云资源。测试不会调用真实的 systemctl。

若本机具备 systemd-analyze，可单独检查渲染结果，无需安装或启动服务。

~~~bash
bash deploy/native/install-systemd.sh --print > "$TMPDIR/suixing-native.service"
systemd-analyze --man=no verify "$TMPDIR/suixing-native.service"
~~~
