#!/bin/bash
set -eu
umask 077

: "${PUBLIC_ORIGIN:?PUBLIC_ORIGIN is required}"
if [[ ${PORT:-} != 9000 || ${DATA_DIR:-} != /var/lib/suixing/data || ${KEY_DIR:-} != /var/lib/suixing/private ]]; then
    echo 'Use the image port and mount paths defined in compose.yaml.' >&2
    exit 1
fi
for dir in "$DATA_DIR" "$KEY_DIR" /tmp; do
    if [[ ! -d $dir || ! -w $dir || ! -x $dir ]]; then
        echo "Missing or unwritable directory: $dir" >&2
        exit 1
    fi
done
if [[ $DATA_DIR -ef $KEY_DIR ]]; then
    echo 'Data and private mounts must be distinct.' >&2
    exit 1
fi

unset NATFRP_TOKEN NATFRP_TARGET
case ${SUI_FRP_ENABLED:-0} in
    0) ;;
    1)
        # Accept a single canonical HTTPS origin and exactly one tunnel.
        label='[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?'
        if [[ ! $PUBLIC_ORIGIN =~ ^https://($label\.)+$label(:[1-9][0-9]{0,4})?$ ]]; then
            echo 'Sakura FRP requires a lowercase HTTPS domain without a path.' >&2
            exit 1
        fi
        authority=${PUBLIC_ORIGIN#https://}
        if [[ $authority == *:* ]] && (( ${authority##*:} == 443 || ${authority##*:} > 65535 )); then
            echo 'Invalid public port. Omit the default HTTPS port.' >&2
            exit 1
        fi
        if [[ ! ${SUI_FRP_TUNNEL_ID:-} =~ ^[1-9][0-9]{0,17}$ ]] || ! command -v frpc >/dev/null; then
            echo 'Sakura FRP requires the bundled client and a numeric tunnel ID.' >&2
            exit 1
        fi
        token_file=/run/secrets/sakura_token
        if [[ ! -f $token_file || -L $token_file || ! -r $token_file || -w $token_file ]] ||
           [[ $(stat -c %a "$token_file") != 400 || $(stat -c %s "$token_file") -gt 1024 ]]; then
            echo 'Mount a read-only Sakura token file with mode 0400.' >&2
            exit 1
        fi
        ;;
    *) echo 'SUI_FRP_ENABLED must be 0 or 1.' >&2; exit 1 ;;
esac

run_frp() {
    # Only this child reads the token. Do not put it in argv or Docker logs.
    local -a lines
    mapfile -t lines < "$token_file"
    if (( ${#lines[@]} != 1 )) || [[ ! ${lines[0]%$'\r'} =~ ^[[:graph:]]+$ ]]; then
        echo 'Sakura token must be a single non-empty line.' >&2
        exit 1
    fi
    export NATFRP_TOKEN="${lines[0]%$'\r'}" NATFRP_TARGET="$SUI_FRP_TUNNEL_ID"
    cd /tmp
    exec frpc --no_check_update </dev/null >/dev/null 2>&1
}

# Tini sends signals only to this supervisor. Drain Nginx while Go can still reply.
app_pid=
proxy_pid=
frp_pid=
cleanup() {
    trap '' TERM INT QUIT
    if [[ -n $frp_pid && $frp_pid != "${finished:-}" ]]; then
        kill -TERM "$frp_pid" 2>/dev/null || true
        wait "$frp_pid" || true
    fi
    if [[ -n $proxy_pid && $proxy_pid != "${finished:-}" ]]; then
        # A failed child can exit before Nginx installs its QUIT handler.
        if [[ -n ${finished:-} ]]; then
            kill -TERM "$proxy_pid" 2>/dev/null || true
        else
            kill -QUIT "$proxy_pid" 2>/dev/null || true
        fi
        wait "$proxy_pid" || true
    fi
    if [[ -n $app_pid && $app_pid != "${finished:-}" ]]; then
        kill -TERM "$app_pid" 2>/dev/null || true
        wait "$app_pid" || true
    fi
}
trap cleanup EXIT
trap 'exit 0' TERM INT QUIT

nginx -e stderr -t -c /etc/nginx/nginx.conf
assistant &
app_pid=$!
nginx -e stderr -c /etc/nginx/nginx.conf -g 'daemon off;' &
proxy_pid=$!
children=("$app_pid" "$proxy_pid")
if [[ ${SUI_FRP_ENABLED:-0} == 1 ]]; then
    run_frp &
    frp_pid=$!
    children+=("$frp_pid")
fi

# Even a clean but unsolicited exit leaves the service incomplete.
status=0
wait -n -p finished "${children[@]}" || status=$?
if [[ ${finished:-} == "$app_pid" ]]; then
    echo "Go service exited unexpectedly ($status)." >&2
elif [[ -n $frp_pid && ${finished:-} == "$frp_pid" ]]; then
    echo "Sakura FRP exited unexpectedly ($status). Check the token and tunnel configuration." >&2
else
    echo "Nginx exited unexpectedly ($status)." >&2
fi
if (( status == 0 )); then status=1; fi
exit "$status"
