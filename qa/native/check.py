#!/usr/bin/env python3
"""Exercise a scratch portable tree. No NAS, account, real FRP or systemd access."""
from contextlib import closing
import hashlib
import http.client
import json
import os
from pathlib import Path
import pty
import shlex
import shutil
import socket
import ssl
import subprocess
import tempfile
import time
import unittest
import urllib.request

HERE = Path(__file__).resolve().parent
NATIVE = HERE.parents[1] / "deploy/native"
APP = os.getenv("SUI_NATIVE_TEST_ASSISTANT")
PANEL = os.getenv("SUI_NATIVE_TEST_PANEL")
ADMIN = ("SUI_ADMIN_USER", "SUI_ADMIN_PASSWORD")
FRP = ("SUI_FRP_WEBUI_PASSWORD", "SUI_FRP_TOKEN")
VALUES = ("native_qa", "fixture-hidden-admin-42!", "fixture-hidden-web-42!", "fixture-hidden-token")


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return str(sock.getsockname()[1])


def write(path, text, mode=0o600):
    path.write_text(text)
    path.chmod(mode)


class Native(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(dir=os.environ["TMPDIR"])
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name).resolve()
        self.home = self.base / "home"
        self.state = self.home / ".local/share/suixing"
        self.run_dir = self.state / "run"
        self.keys = self.state / "private"
        self.data = self.state / "data"
        self.sakura = self.state / "sakura"
        self.config = self.state / "config.env"
        self.state.mkdir(mode=0o700, parents=True)
        self.pkg = self.base / "版本 one $test 15%"
        self.bin = self.pkg / "bin"
        self.bin.mkdir(parents=True)
        self.env = dict(HOME=str(self.home), PATH="/usr/bin:/bin", TMPDIR=str(self.base),
                        UNRELATED_SECRET="fixture-hidden-ambient", NATFRP_TOKEN="fixture-hidden-old",
                        NATFRP_TARGET="old", HTTPS_PROXY="http://127.0.0.1:1")
        for file in NATIVE.glob("*.sh"):
            shutil.copyfile(file, self.pkg / file.name)
            (self.pkg / file.name).chmod(0o755)
            subprocess.run(["/bin/bash", "-n", file], check=True, env=self.env)
        for program in ("assistant", "natfrp-service", "frpc", "sakura-panel"):
            shutil.copyfile(HERE / "fixture.py", self.bin / program)
            (self.bin / program).chmod(0o755)
        self.apk = self.pkg / "suixing.apk"
        self.apk.write_bytes(b"PK\x03\x04offline-fixture")
        write(self.pkg / "suixing.apk.sha256", hashlib.sha256(self.apk.read_bytes()).hexdigest() + "\n")
        self.addCleanup(self.call, "stop")

    def call(self, action, *args, rc=0, **values):
        result = subprocess.run([self.pkg / (action + ".sh"), *args], stdin=subprocess.DEVNULL,
                                env={**self.env, **values}, cwd=self.base, text=True,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=50)
        self.assertNotIn("fixture-hidden", result.stdout)
        self.assertEqual(result.returncode, rc, result.stdout)
        return result.stdout

    def files(self):
        env = {}
        for key, value in zip(ADMIN + FRP, VALUES):
            path = self.state / (key + ".test")
            write(path, value + "\n", 0o400)
            env[key + "_FILE"] = str(path)
        return env

    def test_defaults_status_health_and_upgrade(self):
        self.call("status", rc=3)
        out = self.call("start")
        self.assertIn(str(self.keys / "initialize.txt"), out)
        self.assertIn("suixing.sh", out)
        self.assertIn(" panel", out)
        self.assertIn("AB" * 32, out)
        self.assertEqual(json.loads((self.data / "app.json").read_text()), {
            "PORT": "8080", "PUBLIC_ORIGIN": "http://127.0.0.1:8080", "SUI_FRP_ENABLED": "panel",
            "SUI_FRP_HOME": str(self.sakura), "SUI_CVM_ENABLED": "web", "SUI_CVM_TRANSPORT": "ssh",
            "SUI_CONSOLE_ADDR": "0.0.0.0:7101"})
        for path in (self.state, self.keys, self.data, self.sakura, self.run_dir):
            self.assertEqual(path.stat().st_mode & 0o777, 0o700)
        self.call("suixing", "panel", rc=1)  # non-TTY
        # The printed command must survive spaces, Unicode and shell characters.
        args = shlex.split(out.splitlines()[-1])
        tty_env = dict(self.env)
        while args[0].startswith("SUI_"):
            key, value = args.pop(0).split("=", 1)
            tty_env[key] = value
        master, slave = pty.openpty()
        try:
            with subprocess.Popen(args, stdin=slave, stdout=slave, stderr=slave, env=tty_env) as proc:
                self.assertEqual(proc.wait(timeout=5), 0)
            self.assertIn(b"fixture-hidden-panel", os.read(master, 1024))
        finally:
            os.close(master)
            os.close(slave)
        self.call("start", rc=1)
        self.call("start", SUI_HOME=str(self.base / "other"), DATA_DIR=str(self.data), rc=1)
        (self.data / "unhealthy").touch()
        self.call("status", rc=1)
        (self.data / "unhealthy").unlink()
        self.assertIn("AB" * 32, self.call("status"))
        write(self.keys / "console.sha256", "fixture-hidden-invalid")
        self.assertIn("console.sha256", self.call("status"))
        for path in (self.keys, self.data, self.sakura):
            write(path / "persist", "kept")
        self.call("stop")
        self.pkg = self.pkg.rename(self.base / "upgrade")
        self.call("start", PUBLIC_ORIGIN="https://changed.example", PORT=free_port())
        for path in (self.keys, self.data, self.sakura):
            self.assertEqual((path / "persist").read_text(), "kept")
        self.call("status")
        self.call("stop")

    def test_config_and_environment_isolation(self):
        sentinel = self.base / "should-not-exist"
        values = dict(zip(ADMIN + FRP, VALUES))
        values["SUI_ADMIN_PASSWORD"] += "=$(touch " + str(sentinel) + ") #literal"
        write(self.config, "PORT=1\n" + "\n".join(k + "=" + v for k, v in values.items()))
        port = free_port()
        self.assertNotIn("initialize.txt", self.call("start", PORT=port))
        self.assertFalse(sentinel.exists())
        app = json.loads((self.data / "app.json").read_text())
        self.assertEqual(app["PORT"], port)
        self.assertTrue(all(app.get(k) for k in ADMIN))
        self.assertEqual(set(json.loads((self.sakura / "init.json").read_text())), set(FRP))
        self.assertEqual((self.sakura / "check.json").read_text(), "{}")
        self.assertEqual((self.sakura / "launcher.json").read_text(), "{}")
        write(self.config, "bad configuration")
        self.call("status")
        self.call("stop")
        self.config.unlink()
        self.call("start", **self.files())
        app = json.loads((self.data / "app.json").read_text())
        self.assertTrue(all(app.get(k + "_FILE") for k in ADMIN))
        self.assertEqual(set(json.loads((self.sakura / "init.json").read_text())),
                         {k + "_FILE" for k in FRP})

    def test_refusals_and_panel_off(self):
        write(self.config, "SUI_ADMIN_PASSWORD=fixture-hidden-value\n", 0o644)
        self.call("start", rc=1)
        write(self.config, "UNKNOWN=fixture-hidden-value\n")
        self.call("start", rc=1)
        self.config.unlink()
        self.call("start", **self.files(), SUI_ADMIN_USER="duplicate", rc=1)
        self.call("start", SUI_FRP_ENABLED="1", rc=1)
        self.call("start", KEY_DIR=str(self.data / "private"), rc=1)
        self.call("start", DATA_DIR=str(self.pkg / "data"), rc=1)
        self.assertFalse((self.pkg / "data").exists())
        self.call("start", SUI_ADMIN_USER="incomplete", rc=1)
        self.call("start", SUI_FRP_TOKEN_FILE="relative", rc=1)
        for program in ("natfrp-service", "frpc", "sakura-panel"):
            (self.bin / program).unlink()
        self.assertNotIn(" panel", self.call("start", SUI_FRP_ENABLED="0"))
        self.assertFalse(self.sakura.exists())
        self.call("stop")
        self.apk.write_bytes(b"broken")
        self.call("start", rc=1, SUI_FRP_ENABLED="0")

    def test_stale_state_and_child_failure(self):
        self.call("status", rc=3)
        with subprocess.Popen(["/bin/sleep", "15"], env=self.env) as other:
            try:
                for file in ("active", "assistant.pid", "launcher.pid"):
                    write(self.run_dir / file, str(other.pid) + "\n")
                self.call("stop")
                self.assertIsNone(other.poll())
                self.call("start")
                (self.sakura / "exit").touch()
                for _ in range(60):
                    if not (self.run_dir / "active").exists():
                        break
                    time.sleep(0.1)
                self.call("status", rc=3)
                self.assertIsNone(other.poll())
                self.call("start")  # paired cleanup must also release 8080
            finally:
                other.terminate()

    def test_busy_business_port_does_not_start_tunnel(self):
        with socket.socket() as occupied:
            occupied.bind(("127.0.0.1", 0))
            occupied.listen()
            self.call("start", PORT=str(occupied.getsockname()[1]), rc=1)
            self.call("status", rc=3)
            self.assertFalse((self.sakura / "launcher.json").exists())
            self.assertTrue(occupied.getsockopt(socket.SOL_SOCKET, socket.SO_ACCEPTCONN))

    def test_foreground_and_systemd_user_unit(self):
        # Installer only talks to this fake systemctl, never the real user bus.
        write(self.base / "systemctl", '#!/bin/bash\necho "$*" >> "$HOME/calls"\n'
              'if [[ $3 == --property=FragmentPath ]]; then echo "$HOME/.config/systemd/user/$5"; fi\n'
              '[[ $1 == --user && $2 != is-active ]]\n', 0o755)
        path = str(self.base) + ":" + self.env["PATH"]
        out = self.call("install-systemd", "--print", **dict(zip(ADMIN + FRP, VALUES)))
        self.assertIn('$$test 15%%/suixing.sh" run', out)
        self.assertIn("KillMode=mixed", out)
        self.call("install-systemd", PATH=path)
        unit = self.home / ".config/systemd/user/suixing-native.service"
        self.assertEqual(unit.read_text(), out)
        self.call("install-systemd", "--uninstall", PATH=path)
        self.assertFalse(unit.exists())
        self.assertIn("--user disable --now", (self.home / "calls").read_text())
        write(unit, "foreign unit")
        self.call("install-systemd", PATH=path, rc=1)
        self.assertEqual(unit.read_text(), "foreign unit")
        with subprocess.Popen([self.pkg / "suixing.sh", "run"], env=self.env, stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, text=True) as proc:
            try:
                for _ in range(80):
                    if list(self.run_dir.glob("ready.*")) or proc.poll() is not None:
                        break
                    time.sleep(0.1)
                self.call("status")
            finally:
                proc.terminate()
                log, _ = proc.communicate(timeout=15)
            self.assertEqual(proc.returncode, 0, log)
            self.assertIn("AB" * 32, log)
        self.call("status", rc=3)

    @unittest.skipUnless(APP and PANEL, "optional Go binaries not supplied")
    def test_go_bootstrap_apk_and_official_panel_check(self):
        for program, binary in (("assistant", APP), ("sakura-panel", PANEL)):
            shutil.copyfile(binary, self.bin / program)
        self.sakura.mkdir(mode=0o700)
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                        "-subj", "/CN=localhost", "-keyout", "fixture.key", "-out", "fixture.crt"],
                       cwd=self.sakura, env=self.env, check=True, stderr=subprocess.DEVNULL)
        port = free_port()
        console = free_port()
        while console == port:
            console = free_port()
        cfg = dict(PORT=port, SUI_CONSOLE_ADDR="127.0.0.1:" + console)
        log = self.call("start", **cfg, **self.files())
        fp = (self.keys / "console.sha256").read_text().strip()
        self.assertTrue(fp and fp in log and fp in self.call("status"))
        # Compare the actual loopback TLS peer with both printed fingerprints.
        cert = ssl.get_server_certificate(("127.0.0.1", int(console)), timeout=4)
        self.assertEqual(hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert)).hexdigest().upper(), fp)
        self.assertFalse((self.keys / "initialize.txt").exists())
        config = self.sakura / "config.json"
        seeded = json.loads(config.read_text())
        self.assertTrue(seeded["webui_pass"] == VALUES[2] and seeded["token"] == VALUES[3])
        conn = http.client.HTTPConnection("127.0.0.1", int(port), timeout=4)
        try:
            conn.request("GET", "/download/suixing.apk")
            response = conn.getresponse()
            self.assertEqual(response.status, 200)
            self.assertEqual(response.read(), self.apk.read_bytes())
        finally:
            conn.close()
        # Save an origin through the real local HTTPS API. Only the synthetic
        # fixture admin is used. The example domain is never contacted.
        origin = "https://" + cfg["SUI_CONSOLE_ADDR"]
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        ctx.load_verify_locations(cadata=cert)
        client = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                                             urllib.request.HTTPSHandler(context=ctx),
                                             urllib.request.HTTPCookieProcessor())

        def post(route, payload):
            req = urllib.request.Request(origin + "/api/" + route, data=json.dumps(payload).encode(),
                                         headers={"Origin": origin, "Content-Type": "application/json",
                                                  "X-Assistant": "settings-v1"})
            with client.open(req, timeout=5) as response:
                return json.load(response)

        post("login", dict(Name=VALUES[0], Password=VALUES[1]))
        settings = post("deployment/get", {})
        self.assertEqual(settings["Mode"], "panel")
        self.assertTrue(settings["Local"] and settings["Fingerprint"])
        post("deployment/save", dict(Origin="https://changed.example", Password=VALUES[1],
                                     Revision=settings["Revision"], Allowlist=[]))
        self.call("status")
        self.call("stop")
        self.call("start", **cfg)
        self.call("status")
        with closing(http.client.HTTPConnection("127.0.0.1", int(port), timeout=4)) as probe:
            probe.request("GET", "/")
            self.assertEqual(probe.getresponse().status, 403)
        self.assertEqual(json.loads(config.read_text()), seeded)
        self.assertEqual((self.keys / "console.sha256").read_text().strip(), fp)
        self.assertFalse((self.keys / "initialize.txt").exists())

    @unittest.skipUnless(APP, "optional Go assistant not supplied")
    def test_first_run_without_credentials(self):
        shutil.copyfile(APP, self.bin / "assistant")
        log = self.call("start", SUI_FRP_ENABLED="0", SUI_CONSOLE_ADDR="127.0.0.1:7101")
        code = self.keys / "initialize.txt"
        self.assertIn(str(code), log)
        self.assertTrue(code.read_text().strip() not in log)
        self.assertIn((self.keys / "console.sha256").read_text().strip(), log)


if __name__ == "__main__":
    unittest.main(verbosity=2)
