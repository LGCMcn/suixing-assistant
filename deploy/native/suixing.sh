#!/bin/bash -p
# Linux portable supervisor. Copy this directory's contents beside bin/.
set +x +v
set -euo pipefail
umask 077
export PATH=/usr/local/bin:/usr/bin:/bin

die() { printf '随行助手：%s\n' "$1" >&2; exit 1; }
usage() { die '用法：suixing.sh start|run|status|stop|panel'; }

admin=(SUI_ADMIN_USER SUI_ADMIN_PASSWORD SUI_ADMIN_USER_FILE SUI_ADMIN_PASSWORD_FILE)
panel=(SUI_FRP_WEBUI_PASSWORD SUI_FRP_TOKEN SUI_FRP_WEBUI_PASSWORD_FILE SUI_FRP_TOKEN_FILE)
options=(PORT PUBLIC_ORIGIN DATA_DIR KEY_DIR SUI_FRP_HOME SUI_CONSOLE_ADDR
         SUI_CVM_ENABLED SUI_CVM_TRANSPORT SUI_FRP_ENABLED MODEL_ALLOWLIST
         "${admin[@]}" "${panel[@]}")
# Pass only selected inputs over an anonymous pipe, never via env(1) arguments.
# Re-exec also keeps the caller's environment out of the long-lived supervisor.
if [[ ${1-} != --clean ]]; then
    [[ $# == 1 ]] || usage
    case $1 in start|run|stop|status|panel) ;; *) usage ;; esac
    exec 3< <(
        for key in HOME SUI_HOME "${options[@]}"; do
            printf '%s\0' "${!key+x}" "${!key-}"
        done
    )
    if [[ $1 == start ]]; then
        exec -c setsid -w /bin/bash -p "$0" --clean "$1"
    fi
    exec -c /bin/bash -p "$0" --clean "$1"
fi
shift
for key in HOME SUI_HOME "${options[@]}"; do
    IFS= read -r -d '' present <&3
    IFS= read -r -d '' value <&3
    if [[ $present ]]; then printf -v "$key" '%s' "$value"; fi
