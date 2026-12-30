#!/bin/sh
set -eu
unset SUI_ADMIN_USER SUI_ADMIN_USER_FILE SUI_ADMIN_PASSWORD SUI_ADMIN_PASSWORD_FILE
unset SUI_FRP_TOKEN SUI_FRP_TOKEN_FILE SUI_FRP_WEBUI_PASSWORD SUI_FRP_WEBUI_PASSWORD_FILE
# Follow the Nginx -> Go -> SQLite path without caching the public hostname.
code=$(curl -q --silent --noproxy '*' --connect-timeout 1 --max-time 3 \
    --output /dev/null --write-out '%{http_code}' http://127.0.0.1:8080/healthz)
[ "$code" = 200 ]
if [ "${SUI_FRP_ENABLED:-0}" = panel ]; then
    sakura-panel check
fi
