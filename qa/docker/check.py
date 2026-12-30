"""Offline R01 deployment contract checks. Requires Python 3 and PyYAML."""
from pathlib import Path
import re
import shlex
import subprocess
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[2]
DEPLOY = ROOT / "deploy"


def directives(path):
    # Check the structure used here, including quoted JSON, without executing nginx.
    lexer = shlex.shlex(path.read_text(encoding="utf-8"), posix=True, punctuation_chars="{};")
    lexer.whitespace_split = True
    stack, args, result = [], [], []
    for word in lexer:
        if word == "{":
            assert args, "unnamed block"
            stack.append(" ".join(args))
            args = []
        elif word == "}":
            assert not args and stack, "missing semicolon or unmatched brace"
            stack.pop()
        elif word == ";":
            assert args, "empty directive"
            result.append(("/".join(stack), *args))
            args = []
        else:
            args.append(word)
    assert not stack and not args, "unclosed block or directive"
    return result


class Contract(unittest.TestCase):
    def test_image(self):
        image = (ROOT / "Dockerfile").read_text()
        version = re.search(r"^go (\S+)$", (ROOT / "go.mod").read_text(), re.M)[1]
        self.assertIn(f"golang:{version}-alpine AS build", image)
        for rule in ("CGO_ENABLED=0", "GOTOOLCHAIN=local", "go build -p 2",
                     "COPY --from=build", "USER 10001:10001", "nginx -e stderr -t",
                     "HEALTHCHECK ", '"/sbin/tini"', "STOPSIGNAL SIGTERM"):
            self.assertIn(rule, image)
        self.assertNotRegex(image, r"(?im)^COPY\s+\.\s")
        self.assertEqual(re.findall(r"(?im)^EXPOSE (.+)$", image), ["7101/tcp 7102/tcp"])
        rules = (ROOT / ".dockerignore").read_text().splitlines()
        self.assertEqual(next(r for r in rules if r and not r.startswith("#")), "**")
        self.assertIn("!internal/**/*.go", rules)
        self.assertIn("!deploy/bundle/suixing.apk", rules)
        self.assertIn("!cmd/sakura-panel/*.go", rules)
        for rule in ("natfrp-service_linux_amd64.tar.zst", "sha256sum -c -", "suixing.apk.sha256",
                     "natfrp-service frpc", "SUI_FRP_ENABLED=panel", "COPY --from=sakura",
                     "SUI_CVM_TRANSPORT=ssh", "SUI_FRP_ENABLED=0", "SUI_CVM_ENABLED=0"):
            self.assertIn(rule, image)
        self.assertNotIn("NATFRP_TOKEN", image)
        self.assertIn("!web/icons/*.png", rules)
        self.assertIn("**/*_test.go", rules)

    def test_compose(self):
        cfg = yaml.safe_load((ROOT / "compose.yaml").read_text())
        self.assertEqual(set(cfg["services"]), {"app"})
        app = cfg["services"]["app"]
        self.assertFalse({"networks", "network_mode", "expose", "privileged"} & app.keys())
        self.assertEqual(app["ports"], [
            "${SUI_PANEL_BIND:-127.0.0.1}:${SUI_CONSOLE_PORT:-7101}:7101/tcp",
            "${SUI_PANEL_BIND:-127.0.0.1}:${SUI_PANEL_PORT:-7102}:7102/tcp"])
        self.assertEqual(app["user"], "10001:10001")
        self.assertIs(app["read_only"], True)
        self.assertEqual(app["cap_drop"], ["ALL"])
        self.assertIn("no-new-privileges:true", app["security_opt"])
        self.assertTrue(app["tmpfs"][0].startswith("/tmp:"))
        self.assertGreater(int(app["stop_grace_period"].removesuffix("s")), 30)
        env = app["environment"]
        self.assertEqual(env["SUI_CVM_TRANSPORT"], "${SUI_CVM_TRANSPORT:-ssh}")
        self.assertEqual(env["SUI_FRP_ENABLED"], "${SUI_FRP_ENABLED:-panel}")
        self.assertEqual(env["SUI_CVM_ENABLED"], "${SUI_CVM_ENABLED:-web}")
        for key in ("SUI_ADMIN_USER", "SUI_ADMIN_PASSWORD", "SUI_FRP_WEBUI_PASSWORD", "SUI_FRP_TOKEN"):
            self.assertIn(key, env)
            self.assertIn(key + "_FILE", env)
            self.assertIsNone(env[key])
        self.assertNotIn("NATFRP_TOKEN", env)
        self.assertEqual(app["pull_policy"], "never")
        self.assertEqual(env["PORT"], "9000")
        self.assertIn("http://127.0.0.1:8080", env["PUBLIC_ORIGIN"])
        self.assertEqual(set(cfg["volumes"]), {"data", "private", "sakura"})
        self.assertIn("sakura:/var/lib/suixing/sakura", app["volumes"])
        for key, name in (("DATA_DIR", "data"), ("KEY_DIR", "private")):
            self.assertEqual(env[key], "/var/lib/suixing/" + name)
            self.assertIn(name + ":" + env[key], app["volumes"])

    def test_proxy_structure(self):
        conf = directives(DEPLOY / "nginx.conf")
        server = "http/server"
        route = server + "/location /"
        self.assertEqual([r for r in conf if r[1] == "listen"], [(server, "listen", "127.0.0.1:8080")])
        self.assertEqual([r for r in conf if r[1] == "proxy_pass"],
                         [(route, "proxy_pass", "http://127.0.0.1:9000")])
        for name, value in (("Host", "$http_host"), ("Origin", "$http_origin"), ("Connection", "")):
            self.assertIn((route, "proxy_set_header", name, value), conf)
        for name in ("proxy_cache", "proxy_buffering", "proxy_next_upstream"):
            self.assertIn((route, name, "off"), conf)
        self.assertIn((route, "proxy_read_timeout", "30s"), conf)
        self.assertIn((server, "add_header", "Cache-Control", "no-store", "always"), conf)
        self.assertIn(("http", "client_max_body_size", "32768"), conf)
        self.assertIn(("http", "access_log", "off"), conf)
        for name in ("client_body", "proxy", "fastcgi", "uwsgi", "scgi"):
            self.assertIn(("http", name + "_temp_path", "/tmp/" + name), conf)
        self.assertIn(("", "pid", "/tmp/nginx.pid"), conf)

    def test_shell(self):
        for shell, name in (("bash", "entrypoint.sh"), ("sh", "healthcheck.sh")):
            path = DEPLOY / name
            self.assertNotIn(b"\r", path.read_bytes())
            subprocess.run([shell, "-n", path], check=True)


if __name__ == "__main__":
    unittest.main(verbosity=2)