done
exec 3<&-
unset value
script=$(realpath -- "$0")
root=${script%/*}
bin=$root/bin

# Resolve aliases before creating anything. Never chmod existing user paths.
separate() {
    [[ $1 != "$2" && $1 != "$2/"* && $2 != "$1/"* ]] ||
        die '包、运行目录、数据、密钥与樱花目录不能相同或相互包含。'
}
directory() {
    local path=$1
    [[ $path == /* && $path != *[[:cntrl:]]* && ! -L ${path%/} ]] ||
        die '私有目录必须使用绝对路径，不能是符号链接。'
    path=$(realpath -m -- "$path")
    [[ $path != / ]] || die '不能使用根目录。'
    separate "$path" "$root"
    printf '%s\n' "$path"
}
private_dir() {
    mkdir -p -- "$1"
    [[ -d $1 && ! -L $1 && -O $1 && -x $1 && -w $1 && $(stat -c %a -- "$1") == 700 ]] ||
        die "请使用当前用户独占、权限为 0700 的可写 Linux 目录：$1"
}

home=$(directory "${SUI_HOME:-${HOME:?需要 HOME 或 SUI_HOME}/.local/share/suixing}")
run=$home/run
private_dir "$home"
private_dir "$run"
cd -- "$home"

panel_cmd() (
    cd -- "$SUI_FRP_HOME"
    export HOME="$SUI_FRP_HOME" SUI_FRP_HOME SUI_FRP_ENABLED
    if [[ ${1-} == init ]]; then export "${panel[@]}"; fi
    exec "$bin/sakura-panel" "$@"
)

# The configured public origin can change in the UI while running. Always
# let curl send its own loopback Host, with no proxy, redirects or response body.
probe_http() {
    local code
    [[ $PORT =~ ^[1-9][0-9]{0,4}$ ]] || return 1
    code=$(curl -q --silent --noproxy '*' --max-time 2 -o /dev/null -w '%{http_code}' \
        "http://127.0.0.1:$PORT/healthz") || return 1
    [[ $code == 200 ]]
}
fingerprint() {
    local path=$1/console.sha256 fp=''
    if [[ -f $path && ! -L $path && -O $path && -r $path ]]; then
        IFS= read -r fp < "$path" || :
        if [[ $fp =~ ^[[:xdigit:]]{64}$ || $fp =~ ^([[:xdigit:]]{2}:){31}[[:xdigit:]]{2}$ ]]; then
            printf '管理控制台 HTTPS 证书 SHA-256 指纹  %s\n' "$fp"
            return
        fi
    fi
    printf '未取得有效的控制台 HTTPS 指纹，请在本机检查 %s\n' "$path"
}
quote_arg() {
    printf "'%s'" "${1//\'/\'\\\'\'}"
}
hints() {
    printf '随行助手%s，业务回环地址 http://127.0.0.1:%s/ ，管理监听 %s。\n' "$1" "$PORT" "$SUI_CONSOLE_ADDR"
    fingerprint "$KEY_DIR"
    if [[ -f $KEY_DIR/initialize.txt ]]; then
        printf '仅在本机可信终端读取首次管理员初始化码文件 %s\n' "$KEY_DIR/initialize.txt"
    fi
    if [[ $SUI_FRP_ENABLED == panel ]]; then
        printf '仅在本机可信终端查看樱花证书指纹和面板密码\nSUI_HOME=%s SUI_FRP_HOME=%s SUI_FRP_ENABLED=panel /bin/bash -p %s panel\n' \
            "$(quote_arg "$home")" "$(quote_arg "$SUI_FRP_HOME")" "$(quote_arg "$script")"
    fi
}

# Only the supervisor holds the run lock. A stop requests this exact run to
# exit. No external PID, executable name or port is ever used as a kill target.
control() {
    local action=$1 current
    if flock -n 9; then
        echo '随行助手已停止。'
        [[ $action == stop ]] && exit 0
        exit 3
    fi
    if ! IFS= read -r current 2>/dev/null < "$run/active" || [[ ! $current =~ ^[0-9a-f-]{36}$ ]]; then
        die '正在切换运行状态，请稍后重试。'
    fi
    if [[ $action == status ]]; then
        [[ -f $run/ready.$current && ! -e $run/stop.$current ]] ||
            die '正在启动或停止。'
        # Reuse the non-secret settings of the live process even if config.env
        # has changed, or startup used one-shot path/port overrides.
        { IFS= read -r PORT && IFS= read -r KEY_DIR && IFS= read -r SUI_CONSOLE_ADDR &&
          IFS= read -r SUI_FRP_ENABLED && IFS= read -r SUI_FRP_HOME; } < "$run/ready.$current" ||
            die '就绪状态正在切换。'
        probe_http || die '服务进程仍在运行，但回环 /healthz 未返回 HTTP 200。'
        if [[ $SUI_FRP_ENABLED == panel ]]; then
            panel_cmd check </dev/null >/dev/null 2>&1 || die '业务正常，但未通过樱花面板证书及首页检查。'
        fi
        hints '运行中'
        exit 0
    fi
    : > "$run/stop.$current"
    flock -w 35 9 || die '等待停止超时，未强制终止任何外部进程。'
    echo '随行助手已停止。'
    exit 0
}
case $1 in
    stop|status) exec 9< "$run"; control "$1" ;;
    start|run)
        exec 9< "$run"
        flock -n 9 || die '已有实例运行或正在启动，请先检查 status。'
        ;;
    panel) [[ -t 0 && -t 1 ]] || die '仅在本机可信交互终端查看樱花密码。' ;;
    *) usage ;;
esac

# Literal KEY=value, including any #, spaces, quotes and extra = after the
# first separator. No shell evaluation. Caller-provided variables take priority.
read_config() {
    local file=$home/config.env line name value seen=' '
    [[ -e $file || -L $file ]] || return 0
    [[ -f $file && ! -L $file && -O $file && -r $file && $(stat -c %a -- "$file") =~ ^[46]00$ ]] ||
        die 'config.env 必须为当前用户的普通文件，权限 0600 或 0400。'
    if (( $(stat -c %s -- "$file") > 65536 )) || IFS= read -r -d '' line < "$file"; then
        die 'config.env 请使用不超过 64 KiB 的文本文件。'
    fi
    while IFS= read -r line || [[ $line ]]; do
        line=${line%$'\r'}
        [[ ! $line || $line == '#'* ]] && continue
        name=${line%%=*}
        value=${line#*=}
        [[ $line == *=* && $name =~ ^[A-Z_]+$ && " ${options[*]} " == *" $name "* &&
           $seen != *" $name "* ]] || die 'config.env 存在未知、重复或格式错误的配置项。'
        seen+="$name "
        if [[ ! -v $name ]]; then printf -v "$name" '%s' "$value"; fi
    done < "$file"
}
read_config
DATA_DIR=$(directory "${DATA_DIR:-$home/data}")
KEY_DIR=$(directory "${KEY_DIR:-$home/private}")
SUI_FRP_HOME=$(directory "${SUI_FRP_HOME:-$home/sakura}")
for dir in "$DATA_DIR" "$KEY_DIR" "$SUI_FRP_HOME"; do separate "$dir" "$run"; done
separate "$DATA_DIR" "$KEY_DIR"
separate "$DATA_DIR" "$SUI_FRP_HOME"
separate "$KEY_DIR" "$SUI_FRP_HOME"
SUI_FRP_ENABLED=${SUI_FRP_ENABLED:-panel}
[[ $SUI_FRP_ENABLED == panel || $SUI_FRP_ENABLED == 0 ]] || die 'SUI_FRP_ENABLED 仅支持 panel 或 0。'

if [[ $1 == panel ]]; then
    [[ $SUI_FRP_ENABLED == panel && -d $SUI_FRP_HOME ]] || die '樱花面板未启用或尚未初始化。'
    private_dir "$SUI_FRP_HOME"
    panel_cmd
    exit
fi

PORT=${PORT:-8080}
[[ $PORT =~ ^[1-9][0-9]{0,4}$ ]] && (( PORT <= 65535 )) || die 'PORT 无效。'
PUBLIC_ORIGIN=${PUBLIC_ORIGIN:-http://127.0.0.1:$PORT}
[[ $PUBLIC_ORIGIN == "http://127.0.0.1:$PORT" || $PUBLIC_ORIGIN =~ ^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?$ ]] ||
    die 'PUBLIC_ORIGIN 应为本机回环源或不带路径的 HTTPS 源。'
SUI_APK_PATH=$root/suixing.apk
SUI_CONSOLE_ADDR=${SUI_CONSOLE_ADDR:-0.0.0.0:7101}
SUI_CVM_ENABLED=${SUI_CVM_ENABLED:-web}
SUI_CVM_TRANSPORT=${SUI_CVM_TRANSPORT:-ssh}
[[ $SUI_CVM_ENABLED == web || $SUI_CVM_ENABLED == 0 ]] || die '便携版 SUI_CVM_ENABLED 仅支持 web 或 0。'
[[ $SUI_CVM_TRANSPORT == ssh ]] || die '便携版请使用 SUI_CVM_TRANSPORT=ssh。'
credential() {
    local name=$1 file=${1}_FILE path
    if [[ -v $name ]]; then
        [[ ! -v $file && -n ${!name} ]] || die "$name 不能为空或与 $file 同时设置。"
    elif [[ -v $file ]]; then
        path=${!file}
        [[ $path == /* && -f $path && ! -L $path && -O $path && -r $path &&
           $(stat -c %a -- "$path") =~ ^[46]00$ ]] ||
            die "$file 需为绝对路径，指向当前用户权限 0400 或 0600 的普通文件。"
    fi
}
credential SUI_ADMIN_USER
credential SUI_ADMIN_PASSWORD
if [[ -v SUI_ADMIN_USER || -v SUI_ADMIN_USER_FILE || -v SUI_ADMIN_PASSWORD || -v SUI_ADMIN_PASSWORD_FILE ]]; then
    [[ ( -v SUI_ADMIN_USER || -v SUI_ADMIN_USER_FILE ) && ( -v SUI_ADMIN_PASSWORD || -v SUI_ADMIN_PASSWORD_FILE ) ]] ||
        die '预置管理员需要同时设置用户名和密码。'
fi
command -v curl >/dev/null || die '缺少 curl。'
need_binary() {
    [[ -f $bin/$1 && -x $bin/$1 ]] || die "缺少可执行文件 bin/$1，请检查解包及执行权限。"
}
need_binary assistant
[[ -f $SUI_APK_PATH && ! -L $SUI_APK_PATH && -f $SUI_APK_PATH.sha256 && ! -L $SUI_APK_PATH.sha256 ]] ||
    die '缺少 suixing.apk 或 suixing.apk.sha256。'
digest=$(sha256sum < "$SUI_APK_PATH")
[[ ${digest%% *} == "$(< "$SUI_APK_PATH.sha256")" ]] || die 'APK 校验失败，请检查安装包和纯十六进制摘要。'
private_dir "$DATA_DIR"
private_dir "$KEY_DIR"
exec 8< "$DATA_DIR" 7< "$KEY_DIR"
flock -n 8 && flock -n 7 || die '数据或密钥目录正被使用。'
if [[ $SUI_FRP_ENABLED == panel ]]; then
    credential SUI_FRP_WEBUI_PASSWORD
    credential SUI_FRP_TOKEN
    for name in sakura-panel natfrp-service frpc; do need_binary "$name"; done
    private_dir "$SUI_FRP_HOME"
    exec 6< "$SUI_FRP_HOME"
    flock -n 6 || die '樱花目录正被使用。'
    panel_cmd init 7<&- 8<&- 9<&- </dev/null >/dev/null 2>&1 ||
        die '樱花初始化失败，请检查面板设置、权限及已有配置。'
fi
unset "${panel[@]}"

start_app() {
    export HOME="$home" PORT PUBLIC_ORIGIN DATA_DIR KEY_DIR SUI_APK_PATH SUI_CONSOLE_ADDR
    export SUI_CVM_ENABLED SUI_CVM_TRANSPORT SUI_FRP_HOME SUI_FRP_ENABLED MODEL_ALLOWLIST "${admin[@]}"
    exec "$bin/assistant"
}
start_launcher() {
    cd -- "$SUI_FRP_HOME"
    export HOME="$SUI_FRP_HOME" NATFRP_SERVICE_WD="$SUI_FRP_HOME" NATFRP_FRPC_PATH="$bin/frpc"
    exec "$bin/natfrp-service" --daemon
}
owned_child() {
    local stat state parent rest
    [[ -n $1 ]] && IFS= read -r stat 2>/dev/null < "/proc/$1/stat" || return 1
    read -r state parent rest <<< "${stat##*) }"
    [[ $state != Z && $state != X && $parent == "$BASHPID" ]]
}
terminate_child() {
    local pid=$1 i
    [[ $pid ]] || return 0
    if owned_child "$pid"; then
        kill -TERM "$pid" 2>/dev/null || :
        for ((i=0; i<100; i++)); do
            owned_child "$pid" || break
            sleep 0.1
        done
        if owned_child "$pid"; then kill -KILL "$pid" 2>/dev/null || :; fi
    fi
    wait "$pid" 2>/dev/null || :
}
cleanup() {
    trap '' TERM INT QUIT HUP
    set +e
    rm -f -- "$run/ready.$instance"
    terminate_child "$launcher"
    terminate_child "$app"
    rm -f -- "$run/stop.$instance" "$run/active"
}
check_children() {
    [[ ! -e $run/stop.$instance ]] || exit 0
    owned_child "$app" || die 'Go 服务意外退出，请检查端口、管理员设置、数据库和密钥。'
    [[ ! $launcher ]] || owned_child "$launcher" || die '樱花启动器意外退出，请检查 7102 端口和配置。'
}
supervise() {
    app= launcher=
    IFS= read -r instance < /proc/sys/kernel/random/uuid
    printf '%s\n' "$instance" > "$run/active"
    trap cleanup EXIT
    trap 'exit 0' TERM INT QUIT HUP
    start_app 6<&- 9<&- </dev/null >/dev/null 2>&1 &
    app=$!
    unset "${admin[@]}"
    # Never activate saved tunnels before the local application is listening.
    local deadline=$((SECONDS + 40))
    while true; do
        sleep 0.2
        check_children
        if probe_http; then break; fi
        (( SECONDS < deadline )) || die '等待回环 /healthz 返回 HTTP 200 超时。'
    done
    check_children
    if [[ $SUI_FRP_ENABLED == panel ]]; then
        start_launcher 7<&- 8<&- 9<&- </dev/null >/dev/null 2>&1 &
        launcher=$!
        until panel_cmd check </dev/null >/dev/null 2>&1; do
            check_children
            (( SECONDS < deadline )) || die '等待樱花面板就绪超时。'
            sleep 0.2
        done
        check_children
    fi
    printf '%s\n' "$PORT" "$KEY_DIR" "$SUI_CONSOLE_ADDR" "$SUI_FRP_ENABLED" "$SUI_FRP_HOME" > "$run/ready.$instance"
    if [[ $1 == start ]]; then
        printf 'ready\n'
        exec >/dev/null 2>&1
    else
        hints '已启动'
    fi
    while true; do sleep 1; check_children; done
}

if [[ $1 == run ]]; then
    supervise run
else
    # Keep stderr attached until readiness or a sanitized startup error.
    IFS= read -r reply < <(supervise start </dev/null) && [[ $reply == ready ]] || exit 1
    hints '已启动'
fi
