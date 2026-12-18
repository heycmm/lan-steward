#!/bin/sh
# Validate the resolved Compose model without creating networks or containers.
set -eu
cd "$(dirname "$0")/.."
python3 -IB - <<'PY'
from __future__ import annotations

import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

base = ["docker", "compose", "--env-file", "standalone.env.example",
        "-f", "compose.gateway.yaml", "-f", "compose.standalone.yaml"]
admin = ["-f", "compose.standalone-console.yaml"]
env = {k: v for k, v in os.environ.items() if not k.startswith(("COMPOSE_", "STEWARD_", "IKUAI_", "AI_"))}


def render(directory: Path, overlays: list[str], settings: dict[str, str]) -> dict:
    cmd = base + overlays + ["config", "--format", "json"]
    services = json.loads(subprocess.check_output(cmd, cwd=directory, env={**env, **settings}))["services"]
    gateway = services["gateway"]
    values = gateway["environment"]
    assert values["STEWARD_STANDALONE"] == values["STEWARD_CONNECTION_ONLY"] == "true"
    assert values["STEWARD_INSPECT"] == "ndpi"
    assert not any(k.startswith(("IKUAI_", "AI_", "STEWARD_IKUAI_")) for k in values)
    mounts = {v["target"]: v for v in gateway["volumes"]}
    assert set(mounts) == {"/app/.state", "/run/console", "/run/local-apps"}
    assert mounts["/run/local-apps"]["read_only"]
    return services


with tempfile.TemporaryDirectory(prefix="steward-compose-") as tmp:
    root = Path(tmp)
    for name in ("standalone.env.example", "compose.gateway.yaml", "compose.standalone.yaml",
                 "compose.console.yaml", "compose.standalone-console.yaml"):
        shutil.copyfile(name, root / name)
    # Make an accidental import of the ordinary gateway's env_file observable.
    (root / "steward.env").write_text("IKUAI_URL=https://router.invalid\n", encoding="utf-8")
    observer = render(root, [], {})
    assert set(observer) == {"gateway", "console"}
    values = observer["gateway"]["environment"]
    assert values["STEWARD_OBSERVE_ONLY"] == "true" and values["STEWARD_LOCAL_SESSION"] == "compare"
    assert not json.loads(values["STEWARD_GATEWAY_JSON"]).get("routed_client")

    peer = "192.168.255.3"
    routed = render(root, [], {"STEWARD_CLIENTS": json.dumps([peer]), "STEWARD_ROUTED_CLIENT": peer})
    network = json.loads(routed["gateway"]["environment"]["STEWARD_GATEWAY_JSON"])
    assert network["clients"] == [peer] and network["routed_client"] == peer

    managed = render(root, admin, {
        "STEWARD_OBSERVE_ONLY": "false", "STEWARD_CONSOLE_PORT": "8790",
        "STEWARD_ADMIN_IP": "192.0.2.10", "STEWARD_ADMIN_USER": "admin",
        "STEWARD_ADMIN_CIDR": "192.0.2.0/24", "STEWARD_PRIVATE_DIR": str(root / "private"),
    })
    values = managed["gateway"]["environment"]
    assert values["STEWARD_OBSERVE_ONLY"] == "false"
    assert values["STEWARD_CONSOLE_PORT"] == managed["admin"]["environment"]["STEWARD_CONSOLE_PORT"] == "8790"
    relay = managed["console"]["ports"][0]
    assert relay["host_ip"] == "127.0.0.1" and str(relay["published"]) == "8790"
    mounts = {v["target"]: v for v in managed["admin"]["volumes"]}
    assert set(mounts) == {"/run/console", "/sessions", "/private"}
    assert mounts["/private"]["read_only"] and mounts["/run/console"]["read_only"]
    print("PASS standalone Compose isolation, observation, routed client and admin relay")
PY
