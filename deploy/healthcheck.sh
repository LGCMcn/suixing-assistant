#!/bin/sh
set -eu

# Use the real proxy path. Do not follow redirects, use an ambient proxy or print responses.
origin=${PUBLIC_ORIGIN:?PUBLIC_ORIGIN is required}
probe() {
    code=$(curl -q --silent --noproxy '*' --connect-timeout 1 --max-time 3 \
        --output /dev/null --write-out '%{http_code}' \
        --header "Host: ${origin#*://}" "$@") || return 1
    [ "$code" = 200 ]
}
probe http://127.0.0.1:8080/
probe --header "Origin: $origin" --header 'Content-Type: application/json' \
    --header 'X-Assistant: settings-v1' --data '{}' http://127.0.0.1:8080/api/state
if [ "${SUI_FRP_ENABLED:-0}" = panel ]; then
    sakura-panel check
fi
