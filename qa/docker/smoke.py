"""Linux-only lifecycle test. Use --mock-nginx explicitly if nginx is unavailable."""
import argparse
from contextlib import contextmanager
import http.client
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time

DEPLOY = Path(__file__).resolve().parents[2] / "deploy"
HOST = "qa.invalid:18443"
ORIGIN = "https://" + HOST
HEADERS = {"Host": HOST, "Origin": ORIGIN, "X-Assistant": "settings-v1",
           "Content-Type": "application/json"}


def request(method, path, headers, port=8080, data=b"{}"):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=13)
    try:
        conn.request(method, path, data if method == "POST" else None, headers)
        res = conn.getresponse()
        return res.status, res.getheader("Cache-Control"), res.read()
    finally:
        conn.close()


class Fixture(BaseHTTPRequestHandler):
    """A loopback relay OR an isolated slow upstream. Neither is a real model."""
    def log_message(self, *args):
        pass

    def do_GET(self):
        length = int(self.headers.get("Content-Length", "0"))
        if not 0 <= length <= 32768:
            self.send_error(413)
            return
        data = self.rfile.read(length)
        if self.server.server_port == 8080:
            try:
                code, cache, body = request(self.command, self.path, dict(self.headers), 9000, data)
            except OSError:
                code, cache, body = 502, None, b""
        elif self.path == "/api/chat/watch":
            time.sleep(8)
            code, cache, body = 200, "no-store", b'{"Turn":{"Version":1}}'
        else:
            code, cache, body = 302, None, b""
        self.send_response(code)
        if cache:
            self.send_header("Cache-Control", cache)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    do_POST = do_GET


def wait_until(proc, check):
    deadline = time.monotonic() + 20
    while proc.poll() is None and time.monotonic() < deadline:
        try:
            if check():
                return
        except OSError:
            pass
        time.sleep(0.15)
    raise RuntimeError(f"service did not reach expected state (exit={proc.poll()})")


def probe(env, origin=ORIGIN):
    result = subprocess.run(["sh", DEPLOY / "healthcheck.sh"],
                            env=dict(env, PUBLIC_ORIGIN=origin), capture_output=True, timeout=9)
    assert not result.stdout and not result.stderr
    return result.returncode


@contextmanager
def service(root, env, slow=False, startup_failure=False):
    for port in (8080, 9000):
        with socket.socket() as sock:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            sock.bind(("127.0.0.1", port))
            sock.listen()
    pid_files = [root / "go.pid", root / "proxy.pid"]
    for path in pid_files:
        path.unlink(missing_ok=True)
    proc = subprocess.Popen(["bash", "entrypoint.sh"], cwd=root, start_new_session=True,
                            env=dict(env, SLOW=str(int(slow))), stdout=subprocess.DEVNULL)
    try:
        if startup_failure:
            yield (proc, None, None)
        else:
            wait_until(proc, lambda: all(p.is_file() and p.stat().st_size for p in pid_files))
            if slow:
                wait_until(proc, lambda: request("GET", "/", HEADERS)[0] == 302)
            else:
                wait_until(proc, lambda: probe(env) == 0)
            yield (proc, *(int(p.read_text()) for p in pid_files))
        proc.wait(timeout=10)
    finally:
        try:
            os.killpg(proc.pid, 0)
        except ProcessLookupError:
            pass
        else:
            os.killpg(proc.pid, signal.SIGKILL)
            proc.wait()
            raise RuntimeError("test process group did not exit cleanly")


