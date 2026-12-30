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

# Tini sends signals only to this supervisor. Drain Nginx while Go can still reply.
app_pid=
proxy_pid=
cleanup() {
    trap '' TERM INT QUIT
    if [[ -n $proxy_pid && $proxy_pid != "${finished:-}" ]]; then
        # An early Go failure can precede Nginx installing its QUIT handler.
        if [[ ${finished:-} == "$app_pid" ]]; then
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

# Even a clean but unsolicited exit leaves the service incomplete.
status=0
wait -n -p finished "$app_pid" "$proxy_pid" || status=$?
if [[ ${finished:-} == "$app_pid" ]]; then
    echo "Go service exited unexpectedly ($status)." >&2
else
    echo "Nginx exited unexpectedly ($status)." >&2
fi
if (( status == 0 )); then status=1; fi
exit "$status"
