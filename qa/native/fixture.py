#!/usr/bin/env python3
"""Offline substitutes for the binaries. Never connect to an upstream."""
import http.server
import json
import os
from pathlib import Path
import ssl
import sys
import time

env = os.environ
exe = Path(__file__)
name = exe.name
root = exe.parent.parent
cwd = Path.cwd()
admin = ("SUI_ADMIN_USER", "SUI_ADMIN_PASSWORD")
panel = ("SUI_FRP_WEBUI_PASSWORD", "SUI_FRP_TOKEN")


def record(path, allowed, *keys):
    assert not {"UNRELATED_SECRET", "NATFRP_TOKEN", "NATFRP_TARGET", "HTTPS_PROXY"} & env.keys()
    seen = {}
    for key in admin + panel:
        for item in (key, key + "_FILE"):
            if item in env:
                assert key in allowed
                seen[item] = True
    seen.update({key: env[key] for key in keys})
    path.write_text(json.dumps(seen))
    print("fixture-hidden-stdout", flush=True)
    print("fixture-hidden-stderr", file=sys.stderr, flush=True)


class Health(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        # A fixed public Host, redirect, or ordinary homepage is not readiness.
        valid = self.path == "/healthz" and self.headers["Host"] == "127.0.0.1:" + env["PORT"]
        self.send_response(200 if valid and not (data / "unhealthy").exists() else 503)
        self.end_headers()
        self.wfile.write(b"fixture-hidden-health-body")


class WebUI(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"<title>SakuraFrp Launcher WebUI</title>")


if name == "assistant":
    data = Path(env["DATA_DIR"])
    private = Path(env["KEY_DIR"])
    assert Path(env["SUI_APK_PATH"]) == root / "suixing.apk"
    assert len({data, private, Path(env["SUI_FRP_HOME"])}) == 3
    record(data / "app.json", admin, "PORT", "PUBLIC_ORIGIN", "SUI_FRP_HOME", "SUI_FRP_ENABLED",
           "SUI_CVM_ENABLED", "SUI_CVM_TRANSPORT", "SUI_CONSOLE_ADDR")
    if not any(key.startswith("SUI_ADMIN_") for key in env):
        (private / "initialize.txt").write_text("fixture-hidden-code")
    (private / "console.sha256").write_text("AB" * 32 + "\n")
    http.server.HTTPServer(("127.0.0.1", int(env["PORT"])), Health).serve_forever()
elif name == "sakura-panel":
    assert env["SUI_FRP_ENABLED"] == "panel" and cwd == Path(env["SUI_FRP_HOME"])
    if sys.argv[1:] == ["init"]:
        record(cwd / "init.json", panel)
        (cwd / "config.json").touch(exist_ok=True)
    elif sys.argv[1:] == ["check"]:
        record(cwd / "check.json", ())
        sys.exit(0 if (cwd / "launcher.json").is_file() else 1)
    else:
        print("fixture-hidden-panel")
elif name == "natfrp-service":
    assert sys.argv[1:] == ["--daemon"]
    assert Path(env["NATFRP_SERVICE_WD"]) == cwd == Path(env["HOME"])
    assert Path(env["NATFRP_FRPC_PATH"]) == exe.with_name("frpc")
    assert (cwd / "config.json").is_file()
    record(cwd / "launcher.json", ())
    for suffix in ("crt", "key"):
        src = cwd / ("fixture." + suffix)
        if src.exists():
            src.rename(cwd / ("webui." + suffix))
    if (cwd / "webui.crt").is_file():
        # Real sakura-panel check verifies the private fixture certificate.
        server = http.server.HTTPServer(("127.0.0.1", 7102), WebUI)
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain("webui.crt", "webui.key")
        server.socket = ctx.wrap_socket(server.socket, server_side=True)
        server.serve_forever()
    while not (cwd / "exit").exists():
        time.sleep(0.1)
    (cwd / "exit").unlink()
else:
    raise SystemExit("unexpected binary")