def exercise(root, args):
    for name in ("data", "private", "bin"):
        (root / name).mkdir(mode=0o700)
    # Relocate only container paths for an unprivileged host test.
    entry = (DEPLOY / "entrypoint.sh").read_text().replace("/var/lib/suixing/", "./")
    entry = entry.replace("-c /etc/nginx/nginx.conf", '-p "$PWD/" -c nginx.conf')
    (root / "entrypoint.sh").write_text(entry)
    (root / "nginx.conf").write_text((DEPLOY / "nginx.conf").read_text().replace("/tmp/", "./"))
    wrappers = {
        "assistant": """echo $$ >go.pid
if [ "$SLOW" = 1 ]; then exec python3 -B "$DRIVER" --serve 9000; fi
exec "$ASSISTANT"
""",
        "nginx": """case " $* " in
    *" -t "*) if [ -z "$PROXY_BIN" ]; then exit 0; fi ;;
    *) echo $$ >proxy.pid ;;
esac
if [ -n "$PROXY_BIN" ]; then exec "$PROXY_BIN" "$@"; fi
exec python3 -B "$DRIVER" --serve 8080
""",
    }
    for name, script in wrappers.items():
        exe = root / "bin" / name
        exe.write_text("#!/bin/sh\nset -eu\n" + script)
        exe.chmod(0o700)
    env = dict(PATH=str(root / "bin") + ":/usr/local/bin:/usr/sbin:/usr/bin:/bin",
               ASSISTANT=str(args.assistant.resolve(strict=True)), DRIVER=str(Path(__file__).resolve()),
               PROXY_BIN="" if args.mock_nginx else shutil.which("nginx"),
               DATA_DIR="./data", KEY_DIR="./private", PORT="9000", PUBLIC_ORIGIN=ORIGIN,
               TMPDIR=str(root), HOME=str(root))
    if env["PROXY_BIN"] is None:
        raise RuntimeError("nginx missing. Select --mock-nginx for relay-only tests.")
    print("Proxy:", env["PROXY_BIN"] or "TEST RELAY (no Nginx validation)", flush=True)
    with service(root, dict(env, PUBLIC_ORIGIN="http://" + HOST), startup_failure=True) as (proc, _, _):
        assert proc.wait(timeout=10) != 0
        assert (root / "go.pid").is_file()
        assert not (root / "private/master.key").exists()
    print("PASS early Go configuration failure stopped the service")
    with service(root, env) as (proc, _, _):
        assert probe(env, "https://qa.invalid") == 0  # Saved Web settings may override the environment.
        assert probe(env, "http://" + HOST) == 0
        assert request("GET", "/healthz", {"Host": "127.0.0.1:8080"}) == (200, "no-store", b"ok\n")
        code, cache, body = request("POST", "/api/state", HEADERS)
        assert (code, cache) == (200, "no-store") and json.loads(body)["Setup"] is True
        if env["PROXY_BIN"]:
            limit = b"{}".ljust(32768)
            assert request("POST", "/api/state", HEADERS, data=limit)[0] == 200
            code, cache, body = request("POST", "/api/state", HEADERS, data=limit + b" ")
            assert (code, cache) == (413, "no-store") and "error" in json.loads(body)
            print("PASS native Nginx 32768/32769-byte boundary")
        for change in ({"Host": "qa.invalid"}, {"Origin": "https://qa.invalid"}, {"X-Assistant": ""}):
            assert request("POST", "/api/state", {**HEADERS, **change})[0] == 403
        assert (root / "data/assistant.sqlite").stat().st_size > 0
        key = root / "private/master.key"
        assert key.stat().st_size == 32 and (root / "private/initialize.txt").is_file()
        inode = key.stat().st_ino
        proc.terminate()
        assert proc.wait(timeout=10) == 0
    print("PASS real Go, loopback /healthz + POST state, port, Origin, request header, no-store, split files, TERM")
    with service(root, env) as (proc, go, _):
        assert key.stat().st_ino == inode
        os.kill(go, signal.SIGTERM)
        assert proc.wait(timeout=10) != 0
    print("PASS reopened existing database and key, supervisor failed on Go exit")
    with service(root, env) as (proc, _, proxy):
        os.kill(proxy, signal.SIGQUIT)
        assert proc.wait(timeout=10) != 0
    print("PASS supervisor failed on proxy exit")
    with service(root, env, slow=True) as (proc, _, _):
        assert probe(env) != 0, "redirect counted as healthy"
        start = time.monotonic()
        code, _, body = request("POST", "/api/chat/watch", HEADERS)
        assert code == 200 and json.loads(body)["Turn"]["Version"] == 1
        assert time.monotonic() - start >= 8
        proc.terminate()
        assert proc.wait(timeout=10) == 0
    print("PASS rejected 302, completed 8s simulated watch")


if __name__ == "__main__":
    if sys.argv[1:2] == ["--serve"]:
        signal.signal(signal.SIGQUIT, lambda *_: sys.exit(0))
        with HTTPServer(("127.0.0.1", int(sys.argv[2])), Fixture) as server:
            server.serve_forever()
    else:
        parser = argparse.ArgumentParser()
        parser.add_argument("--assistant", type=Path, required=True)
        parser.add_argument("--temp", type=Path, required=True)
        parser.add_argument("--mock-nginx", action="store_true")
        options = parser.parse_args()
        with tempfile.TemporaryDirectory(dir=options.temp.resolve(), prefix="smoke-") as tmp:
            exercise(Path(tmp), options)
