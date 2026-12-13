#!/usr/bin/env python3
"""Bounded CI substrate observations; never archive whole product state/logs."""
import argparse
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys

from ci_report import write_report

SCALAR = re.compile(r"[A-Za-z0-9_. /:+()-]{0,512}\Z")

INITIAL_IMAGE_PHASES = {"receipt", "prepare", "build", "result", "publication", "cleanup", "unknown"}
INITIAL_IMAGE_REASONS = {
    "pending", "open_failed", "read_failed", "save_failed", "invalid", "retained",
    "host_identity", "name_conflict", "image_inspection", "invalid_request", "source_conflict",
    "canceled", "timeout", "missing_deadline", "insufficient_time", "empty", "truncated",
    "oversized", "malformed", "unexpected", "nonzero", "command_error", "unconfirmed",
    "not_ready", "image_changed", "ownership", "unknown",
}
INITIAL_IMAGE_STAGES = {"", "prepare", "fmt", "init", "validate", "project", "build", "export", "import", "cleanup"}
INITIAL_IMAGE_BUILD_STATES = {"", "ready", "failed", "recovery-required", "cleanup-required", "publication-unconfirmed"}


def initial_image_result(path):
    """Project fixed diagnostics only; this observation grants no recovery authority."""
    unavailable = {"operation": "initial_image_receipt", "state": "unavailable"}
    invalid = {"operation": "initial_image_receipt", "state": "invalid"}

    def unique_object(pairs):
        value = {}
        for key, item in pairs:
            if key in value:
                raise ValueError("duplicate receipt field")
            value[key] = item
        return value

    try:
        # Inspect only this fixture's exact private receipt. In particular, a
        # FIFO must not block failure cleanup and links must not read elsewhere.
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(fd, "rb") as stream:
            info = os.fstat(stream.fileno())
            if (not stat.S_ISREG(info.st_mode) or info.st_nlink != 1
                    or info.st_uid != os.geteuid() or info.st_mode & 0o077
                    or info.st_size > 64 << 10):
                return invalid
            raw = stream.read((64 << 10) + 1)
        if len(raw) > 64 << 10:
            return invalid
        value = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_object)
        if not isinstance(value, dict) or value.get("state") not in {"running", "failed", "succeeded"}:
            return invalid
        stage = value.get("stage", "")
        builder = value.get("builder", "")
        if stage not in INITIAL_IMAGE_STAGES or not isinstance(builder, str):
            return invalid
        if builder and not re.fullmatch(r"(?:haco-packer-|build-)[a-f0-9]{32}", builder):
            return invalid
        result = {"operation": "initial_image_receipt", "state": "observed",
                  "receipt_state": value["state"], "build_stage": stage,
                  "builder_present": bool(builder)}
        if "diagnostic" not in value:
            return result
        diagnostic = value["diagnostic"]
        required = {"phase", "reason", "exit_code", "stdout_bytes", "stderr_bytes",
                    "stdout_truncated", "stderr_truncated"}
        optional = {"build_stage", "build_state"}
        if (not isinstance(diagnostic, dict) or not required <= set(diagnostic)
                or not set(diagnostic) <= required | optional):
            return invalid
        if diagnostic["phase"] not in INITIAL_IMAGE_PHASES or diagnostic["reason"] not in INITIAL_IMAGE_REASONS:
            return invalid
        for key, lower, upper in (("exit_code", -1, 255), ("stdout_bytes", 0, (1 << 63) - 1),
                                  ("stderr_bytes", 0, (1 << 63) - 1)):
            if type(diagnostic[key]) is not int or not lower <= diagnostic[key] <= upper:
                return invalid
        if any(type(diagnostic[key]) is not bool for key in ("stdout_truncated", "stderr_truncated")):
            return invalid
        if (diagnostic.get("build_stage", "") not in INITIAL_IMAGE_STAGES
                or diagnostic.get("build_state", "") not in INITIAL_IMAGE_BUILD_STATES):
            return invalid
        result["diagnostic"] = {key: diagnostic[key] for key in sorted(diagnostic)}
        return result
    except FileNotFoundError:
        return {"operation": "initial_image_receipt", "state": "missing"}
    except (OSError, AttributeError):
        return unavailable
    except (ValueError, TypeError, RecursionError):
        return invalid


def probe(command):
    try:
        result = subprocess.run(command, capture_output=True, timeout=10)
        # stdout is accepted only for these fixed version/state commands. Drop
        # any unexpected bytes (including decoding replacements) and every
        # stderr; malformed text must not hide the command's exit status.
        output = result.stdout.decode("utf-8", errors="replace").strip()
        return {"exit_code": result.returncode,
                "value": output if SCALAR.fullmatch(output) else "omitted"}
    except subprocess.TimeoutExpired:
        return {"state": "timeout"}
    except OSError:
        return {"state": "unavailable"}


def inventory(command, fields):
    try:
        result = subprocess.run(command, capture_output=True, timeout=10)
        if result.returncode or len(result.stdout) > 1 << 20:
            return {"state": "unavailable", "exit_code": result.returncode}
        # Invalid stdout remains an unavailable observation, even when the bad
        # byte is in a field we would discard. stderr is never decoded.
        rows = json.loads(result.stdout.decode("utf-8"))
        if not isinstance(rows, list) or len(rows) > 200:
            return {"state": "invalid"}
        # Only identifiers/state are retained, never expanded config, devices,
        # environment, image properties, SSH keys or controller journal bodies.
        selected = []
        for row in rows:
            selected.append({key: row[key] for key in fields if isinstance(row.get(key), str)
                             and re.fullmatch(r"[A-Za-z0-9_.-]{1,128}", row[key])})
        return {"state": "observed", "objects": selected}
    except (OSError, subprocess.TimeoutExpired, ValueError, TypeError, AttributeError):
        return {"state": "unavailable"}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    destination = parser.add_mutually_exclusive_group(required=True)
    destination.add_argument("--output", type=Path)
    destination.add_argument("--initial-image-result", type=Path)
    args = parser.parse_args()
    if args.initial_image_result is not None:
        print(json.dumps(initial_image_result(args.initial_image_result), sort_keys=True), file=sys.stderr)
        return
    data = {"schema": 1, "sha": os.environ.get("GITHUB_SHA"),
            "run": os.environ.get("GITHUB_RUN_ID"), "attempt": os.environ.get("GITHUB_RUN_ATTEMPT"),
            "runner_image": {k: os.environ.get(k) for k in ("ImageOS", "ImageVersion", "RUNNER_OS", "RUNNER_ARCH")}}
    commands = {"kernel": ["uname", "-r"], "go": ["go", "version"]}
    if os.name == "posix":
        commands.update({
            "incus_client": ["incus", "--version"],
            "incus_package": ["dpkg-query", "-W", "-f=${Version}", "incus-base"],
            "incus_service": ["systemctl", "show", "--property=ActiveState", "--value", "incus.service"],
            "controller_service": ["systemctl", "show", "--property=ActiveState", "--value", "haco-controller.service"],
        })
    data["probes"] = {name: probe(command) for name, command in commands.items()}
    if os.name == "posix":
        data["inventory"] = {
            "instances": inventory(["incus", "list", "--all-projects", "--format=json"], ["name", "project", "status"]),
            "networks": inventory(["incus", "network", "list", "--project=default", "--format=json"], ["name", "type", "status"]),
            "storage": inventory(["incus", "storage", "list", "--format=json"], ["name", "driver", "status"]),
        }
    write_report(args.output, data)


if __name__ == "__main__":
    main()
