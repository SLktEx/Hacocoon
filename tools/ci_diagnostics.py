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
import tempfile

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
PACKER_STATES = {"preparing", "failed", "recovery-required", "artifact-ready", "import-pending", "imported"}
PACKER_INIT_ERRORS = {"plugin-rate-limit", "plugin-version-unavailable", "unclassified"}
IMPORT_STEPS = {"request", "cleanup"}
IMPORT_ERRORS = {"canceled", "timeout", "invalid_argument", "not_found", "already_exists", "unsupported",
                 "unavailable", "denied", "busy", "incompatible_state", "recovery_required", "internal",
                 "protocol", "permission", "incomplete_stream", "unconfirmed"}

# Execute only this fixed reader inside the already-owned Host. It opens one
# recorded operation, validates its private file, and emits no receipt bodies.
PACKER_RECEIPT_READER = r'''
import json, os, re, stat, sys

def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError()
        result[key] = value
    return result

def init_error(execution):
    # Match only the same specific messages as the native Packer fixture.
    # https://github.com/hashicorp/packer/blob/v1.16.0/packer/plugin-getter/plugins.go
    fields = {"exit_code", "stdout", "stderr", "stdout_truncated", "stderr_truncated"}
    if (not isinstance(execution, dict) or set(execution) != fields
            or type(execution["exit_code"]) is not int or not 1 <= execution["exit_code"] <= 255
            or any(type(execution[key]) is not bool or execution[key]
                   for key in ("stdout_truncated", "stderr_truncated"))):
        return "unclassified"
    streams = (execution["stdout"], execution["stderr"])
    try:
        if any(not isinstance(text, str) or len(text.encode("utf-8")) > 16384 for text in streams):
            return "unclassified"
    except UnicodeError:
        return "unclassified"
    text = "\n".join(streams).lower()
    categories = {category for needle, category in (
        ("plugin host rate limited the plugin getter", "plugin-rate-limit"),
        ("no matching version found in releases", "plugin-version-unavailable"),
        ("no release version found for constraints", "plugin-version-unavailable"),
    ) if needle in text}
    return categories.pop() if len(categories) == 1 else "unclassified"

def observe(root, identity, base):
    invalid = {"state": "invalid"}
    try:
        if not re.fullmatch(r"[a-f0-9]{32}", identity) or not re.fullmatch(r"[a-z0-9][a-z0-9.-]{0,62}", base):
            return invalid
        directory_flags = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC
        parent = os.open(root, directory_flags)
        try:
            info = os.fstat(parent)
            if info.st_uid != os.geteuid() or info.st_mode & 0o022:
                return invalid
            directory = os.open(identity, directory_flags, dir_fd=parent)
        finally:
            os.close(parent)
        try:
            info = os.fstat(directory)
            if info.st_uid != os.geteuid() or info.st_mode & 0o077:
                return invalid
            fd = os.open("receipt.json", os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=directory)
        finally:
            os.close(directory)
        with os.fdopen(fd, "rb") as stream:
            info = os.fstat(stream.fileno())
            if (not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_uid != os.geteuid()
                    or info.st_mode & 0o077 or info.st_size > 262144):
                return invalid
            raw = stream.read(262145)
        if len(raw) > 262144:
            return invalid
        value = json.loads(raw.decode("utf-8"), object_pairs_hook=unique)
        if (not isinstance(value, dict) or value.get("id") != identity or value.get("base_name") != base
                or value.get("state") not in {"preparing", "failed", "recovery-required", "artifact-ready", "import-pending", "imported"}
                or value.get("stage", "") not in {"", "prepare", "fmt", "init", "validate", "project", "build", "export", "import", "cleanup"}):
            return invalid
        result = {"state": "observed", "receipt_state": value["state"], "build_stage": value.get("stage", "")}
        if value["state"] == "failed" and value.get("stage") == "init":
            result["init_error"] = init_error(value.get("execution"))
        if "import_step" in value:
            if value["import_step"] not in {"request", "cleanup"}:
                return invalid
            result["import_step"] = value["import_step"]
        if "import_error" in value:
            if value["import_error"] not in {"canceled", "timeout", "invalid_argument", "not_found", "already_exists", "unsupported", "unavailable", "denied", "busy", "incompatible_state", "recovery_required", "internal", "protocol", "permission", "incomplete_stream", "unconfirmed"}:
                return invalid
            result["import_error"] = value["import_error"]
        if "import_result" in value:
            imported = value["import_result"]
            if not isinstance(imported, dict) or imported.get("state", "") not in {"", "ready", "failed", "cleanup-required", "publication-unconfirmed"}:
                return invalid
            imported_base = imported.get("base", {})
            if not isinstance(imported_base, dict) or imported_base.get("name", "") not in {"", base}:
                return invalid
            revision, builder = imported_base.get("revision", ""), imported.get("builder", "")
            if (not isinstance(revision, str) or revision and not re.fullmatch(r"sha256:[a-f0-9]{64}", revision)
                    or builder not in {"", "build-" + identity}):
                return invalid
            result.update(import_result_state=imported.get("state", ""), revision_present=bool(revision), builder_present=bool(builder))
        return result
    except FileNotFoundError:
        return {"state": "missing"}
    except OSError:
        return {"state": "unavailable"}
    except (ValueError, TypeError, RecursionError):
        return invalid

if __name__ == "__main__":
    print(json.dumps(observe("/var/lib/hacocoon-packer/builds", sys.argv[1], sys.argv[2]), sort_keys=True))
'''


