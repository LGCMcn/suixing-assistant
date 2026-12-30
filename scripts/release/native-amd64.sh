#!/bin/bash
# Assemble a portable Linux bundle from prebuilt, pinned runtime assets.
set -euo pipefail
umask 022
if [[ $# != 3 ]]; then
    echo 'Usage: native-amd64.sh DIR_WITH_FOUR_BINARIES SIGNED_APK NEW_OUTPUT_TAR_GZ' >&2
    exit 2
fi
repo=$(cd -- "$(dirname -- "$0")/../.." && pwd -P)
bin=$(realpath -- "$1")
apk=$(realpath -- "$2")
out=$(realpath -m -- "$3")
[[ ! -e "$out" && ! -L "$out" && -s "$apk" ]] || { echo 'Missing APK or output already exists.' >&2; exit 1; }
(
    cd "$bin"
    sha256sum -c <<'EOF'
f4d07fca61c9a048e17cb171597f49171ce55b1a8bc2e0ab4e2b4d86c444f402  frpc
d01e03796159a10b4187452da9e54b6f57952a22089dba747b4628ebfbd23e8a  natfrp-service
EOF
)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
name=suixing-0.4.0-linux-amd64
dst=$tmp/$name
install -d -m755 "$dst/bin"
for program in assistant sakura-panel natfrp-service frpc; do
    LC_ALL=C readelf -h "$bin/$program" | grep -E 'Machine:.*X86-64' >/dev/null
    install -m755 "$bin/$program" "$dst/bin/$program"
done
install -m755 "$repo/deploy/native/"{start,stop,status,suixing,install-systemd}.sh "$dst/"
install -m644 "$repo/deploy/native/README.md" "$repo/LICENSE" "$repo/docs/"{cvm-config,cvm-ssh}.md "$dst/"
install -m644 "$apk" "$dst/suixing.apk"
sha256sum <"$dst/suixing.apk" | cut -d ' ' -f1 >"$dst/suixing.apk.sha256"
tar --sort=name --numeric-owner --owner=0 --group=0 -C "$tmp" -czf "$tmp/result.tar.gz" "$name"
install -m644 "$tmp/result.tar.gz" "$out"
sha256sum -- "$out"
