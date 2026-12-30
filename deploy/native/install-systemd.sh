#!/bin/bash -p
# Optional user service. No credentials in the unit or systemd environment.
set +x +v
set -euo pipefail
umask 077
unset SUI_ADMIN_USER SUI_ADMIN_PASSWORD SUI_FRP_WEBUI_PASSWORD SUI_FRP_TOKEN
unset SUI_ADMIN_USER_FILE SUI_ADMIN_PASSWORD_FILE SUI_FRP_WEBUI_PASSWORD_FILE SUI_FRP_TOKEN_FILE
fail() { printf '随行助手：%s\n' "$1" >&2; exit 1; }
name=suixing-native.service
marker='# Managed by SuiXing native installer'
root=$(dirname -- "$(realpath -- "$0")")
home=${SUI_HOME:-${HOME:?需要 HOME}/.local/share/suixing}
units=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
target=$units/$name
for path in "$root" "$home" "$units"; do
    [[ $path == /* && $path != *[[:cntrl:]]* ]] || fail '请使用不含控制字符的绝对路径。'
done

# Percent specifiers apply to both settings. Only ExecStart expands dollars.
quote() {
    local arg=$1
    arg=${arg//\\/\\\\}
    arg=${arg//\"/\\\"}
    arg=${arg//%/%%}
    if [[ $2 == exec ]]; then arg=${arg//\$/\$\$}; fi
    printf '"%s"' "$arg"
}
render() {
    cat <<EOF
$marker
[Unit]
Description=SuiXing Assistant (portable)

[Service]
Type=simple
Environment=$(quote "SUI_HOME=$home" env)
ExecStart=/bin/bash -p $(quote "$root/suixing.sh" exec) run
UMask=0077
NoNewPrivileges=yes
KillMode=mixed
TimeoutStopSec=35s
Restart=on-failure
RestartSec=5s

[Install]
WantedBy=default.target
EOF
}
[[ $# -le 1 ]] || fail '用法：install-systemd.sh [--print|--uninstall]'
case ${1-} in
    --print) render; exit 0 ;;
    --uninstall|'') ;;
    *) fail '用法：install-systemd.sh [--print|--uninstall]' ;;
esac

[[ ! -L $target ]] || fail '拒绝替换同名链接。'
if [[ -e $target ]]; then
    [[ -f $target && -O $target ]] && IFS= read -r first < "$target" && [[ $first == "$marker" ]] ||
        fail '拒绝修改其他同名服务。'
fi
systemctl --user show --property=Version --value >/dev/null ||
    fail '当前会话没有可用的 systemd 用户管理器，请使用 start.sh。'
if [[ ${1-} == --uninstall ]]; then
    [[ -f $target ]] || fail '未找到本脚本安装的用户单元。'
    loaded=$(systemctl --user show --property=FragmentPath --value "$name")
    [[ $loaded -ef $target ]] || fail '用户管理器加载的是另一个同名单元，已取消卸载。'
    systemctl --user disable --now "$name"
    rm -- "$target"
    systemctl --user daemon-reload
    echo '已卸载用户单元，保留所有配置和数据。'
    exit 0
fi
if systemctl --user is-active --quiet "$name"; then
    fail '同名服务已经运行。升级前请先停止旧服务。'
fi
if /bin/bash -p "$root/suixing.sh" status >/dev/null; then
    fail '请先用 stop.sh 停止手动启动的实例。'
else
    [[ $? == 3 ]] || fail '无法确认实例已停止。'
fi
mkdir -p -- "$units"
tmp=$(mktemp "$units/.suixing.XXXXXXXX")
trap 'rm -f -- "$tmp"' EXIT
render > "$tmp"
mv -fT -- "$tmp" "$target"
systemctl --user daemon-reload
systemctl --user enable --now "$name"
printf '已启用 %s。请稍后用 status.sh 检查就绪状态。\n' "$name"
