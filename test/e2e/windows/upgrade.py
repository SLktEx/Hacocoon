#!/usr/bin/env python3
"""Upgrade a populated v0.62.0 WSL fixture using the packaged candidate BAT."""
import argparse
import json
import re
import subprocess
from pathlib import Path

import install
from reclamation_worker import registration


def host(*args):
    command = ["wsl.exe", "-d", install.INSTANCE, "-u", "root", "--exec", "incus", "exec",
               "haco-host", "--project", install.PROJECT, "--", "/usr/local/bin/haco", *args]
    result = subprocess.run(command, check=True, capture_output=True, timeout=900,
                            env=install.inherited_child_environment())
    return install.decode_process_output(result.stdout).strip()


def require_build(version, commit):
    actual = json.loads(host("version", "--json"))
    if (actual["version"], actual["commit"]) != (version, commit):
        raise RuntimeError("installed Host CLI does not identify the expected package")
    install.assert_doctor_report(host("doctor", "--json"), actual)


def inventory(args, snapshot_id):
    env = json.loads(host("env", "status", "--json", args.environment))["environment"]
    sources = json.loads(host("repo", "list", "--json"))["sources"]
    source = next(row for row in sources if row["source"]["id"] == args.repository)
    snapshots = json.loads(host("snapshot", "list", "--json"))
    snapshot = next(row for row in snapshots if row["id"] == snapshot_id)
    if snapshot["state"] != "ready" or not snapshot["oci"] or not snapshot["workspaces"]:
        raise RuntimeError("fixture snapshot is incomplete")
    return {
        "WSL registration": registration(),
        "Environment": {key: env[key] for key in ("name", "runtime_ref", "workspace", "persistent_resource", "base")},
        "repository": source,
        "Base revision": json.loads(host("base", "inspect", "--json", args.base))["revision"],
        "snapshot": snapshot,
        "Policy": install.inspect_root("sha256sum", "/var/lib/hacocoon/policy.json"),
        "sudo policy": install.sudo_policy_digest(),
        "SSH configuration": host("env", "ssh-config", args.environment),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--environment", required=True)
    parser.add_argument("--repository", required=True)
    parser.add_argument("--base", required=True)
    parser.add_argument("--candidate-commit", required=True)
    args = parser.parse_args()
    if not re.fullmatch(r"[a-f0-9]{40}", args.candidate_commit):
        raise ValueError("exact candidate commit is required")
    require_build("0.62.0", "68c539c1710791f62e826b534e0971efe22ab8d5")
    rows = json.loads(host("snapshot", "create", "--json", args.environment))
    if len(rows) != 1 or not re.fullmatch(r"snap-[a-f0-9]{32}", rows[0]["id"]):
        raise RuntimeError("published release did not create the fixture snapshot")
    saved = rows[0]["id"]
    before = inventory(args, saved)
    install.run_phase("upgrade-existing-distribution", install.run_bat, args.package,
                      use_cached_wsl_image=True)
    install.run_phase("upgraded-host-entry", install.host_session, create=False)
    install.run_phase("upgraded-host-assertions", install.assert_host)
    version = (args.package / "VERSION").read_text().strip().removeprefix("v")
    require_build(version, args.candidate_commit)
    after = inventory(args, saved)
    for name, expected in before.items():
        if after[name] != expected:
            raise RuntimeError(f"upgrade changed the fixture's {name}")
    status = json.loads(host("env", "status", "--json", args.environment))
    if status["state"] == "stopped":
        host("env", "start", args.environment)
    restored = "upgrade-" + saved
    restored_env = json.loads(host("open", "--new", "--client", "none", "--json",
                                   "--snapshot", saved, "--name", restored))
    original = before["Environment"]
    if (restored_env["name"] != restored or restored_env["workspace"]["id"] == original["workspace"]["id"]
            or restored_env["persistent_resource"]["id"] == original["persistent_resource"]["id"]):
        raise RuntimeError("snapshot did not restore an independent Workspace and OCI Store")
    install.inspect_root("incus", "exec", "haco-" + restored, "--project", install.PROJECT, "--",
                         "/bin/sh", "-ec", 'test "$(cat /workspace/tracked)" = uncommitted && '
                         'test "$(cat /root/transfer-marker)" = rootfs-kept && '
                         'test "$(cat /var/lib/hacocoon-oci/transfer-marker)" = oci-kept')
    host("env", "stop", restored)


if __name__ == "__main__":
    main()
