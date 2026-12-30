"""Offline R01-06 fixture. Requires PyYAML. No pull, up, login or daemon calls."""
import copy
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

import yaml

from check import CONFIG, ROOT, check, require

OVERLAY = Path("deploy/compose.tunnel.yaml")
ORIGIN = "https://suixing.example.ts.net"
BASE = """\
services:
  app:
    image: example.invalid/suixing:fixture
    ports:
      - "127.0.0.1:7101:7101/tcp"
      - "127.0.0.1:7102:7102/tcp"
    environment:
      SUI_FRP_ENABLED: panel
      DATA_DIR: /var/lib/suixing/data
      KEY_DIR: /var/lib/suixing/private
      PORT: "9000"
      PUBLIC_ORIGIN: http://127.0.0.1:8080
    volumes:
      - {type: volume, source: app_data, target: /var/lib/suixing/data}
      - {type: volume, source: app_private, target: /var/lib/suixing/private}
volumes:
  app_data: {}
  app_private: {}
"""


def merge_maps(base, overlay):
    # This fixture only models map and scalar changes after the port reset.
    # Docker Compose itself is the authority for all Compose-specific rules.
    result = copy.deepcopy(base)
    for key, value in overlay.items():
        if key not in result or isinstance(value, str):
            result[key] = value
        else:
            require(isinstance(value, dict) and isinstance(result[key], dict),
                    "Unsupported merge in fixture")
            result[key] = merge_maps(result[key], value)
    return result


class TunnelTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix="suixing-tunnel-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        (self.root / "compose.yaml").write_text(BASE, encoding="utf-8")
        shutil.copytree(ROOT / CONFIG, self.root / CONFIG)
        shutil.copyfile(ROOT / OVERLAY, self.root / OVERLAY)

    def simulate(self):
        base = yaml.safe_load((self.root / "compose.yaml").read_text(encoding="utf-8"))

        class OverlayLoader(yaml.SafeLoader):
            pass

        OverlayLoader.add_constructor("!reset", lambda loader, node: loader.construct_sequence(node))
        source = (self.root / OVERLAY).read_text(encoding="utf-8")
        self.assertIn("ports: !reset []", source)
        overlay = yaml.load(source, Loader=OverlayLoader)
        self.assertEqual(set(overlay["services"]), {"app", "edge"})
        app = overlay["services"]["app"]
        self.assertEqual(set(app), {"network_mode", "environment", "depends_on", "ports"})
        self.assertEqual(app.pop("ports"), [])
        del base["services"]["app"]["ports"]
        self.assertEqual(set(app["environment"]), {"PUBLIC_ORIGIN", "SUI_FRP_ENABLED", "SUI_CONSOLE_ADDR"})
        self.assertEqual(app["environment"]["SUI_CONSOLE_ADDR"], "")
        self.assertEqual(app["environment"]["SUI_FRP_ENABLED"], "0")
        for service in overlay["services"].values():
            env = service["environment"]
            self.assertRegex(env["PUBLIC_ORIGIN"], r"^\$\{PUBLIC_ORIGIN:\?[^}]+\}$")
            env["PUBLIC_ORIGIN"] = ORIGIN
        ts = overlay["services"]["edge"]["environment"]
        self.assertEqual(ts["TS_HOSTNAME"], "${TS_HOSTNAME:-suixing}")
        ts["TS_HOSTNAME"] = "suixing"
        return merge_maps(base, overlay)

    def verify(self, model):
        check(model, self.root)
        app = model["services"]["app"]
        self.assertEqual(app["environment"]["PUBLIC_ORIGIN"], ORIGIN)
        self.assertEqual(app["environment"]["SUI_FRP_ENABLED"], "0")
        self.assertEqual({v["source"] for v in app["volumes"]}, {"app_data", "app_private"})
        self.assertEqual(app["image"], "example.invalid/suixing:fixture")

    def test_mapping_merge(self):
        self.verify(self.simulate())

    def test_preflight_stdin(self):
        model = self.simulate()
        edge = model["services"]["edge"]
        edge["volumes"][1]["source"] = str(ROOT / CONFIG)
        model["volumes"]["edge_state"]["name"] = "suixingfixture_edge_state"
        for origin, expected in [(ORIGIN, 0), (ORIGIN + ":443", 1)]:
            for service in model["services"].values():
                service["environment"]["PUBLIC_ORIGIN"] = origin
            run = subprocess.run([sys.executable, "-B", str(ROOT / "qa/tunnel/check.py")],
                                 input=json.dumps(model), text=True, capture_output=True, timeout=15)
            self.assertEqual(run.returncode, expected, run.stderr)
            self.assertNotIn(ORIGIN, run.stdout + run.stderr)

    def test_unsafe_combinations(self):
        changes = [
            ("app", {"ports": ["8080:8080"]}),
            ("app", {"ports": ["7102:7102"]}),
            ("app", {"networks": {"default": {}}}),
            ("app", {"network_mode": "host"}),
            ("edge", {"ports": ["443:443"]}),
            ("edge", {"cap_add": ["NET_ADMIN"]}),
            ("edge", {"devices": ["/dev/net/tun"]}),
            ("app", {"volumes": [{"source": "edge_state"}]}),
        ]
        for service, change in changes:
            with self.subTest(service=service, key=next(iter(change))):
                model = self.simulate()
                model["services"][service].update(change)
                with self.assertRaises(ValueError):
                    check(model, self.root)
        model = self.simulate()
        model["services"]["app"]["environment"]["SUI_FRP_ENABLED"] = "panel"
        with self.assertRaises(ValueError):
            check(model, self.root)
        for key, value in [("TS_ROUTES", "192.0.2.0/24"), ("PUBLIC_ORIGIN", ORIGIN + "/"),
                           ("TS_USERSPACE", "false"), ("TS_EXTRA_ARGS", "--advertise-exit-node")]:
            with self.subTest(key=key):
                model = self.simulate()
                model["services"]["edge"]["environment"][key] = value
                with self.assertRaises(ValueError):
                    check(model, self.root)

    def test_policy_example(self):
        path = ROOT / "deploy/tunnel/policy.example.json"
        policy = json.loads(path.read_text(encoding="utf-8"))
        self.assertEqual(policy["acls"], [])
        self.assertNotIn("nodeAttrs", policy)
        self.assertEqual(policy["grants"], [{"src": ["group:suixing-users"],
                         "dst": ["tag:suixing"], "ip": ["tcp:443"]}])
        self.assertEqual(policy["tagOwners"], {"tag:suixing": ["autogroup:admin"]})
        self.assertIn("tag:suixing:9000", policy["tests"][0]["deny"])
        self.assertIn("tag:suixing:8080", policy["tests"][0]["deny"])

    def test_docker_compose_config(self):
        if shutil.which("docker"):
            cli = ["docker", "compose"]
        elif shutil.which("docker-compose"):
            cli = ["docker-compose"]
        else:
            self.skipTest("Docker Compose CLI not installed")
        env = {k: v for k, v in os.environ.items()
               if k.upper() in {"PATH", "SYSTEMROOT", "TMP", "TEMP", "TMPDIR", "PATHEXT"}}
        env.update(DOCKER_CONFIG=str(self.root), HOME=str(self.root), USERPROFILE=str(self.root))
        cmd = cli + ["-p", "suixingfixture", "-f", "compose.yaml", "-f", OVERLAY.as_posix(),
                     "config", "--format", "json"]
        print("Temporary project:", " ".join(cmd), flush=True)
        missing = subprocess.run(cmd, cwd=self.root, env=env, capture_output=True, timeout=30)
        self.assertNotEqual(missing.returncode, 0)
        self.assertIn(b"PUBLIC_ORIGIN", missing.stderr)
        env["PUBLIC_ORIGIN"] = ORIGIN
        result = subprocess.run(cmd, cwd=self.root, env=env, capture_output=True, timeout=30)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.verify(json.loads(result.stdout))


if __name__ == "__main__":
    unittest.main(verbosity=2)
