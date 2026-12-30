"""Read 'docker compose config --format json' on stdin. Never print the model."""
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CONFIG = Path("deploy/tunnel/config")
MOUNT = "/etc/suixing-tunnel"
LABEL = r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def check(model, root=ROOT):
    services = model["services"]
    app, edge = services["app"], services["edge"]
    for service in (edge, app):
        require(not service.get("ports"), "Host port publishing is forbidden")
    require(app.get("network_mode") == "service:edge" and not app.get("networks"),
            "app must use only the edge network namespace")
    dep = app["depends_on"]["edge"]
    require(dep["condition"] == "service_healthy" and dep.get("restart") is True,
            "Missing edge readiness dependency")
    env = app["environment"]
    require(env.get("SUI_FRP_ENABLED") == "0", "Disable the Sakura launcher in edge mode")
    require(env.get("SUI_CONSOLE_ADDR") == "", "Disable the LAN console in edge mode")
    require(env["DATA_DIR"] == "/var/lib/suixing/data"
            and env["KEY_DIR"] == "/var/lib/suixing/private" and env["PORT"] == "9000",
            "Unexpected app data/key paths or port")
    origin = env["PUBLIC_ORIGIN"]
    require(re.fullmatch(rf"https://{LABEL}(?:\.{LABEL})+\.ts\.net", origin),
            "PUBLIC_ORIGIN must be the lowercase HTTPS MagicDNS origin without :443 or a path")

    require(not any(edge.get(k) for k in ("network_mode", "privileged", "cap_add",
            "devices", "command", "entrypoint", "env_file", "secrets", "volumes_from")),
            "Unexpected edge network, privileges or overrides")
    require(edge["image"] == "tailscale/tailscale:v1.106.5", "Review the pinned image")
    require(edge["logging"]["driver"] == "none", "Do not persist login URLs")
    require(edge["healthcheck"]["test"] == ["CMD", "/bin/sh", MOUNT + "/ready.sh"]
            and not edge["healthcheck"].get("disable"), "Missing local edge check")
    ts = edge["environment"]
    require(re.fullmatch(LABEL, ts["TS_HOSTNAME"]), "Invalid TS_HOSTNAME")
    require(ts == {
        "PUBLIC_ORIGIN": origin, "TS_HOSTNAME": ts["TS_HOSTNAME"],
        "TS_USERSPACE": "true", "TS_AUTH_ONCE": "true", "TS_BOOT_TIMEOUT": "10m",
        "TS_ACCEPT_DNS": "false", "TS_ROUTES": "",
        "TS_EXTRA_ARGS": "--advertise-tags=tag:suixing --accept-routes=false",
        "TS_STATE_DIR": "/var/lib/tailscale", "TS_SERVE_CONFIG": MOUNT + "/serve.json",
    }, "Unexpected edge configuration or mismatched origin")

    mounts = {v["target"]: v for v in edge["volumes"]}
    require(len(edge["volumes"]) == 2, "Unexpected edge mounts")
    state, config = mounts[ts["TS_STATE_DIR"]], mounts[MOUNT]
    require(state["type"] == "volume" and state["source"] == "edge_state"
            and not state.get("read_only") and "edge_state" in model["volumes"],
            "Missing private edge volume")
    require(not model["volumes"]["edge_state"].get("external"), "Use project-local state")
    for name, service in services.items():
        if name != "edge":
            require(not any(v.get("source") == "edge_state" for v in service.get("volumes", []))
                    and not service.get("volumes_from"), "Edge state must not be shared")
    require(config["type"] == "bind" and config.get("read_only") is True
            and (root / config["source"]).resolve() == (root / CONFIG).resolve(),
            "Bind the configuration directory read-only relative to the first file")
    require((root / CONFIG / "ready.sh").is_file(), "Missing readiness check")
    serve = json.loads((root / CONFIG / "serve.json").read_text(encoding="utf-8"))
    require(serve == {
        "TCP": {"443": {"HTTPS": True}},
        "Web": {"${TS_CERT_DOMAIN}:443": {
            "Handlers": {"/": {"Proxy": "http://127.0.0.1:8080"}}}},
    }, "Expected private HTTPS to loopback Nginx only")


if __name__ == "__main__":
    try:
        check(json.load(sys.stdin))
    except (KeyError, TypeError, AttributeError, OSError, json.JSONDecodeError):
        sys.exit("FAIL: incomplete Compose JSON or missing tunnel files")
    except ValueError as error:
        sys.exit(f"FAIL: {error}")
    print("PASS: merged app/edge settings, private state and single HTTPS route")