def packer_projection(result):
    """Validate a bounded observation again at the receiving boundary."""
    invalid = {"state": "invalid"}
    try:
        if not isinstance(result, dict):
            return invalid
        if result.get("state") in {"missing", "unavailable", "invalid", "not_recorded", "ownership_unconfirmed"} and set(result) == {"state"}:
            return result
        required = {"state", "receipt_state", "build_stage"}
        optional = {"import_step", "import_error", "import_result_state", "revision_present", "builder_present", "init_error"}
        if (result.get("state") != "observed" or not required <= set(result) or not set(result) <= required | optional
                or result["receipt_state"] not in PACKER_STATES or result["build_stage"] not in INITIAL_IMAGE_STAGES
                or result.get("import_step", "request") not in IMPORT_STEPS
                or result.get("import_error", "unconfirmed") not in IMPORT_ERRORS
                or result.get("import_result_state", "") not in INITIAL_IMAGE_BUILD_STATES - {"recovery-required"}
                or any(key in result and type(result[key]) is not bool for key in ("revision_present", "builder_present"))):
            return invalid
        if "init_error" in result and (result["receipt_state"] != "failed" or result["build_stage"] != "init"
                                       or result["init_error"] not in PACKER_INIT_ERRORS):
            return invalid
        return result
    except TypeError:
        return invalid


def initial_image_projection(result):
    """Accept only fixed public fields, including observations returned via WSL."""
    invalid = {"operation": "initial_image_receipt", "state": "invalid"}
    try:
        if not isinstance(result, dict) or result.get("operation") != "initial_image_receipt":
            return invalid
        if result.get("state") in {"missing", "unavailable", "invalid"} and set(result) == {"operation", "state"}:
            return result
        required = {"operation", "state", "receipt_state", "build_stage", "builder_present"}
        if (result.get("state") != "observed" or not required <= set(result)
                or not set(result) <= required | {"diagnostic", "packer"}
                or result["receipt_state"] not in {"running", "failed", "succeeded"}
                or result["build_stage"] not in INITIAL_IMAGE_STAGES or type(result["builder_present"]) is not bool):
            return invalid
        if "diagnostic" in result:
            diagnostic = result["diagnostic"]
            fields = {"phase", "reason", "exit_code", "stdout_bytes", "stderr_bytes", "stdout_truncated", "stderr_truncated"}
            if (not isinstance(diagnostic, dict) or not fields <= set(diagnostic)
                    or not set(diagnostic) <= fields | {"build_stage", "build_state"}
                    or diagnostic["phase"] not in INITIAL_IMAGE_PHASES or diagnostic["reason"] not in INITIAL_IMAGE_REASONS
                    or diagnostic.get("build_stage", "") not in INITIAL_IMAGE_STAGES
                    or diagnostic.get("build_state", "") not in INITIAL_IMAGE_BUILD_STATES):
                return invalid
            for key, lower, upper in (("exit_code", -1, 255), ("stdout_bytes", 0, (1 << 63) - 1), ("stderr_bytes", 0, (1 << 63) - 1)):
                if type(diagnostic[key]) is not int or not lower <= diagnostic[key] <= upper:
                    return invalid
            if any(type(diagnostic[key]) is not bool for key in ("stdout_truncated", "stderr_truncated")):
                return invalid
        if "packer" in result:
            result = dict(result, packer=packer_projection(result["packer"]))
        return result
    except TypeError:
        return invalid


