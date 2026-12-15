#!/usr/bin/env python3
"""Manage a separate user-level Crewbase and local MLX on macOS."""
import argparse
import os
from pathlib import Path
import plistlib
import subprocess
import sys
import time

BASE = Path.home() / "Library/Application Support/Crewbase-Feishu"
AGENTS = Path.home() / "Library/LaunchAgents"
DOMAIN = f"gui/{os.getuid()}"
JOBS = {
    "mlx": [str(BASE / "mlx/bin/python"), "-m", "mlx_lm", "server",
            "--model", "mlx-community/Qwen3-0.6B-4bit", "--host", "127.0.0.1",
            "--port", "38973", "--temp", "0", "--max-tokens", "512",
            "--chat-template-args", '{"enable_thinking":false}'],
    "gateway": [str(BASE / "crewd"), "--root", str(BASE / "data"),
                "--addr", "127.0.0.1:17888"],
}


def launch(*args, check=True):
    return subprocess.run(["/bin/launchctl", *args], check=check,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def manage(name, action):
    label = "com.crewbase.feishu." + name
    target = DOMAIN + "/" + label
    path = AGENTS / (label + ".plist")
    state = launch("print", target, check=False)
    loaded = state.returncode == 0
    if action == "status":
        print(name, next((line.strip() for line in state.stdout.splitlines()
                          if line.strip().startswith("state =")), "not loaded"))
        return
    if path.is_symlink() or (path.exists() and
            plistlib.loads(path.read_bytes()).get("ProgramArguments", [None])[0] != JOBS[name][0]):
        sys.exit(f"Refusing to replace unrelated job {path}")
    if loaded and not path.exists():
        sys.exit(f"Unmanaged job {label}")
    if action == "install":
        if not os.access(JOBS[name][0], os.X_OK):
            sys.exit(f"Missing executable {JOBS[name][0]}")
        cfg = dict(Label=label, ProgramArguments=JOBS[name], WorkingDirectory=str(BASE),
                   EnvironmentVariables={"HF_HUB_OFFLINE": "1", "CREWBASE_HOME": str(BASE / "data")},
                   RunAtLoad=True, KeepAlive=True, ThrottleInterval=15, ExitTimeOut=20,
                   Umask=0o077, ProcessType="Background")
        AGENTS.mkdir(mode=0o700, parents=True, exist_ok=True)
        tmp = path.with_suffix(".new")
        with tmp.open("xb") as f:
            plistlib.dump(cfg, f)
        tmp.replace(path)
    if loaded and action in ("stop", "install", "restart", "uninstall"):
        launch("bootout", target)
        # launchd can keep a SIGTERMed job registered until ExitTimeOut.
        # Wait before returning to a backup script or starting its replacement.
        deadline = time.monotonic() + 30
        while launch("print", target, check=False).returncode == 0:
            if time.monotonic() >= deadline:
                sys.exit(f"Timed out waiting for {label} to stop")
            time.sleep(0.25)
        loaded = False
    if action == "uninstall":
        path.unlink(missing_ok=True)
    if not loaded and action in ("start", "install", "restart"):
        # bootout can return before the service name has been released.
        for attempt in range(12):
            result = launch("bootstrap", DOMAIN, str(path), check=False)
            if result.returncode == 0:
                break
            if attempt == 11 or "5: Input/output error" not in result.stderr:
                sys.exit(result.stderr.strip() or "bootstrap failed")
            time.sleep(0.5)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["install", "start", "stop", "restart", "status", "uninstall"])
    parser.add_argument("--job", choices=list(JOBS))
    args = parser.parse_args()
    if sys.platform != "darwin" or os.getuid() == 0:
        sys.exit("Run as the signed-in macOS user")
    os.umask(0o077)
    names = [args.job] if args.job else list(JOBS)
    if args.action in ("stop", "uninstall"):
        names.reverse()
    try:
        for job in names:
            manage(job, args.action)
    except subprocess.CalledProcessError as err:
        sys.exit(err.stderr.strip() or str(err))
