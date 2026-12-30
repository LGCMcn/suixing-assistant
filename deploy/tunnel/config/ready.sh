#!/bin/sh
# Check local CLI state only. Never copy login URLs or status into health logs.
set -eu
export LC_ALL=C
case "${PUBLIC_ORIGIN:-}" in
    https://*.*.ts.net) host=${PUBLIC_ORIGIN#https://} ;;
    *) exit 1 ;;
esac
case "$host" in
    *[!a-z0-9.-]*|.*|*..*) exit 1 ;;
esac

# The pinned client emits indented JSON. Omit peers so only Self supplies
# the node name and tags. Any change of layout must be reviewed on upgrade.
node=$(tailscale status --json --peers=false 2>/dev/null) || exit 1
node=$(printf '%s' "$node" | tr -d '[:space:]')
case "$node" in *'"BackendState":"Running"'*) ;; *) exit 1 ;; esac
case "$node" in *'"Online":true'*) ;; *) exit 1 ;; esac
case "$node" in *'"DNSName":"'"$host"'."'*) ;; *) exit 1 ;; esac
case "$node" in *'"Tags":["tag:suixing"]'*) ;; *) exit 1 ;; esac
case "$node" in
    *'"ExitNodeOption":true'*|*'"PrimaryRoutes":["'*|*'"Expired":true'*) exit 1 ;;
esac

# Compare the entire Serve configuration, including the resolved certificate
# name. Reject extra listeners, alternative upstreams and public handlers.
live=$(tailscale serve status --json 2>/dev/null) || exit 1
live=$(printf '%s' "$live" | tr -d '[:space:]')
expected='{"TCP":{"443":{"HTTPS":true}},"Web":{"'"$host"':443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8080"}}}}}'
[ "$live" = "$expected" ]
