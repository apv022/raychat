#!/bin/sh
# Exercise Sol's CONNECT registration endpoint using disposable local identities.
# PackageManager and the Android grant dialog still require an Android test.
set -eu
umask 077
unset SOL_AGENT_KEY SOL_APP_TOKEN SOL_API SOL_TOKEN XDG_DATA_HOME XDG_CONFIG_HOME
HOME=$(mktemp -d)
SOL_DIR=$HOME/node
export HOME SOL_DIR
trap 'sol stop >/dev/null 2>&1 || true; rm -rf "$HOME"' EXIT
sol init --name Test --device Laptop --ui 127.0.0.1:0 --listen 127.0.0.1:0 --transport clearnet --files "$HOME/files" >/dev/null
sol start >/dev/null
python3 -I - <<'PY'
import json, subprocess, pathlib

src = json.loads(pathlib.Path("android/res/raw/sol_connect.json").read_text())
src["version"] = json.loads(pathlib.Path("app.json").read_text())["version"]
updates = src["updates"]

def connect(manifest, allowed, package=updates["package"], cert=updates["cert"]):
    # The success reply includes a one-time token. Discard it.
    body = json.dumps(dict(manifest=manifest, package=package, cert=cert))
    proc = subprocess.run(["sol","app","connect"], text=True, input=body,
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if (proc.returncode == 0) != allowed:
        raise SystemExit("Unexpected CONNECT decision")

connect(src, False, cert="0"*64)
connect(src, False, package="app.unrelated")
legacy = {k:v for k,v in src.items() if k not in ("updates","version")}
connect(legacy, True)
connect(src, True)
subprocess.run(["sol","restart"], check=True, stdout=subprocess.DEVNULL)
connect(dict(src, updates=dict(updates, repository="other/raychat")), False)
connect(legacy, False)
connect(src, True)
print("PASS CONNECT migration, signer, package, restart and source change checks")
PY
