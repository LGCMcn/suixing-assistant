"""Exercise the real supervisor as an ordinary Linux user, without a network."""
import os
from pathlib import Path
import secrets
import signal
import subprocess
import tempfile
import time
import unittest

ENTRY = Path(__file__).resolve().parents[2] / "deploy/entrypoint.sh"


class Sakura(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = self.root = Path(temp.name)
        for name in ("data", "private", "bin", "sakura"):
            (root / name).mkdir(mode=0o700)
        self.secret = secrets.token_hex(24)
        self.token = root / "sakura_token"
        self.token.write_text(self.secret + "\r\n")
        self.token.chmod(0o400)
        self.env = dict(PATH=f"{root}/bin:/usr/bin:/bin", PUBLIC_ORIGIN="https://test.invalid:8443",
                        SUI_FRP_TUNNEL_ID="123", SUI_FRP_ENABLED="1", SUI_CVM_ENABLED="0",
                        DATA_DIR=str(root/"data"), KEY_DIR=str(root/"private"), PORT="9000")
        for name in ("assistant", "nginx", "frpc", "sakura-panel", "natfrp-service"):
            fake = root / "bin" / name
            fake.write_text("""#!/bin/bash
set -eu
name=${0##*/}
if [[ $name != assistant ]]; then
    [[ -z ${SUI_ADMIN_USER+x} && -z ${SUI_ADMIN_PASSWORD+x} && -z ${SUI_ADMIN_PASSWORD_FILE+x} ]]
fi
if [[ $name != sakura-panel ]]; then
    [[ -z ${SUI_FRP_TOKEN+x} && -z ${SUI_FRP_WEBUI_PASSWORD+x} && -z ${SUI_FRP_TOKEN_FILE+x} ]]
fi
if [[ $name == frpc ]]; then
    [[ $PWD == /tmp && $* == --no_check_update && $NATFRP_TARGET == 123 ]]
    [[ $NATFRP_TOKEN == "$(tr -d '\\r\\n' < "$KEY_DIR/../sakura_token")" ]]
    echo "$NATFRP_TOKEN" >&2
else
    [[ -z ${NATFRP_TOKEN+x} && -z ${NATFRP_TARGET+x} ]]
    [[ -z ${NATFRP_REMOTE+x} && -z ${NATFRP_SERVICE_SOCK+x} && -z ${NATFRP_SERVICE_LOCK+x} ]]
    if [[ $name == sakura-panel ]]; then
        [[ $* == init ]]
        touch "$KEY_DIR/../sakura/initialized"
        exit 0
    elif [[ $name == natfrp-service ]]; then
        [[ $* == --daemon && $PWD == "$NATFRP_SERVICE_WD" && $HOME == "$PWD" ]]
        [[ $NATFRP_FRPC_PATH == /usr/local/bin/frpc && -f initialized ]]
        echo 'launcher-private-output' >&2
    else
        [[ -z ${NATFRP_SERVICE_WD+x} && -z ${NATFRP_FRPC_PATH+x} ]]
    fi
    if [[ $* == *' -t '* ]]; then exit 0; fi
fi
exec python3 -c '
import os, sys, signal
from pathlib import Path
for s in (signal.SIGQUIT, signal.SIGTERM):
    signal.signal(s, lambda *_: sys.exit(0))
(Path(os.environ["DATA_DIR"])/sys.argv[1]).write_text(str(os.getpid()))
signal.pause()' "$name"
""")
            fake.chmod(0o700)
        self.entry = root/"entrypoint.sh"
        self.entry.write_text(ENTRY.read_text().replace("/var/lib/suixing", str(root))
                              .replace("/run/secrets/sakura_token", str(self.token)))

    def start(self, **extra):
        proc = subprocess.Popen(["bash", str(self.entry)], env={**self.env, **extra},
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                start_new_session=True)
        def cleanup():
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            proc.wait()
            proc.stdout.close()
        self.addCleanup(cleanup)
        return proc

    def expect(self, proc, ok):
        log, _ = proc.communicate(timeout=5)
        self.assertEqual(proc.returncode == 0, ok)
        self.assertFalse(self.secret.encode() in log)
        self.assertNotIn(b"launcher-private-output", log)

    def ready(self, proc, *names):
        for _ in range(150):
            if all((self.root/"data"/n).is_file() for n in names):
                return
            if proc.poll() is not None:
                break
            time.sleep(.02)
        self.fail("supervisor failed to start expected children")

    def test_default_off(self):
        self.token.unlink()
        self.env.pop("SUI_FRP_ENABLED")
        proc = self.start(NATFRP_TOKEN=self.secret, NATFRP_TARGET="456")
        self.ready(proc, "nginx", "assistant")
        self.assertFalse((self.root/"data/frpc").exists())
        proc.terminate()
        self.expect(proc, True)

    def test_reject_invalid_config(self):
        for origin in ("http://127.0.0.1:8080", "https://test.invalid/", "https://test.invalid:443",
                       "https://test.invalid:70000", "https://user@test.invalid"):
            self.expect(self.start(PUBLIC_ORIGIN=origin), False)
        for target in ("", "0", "123,456", "all"):
            self.expect(self.start(SUI_FRP_TUNNEL_ID=target), False)
        self.expect(self.start(SUI_FRP_ENABLED="yes"), False)
        self.token.chmod(0o644)
        self.expect(self.start(), False)
        self.token.unlink()
        self.expect(self.start(), False)
        self.assertFalse(any((self.root/"data").iterdir()))

    def test_multiline_token(self):
        self.token.chmod(0o600)
        self.token.write_text(self.secret+"\nsecond\n")
        self.token.chmod(0o400)
        self.expect(self.start(), False)
        self.assertFalse((self.root/"data/frpc").exists())

    def test_signal_drains_all(self):
        proc = self.start(PUBLIC_ORIGIN="https://test.invalid")
        self.ready(proc, "nginx", "assistant", "frpc")
        proc.terminate()
        self.expect(proc, True)

    def test_frpc_exit_stops_service(self):
        proc = self.start()
        self.ready(proc, "nginx", "assistant", "frpc")
        os.kill(int((self.root/"data/frpc").read_text()), signal.SIGTERM)
        self.expect(proc, False)

    def test_panel_needs_no_token_or_tunnel(self):
        self.token.unlink()
        self.env.pop("SUI_FRP_TUNNEL_ID")
        proc = self.start(SUI_FRP_ENABLED="panel", PUBLIC_ORIGIN="http://127.0.0.1:8080",
                          NATFRP_TOKEN=self.secret, NATFRP_REMOTE=self.secret, NATFRP_TARGET="all",
                          NATFRP_SERVICE_WD="/tmp", NATFRP_SERVICE_LOCK="/tmp/lock",
                          NATFRP_SERVICE_SOCK="/tmp/sock", NATFRP_FRPC_PATH="/tmp/frpc")
        self.ready(proc, "nginx", "assistant", "natfrp-service")
        self.assertFalse((self.root/"data/frpc").exists())
        proc.terminate()
        self.expect(proc, True)

    def test_preseed_only_reaches_intended_process(self):
        proc = self.start(SUI_FRP_ENABLED="panel", SUI_ADMIN_USER="operator",
                          SUI_ADMIN_PASSWORD=self.secret, SUI_FRP_WEBUI_PASSWORD=self.secret,
                          SUI_FRP_TOKEN_FILE=str(self.token))
        self.ready(proc, "nginx", "assistant", "natfrp-service")
        proc.terminate()
        self.expect(proc, True)

    def test_panel_requires_own_directory(self):
        (self.root/"sakura").rmdir()
        self.expect(self.start(SUI_FRP_ENABLED="panel"), False)
        (self.root/"sakura").symlink_to(self.root/"private")
        self.expect(self.start(SUI_FRP_ENABLED="panel"), False)
        self.assertFalse(any((self.root/"data").iterdir()))

    def test_panel_exit_stops_service(self):
        proc = self.start(SUI_FRP_ENABLED="panel")
        self.ready(proc, "nginx", "assistant", "natfrp-service")
        os.kill(int((self.root/"data/natfrp-service").read_text()), signal.SIGTERM)
        self.expect(proc, False)


if __name__ == "__main__":
    unittest.main(verbosity=2)
