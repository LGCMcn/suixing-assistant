#!/bin/sh
# Run from the repository root. Sourcing ready.sh inside a subshell keeps
# tailscale a local fixture function, even when a real CLI is installed.
set -eu
guard=deploy/tunnel/config/ready.sh
[ -r "$guard" ] || exit 2
fixture_host=suixing.example.ts.net
export PUBLIC_ORIGIN="https://$fixture_host"
state=Running
online=true
dns=$fixture_host
tags='"tag:suixing"'
extra=
fail=
serve=$(sed 's/[$]{TS_CERT_DOMAIN}/suixing.example.ts.net/g' deploy/tunnel/config/serve.json)
tailscale() {
    case "$*" in
        'status --json --peers=false')
            printf '{"BackendState":"%s","Self":{"Online":%s,"DNSName":"%s.","Tags":[%s]%s}}\n' "$state" "$online" "$dns" "$tags" "$extra"
            [ "$fail" != node ] ;;
        'serve status --json')
            printf '%s\n' "$serve"
            [ "$fail" != serve ] ;;
        *) return 2 ;;
    esac
}
check() {
    result=deny
    if ( . "$guard" ); then result=pass; fi
    if [ "$result" != "$1" ]; then
        printf 'FAIL %s: expected %s, got %s\n' "$2" "$1" "$result" >&2
        exit 1
    fi
    printf 'PASS %s (%s)\n' "$2" "$result"
}
check pass private-https
PUBLIC_ORIGIN='' check deny missing-origin
PUBLIC_ORIGIN="http://$fixture_host" check deny http-origin
PUBLIC_ORIGIN="https://$fixture_host:443" check deny explicit-port
PUBLIC_ORIGIN="https://$fixture_host/" check deny trailing-slash
PUBLIC_ORIGIN="https://other.example.ts.net" check deny wrong-origin
dns=renamed.example.ts.net check deny node-renamed
state=NeedsLogin check deny signed-out
online=false check deny offline
tags='' check deny untagged
tags='"tag:suixing","tag:other"' check deny extra-tag
extra=',"ExitNodeOption":true' check deny exit-node
extra=',"PrimaryRoutes":["192.0.2.0/24"]' check deny subnet
extra=',"Expired":true' check deny expired
fail=node check deny status-failed
fail=serve check deny serve-failed
serve='{}' check deny missing-serve
serve=$(printf '%s' "$serve" | sed 's/8080/9000/') check deny direct-go
serve=$(printf '%s' "$serve" | sed 's/127\.0\.0\.1/0.0.0.0/') check deny non-loopback
serve=$(printf '%s' "$serve" | sed 's/suixing\.example/other.example/') check deny wrong-certificate
serve=$(printf '%s' "$serve" | sed 's/"TCP": {/"TCP": {"80":{"HTTP":true},/') check deny extra-port
serve=$(printf '%s' "$serve" | sed '1s/{/{"AllowFunnel":{"suixing.example.ts.net:443":true},/') check deny public-access
check pass recovered