def parse_initial_image_projection(raw):
    """The Windows observer accepts a single bounded document, never raw text."""
    invalid = {"operation": "initial_image_receipt", "state": "invalid"}
    def unique(pairs):
        value = {}
        for key, item in pairs:
            if key in value:
                raise ValueError()
            value[key] = item
        return value
    try:
        if len(raw) > 8192:
            return invalid
        return initial_image_projection(json.loads(raw.decode("utf-8"), object_pairs_hook=unique))
    except (ValueError, TypeError, RecursionError):
        return invalid


def packer_result(value):
    """Observe only the exact recorded builder in the same Host incarnation."""
    unavailable = {"state": "unavailable"}
    invalid = {"state": "invalid"}
    builder, instance, operation = value.get("builder", ""), value.get("instance", ""), value.get("operation", "")
    base = value.get("base", {})
    if not isinstance(builder, str) or not re.fullmatch(r"haco-packer-[a-f0-9]{32}", builder):
        return {"state": "not_recorded"}
    # Observe retained receipts from the earlier prefix without authorizing replay.
    if (not isinstance(instance, str) or not re.fullmatch(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}", instance)
            or not isinstance(operation, str) or not re.fullmatch(r"[a-f0-9]{32}", operation)
            or not isinstance(base, dict) or base.get("name") not in
            ("ubuntu-26.04-ssh-" + operation, "ubuntu-26.04-openssh-" + operation)):
        return invalid

    def run(args, limit):
        with tempfile.TemporaryFile() as output:
            completed = subprocess.run(args, stdout=output, stderr=subprocess.DEVNULL, timeout=10)
            output.seek(0)
            raw = output.read(limit + 1)
        if completed.returncode or len(raw) > limit:
            raise ValueError()
        return raw.decode("utf-8").strip()

    def current_host():
        prefix = ["incus", "config", "get", "haco-host"]
        role = run(prefix + ["user.hacocoon.role", "--project", "hacocoon"], 128)
        current = run(prefix + ["volatile.uuid", "--project", "hacocoon"], 128)
        return role == "trusted-host" and current == instance

    try:
        if not current_host():
            return {"state": "ownership_unconfirmed"}
        raw = run(["incus", "exec", "haco-host", "--project", "hacocoon", "--", "/usr/bin/python3", "-I", "-c",
                   PACKER_RECEIPT_READER, builder.removeprefix("haco-packer-"), base["name"]], 4096)
        if not current_host():
            return {"state": "ownership_unconfirmed"}
        return packer_projection(json.loads(raw))
    except (OSError, subprocess.TimeoutExpired, UnicodeError):
        return unavailable
    except (ValueError, TypeError, RecursionError):
        return invalid


def initial_image_receipt_file(location):
    """Open a fixed receipt through owned directory descriptors, never a CLI path."""
    if location == "installed":
        anchor, components, root_mask = "/", ("var", "lib", "hacocoon", "initial-image"), 0o022
    elif location == "incus-fixture":
        anchor, components, root_mask = ".", ("haco-root", "initial-image"), 0o077
    else:
        raise ValueError("unknown receipt location")
    flags = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC
    directory = os.open(anchor, flags)
    try:
        info = os.fstat(directory)
        if info.st_uid != os.geteuid() or info.st_mode & root_mask:
            raise ValueError("unsafe receipt anchor")
        for name in components:
            child = os.open(name, flags, dir_fd=directory)
            os.close(directory)
            directory = child
            info = os.fstat(directory)
            forbidden = 0o077 if name == "initial-image" else 0o022
            if info.st_uid != os.geteuid() or info.st_mode & forbidden:
                raise ValueError("unsafe receipt directory")
        return os.open("result.json", os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC,
                       dir_fd=directory)
    finally:
        os.close(directory)


def initial_image_result(location, *, include_packer=False):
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
        fd = initial_image_receipt_file(location)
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
        if "diagnostic" in value:
            result["diagnostic"] = value["diagnostic"]
        result = initial_image_projection(result)
        if include_packer and result["state"] == "observed":
            result["packer"] = packer_result(value)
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
    destination.add_argument("--initial-image-result", choices=("installed", "incus-fixture"))
    parser.add_argument("--packer-result", action="store_true")
    args = parser.parse_args()
    if args.initial_image_result is not None:
        print(json.dumps(initial_image_result(args.initial_image_result, include_packer=args.packer_result), sort_keys=True), file=sys.stderr)
        return
    if args.packer_result:
        parser.error("--packer-result requires --initial-image-result")
    from ci_report import write_report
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
