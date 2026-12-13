"""Bounded, offline concurrency acceptance through the ordinary product CLI."""

import json
import os
import secrets
import select
import subprocess
import sys
import time

from environment_exec_cancel import cleanup_environment, run_product


SCALING_LIMITS = {4: (180, 90), 10: (600, 300), 20: (900, 600)}


HELD_COMMAND = r'''
set -efu
test "$PWD" = /workspace
test ! -e parallel-owner
printf '%s' "$1" > parallel-owner
printf 'PARALLEL-READY %s\n' "$1"
IFS= read -r release
test "$release" = "$1"
test "$(cat parallel-owner)" = "$1"
printf 'PARALLEL-DONE %s\n' "$1"
exit 17
'''


def read_receipt(process, expected, deadline):
    """Accept exactly one bounded line; never display guest text on failure."""
    observed = bytearray()
    while not observed.endswith(b"\n"):
        left = deadline - time.monotonic()
        if left <= 0:
            raise RuntimeError("parallel execution receipt timed out")
        ready, _, _ = select.select([process.stdout], [], [], left)
        if not ready:
            raise RuntimeError("parallel execution receipt timed out")
        part = os.read(process.stdout.fileno(), 1)
        if not part:
            raise RuntimeError("parallel execution ended before its receipt")
        observed.extend(part)
        if len(observed) > 128:
            raise RuntimeError("parallel execution receipt exceeded its bound")
    if observed != expected:
        raise RuntimeError("parallel execution receipt did not match its owner")


def read_rows(invoke, *, timeout=300):
    values = json.loads(invoke("env", "ls", "--json", timeout=timeout))
    if not isinstance(values, list) or any(not isinstance(row, dict) for row in values):
        raise RuntimeError("parallel fixture could not inspect Environment ownership")
    rows = {}
    for row in values:
        name = row.get("name")
        if not isinstance(name, str) or not name or name in rows:
            raise RuntimeError("parallel fixture Environment inventory was ambiguous")
        rows[name] = row
    return rows


def require_distinct_owners(owned):
    workspaces, paths, runtimes = set(), set(), set()
    for name, original in owned.items():
        if not isinstance(original, dict) or original.get("name") != name or not original.get("created_at"):
            raise RuntimeError("parallel fixture created ownership was unavailable")
        work = original.get("workspace")
        if not isinstance(work, dict):
            raise RuntimeError("parallel fixture Workspace ownership was unavailable")
        for field, seen in ((work.get("id"), workspaces), (work.get("path"), paths),
                            (original.get("runtime_ref"), runtimes)):
            if not isinstance(field, str) or not field or field in seen:
                raise RuntimeError("parallel fixture did not receive independent ownership")
            seen.add(field)


def memory_snapshot():
    """Whole runner observation, including its other work; not per-Env RAM."""
    values = {}
    with open("/proc/meminfo", encoding="ascii") as source:
        for line in source:
            parts = line.split()
            if parts[0] in {"MemTotal:", "MemAvailable:"}:
                if len(parts) != 3 or parts[2] != "kB" or not parts[1].isdigit():
                    raise RuntimeError("parallel fixture host memory observation was invalid")
                values[parts[0]] = int(parts[1]) * 1024
    total, available = values.get("MemTotal:"), values.get("MemAvailable:")
    if not isinstance(total, int) or not isinstance(available, int) or not 0 <= available <= total:
        raise RuntimeError("parallel fixture host memory observation was unavailable")
    return {"host_memory_total_bytes": total, "host_memory_available_bytes": available}


def stop_children(processes):
    """Signal all owned children first; share the 30+10 second cleanup budget."""
    failed = False
    for process, _ in processes:
        try:
            if process.poll() is None:
                process.terminate()
        except OSError:
            failed = True
    deadline = time.monotonic() + 30
    for process, _ in processes:
        try:
            process.wait(timeout=max(0, deadline - time.monotonic()))
        except subprocess.TimeoutExpired:
            try:
                process.kill()
            except OSError:
                failed = True
        except OSError:
            failed = True
    deadline = time.monotonic() + 10
    for process, _ in processes:
        try:
            process.wait(timeout=max(0, deadline - time.monotonic()))
        except (OSError, subprocess.TimeoutExpired):
            failed = True
        for pipe in (process.stdin, process.stdout):
            try:
                if not pipe.closed:
                    pipe.close()
            except OSError:
                failed = True
    if failed:
        raise RuntimeError("parallel fixture local child cleanup was unconfirmed")


def verify_parallel(product, image, count=4):
    if type(count) is not int or count not in SCALING_LIMITS:
        raise ValueError("parallel Environment count must be 4, 10 or 20")
    if os.environ.get("GITHUB_ACTIONS") != "true" or os.environ.get("HACO_CI_RUNNER_ENVIRONMENT") != "github-hosted":
        raise RuntimeError("parallel acceptance requires the disposable GHA host")

    observation_seconds, cleanup_seconds = SCALING_LIMITS[count]
    deadline = time.monotonic() + observation_seconds

    def invoke(*args, **kwargs):
        left = deadline - time.monotonic()
        if left <= 0:
            raise RuntimeError("parallel fixture observation budget expired")
        kwargs["timeout"] = min(kwargs.get("timeout", 300), left)
        return run_product(product, *args, **kwargs)

    def rows(**kwargs):
        return read_rows(invoke, **kwargs)

    baseline, owned, processes = rows(), {}, []
    timings = []
    token = secrets.token_hex(5)
    try:
        # Existing native CI has a separate baseline Environment. Report the
        # complete inventory count as well as this fixture's owned count.
        for index in range(1, count + 1):
            if memory_snapshot()["host_memory_available_bytes"] < (2 << 30):
                raise RuntimeError("parallel fixture stopped expansion below its host memory reserve")
            name = f"parallel-{token}-{index}"
            if name in baseline:
                raise RuntimeError("parallel fixture name was already present")
            owned[name] = None  # An uncertain creation is retained, never guessed.
            started = time.monotonic()
            invoke("open", "--new", image, "--name", name, "--client", "none")
            timings.append(time.monotonic() - started)
            current = rows()
            owned[name] = current.get(name)
            require_distinct_owners(owned)
            if current != baseline | owned:
                raise RuntimeError("parallel creation changed another Environment")
            owner = f"{token}-{index}"
            process = subprocess.Popen(
                [product, "exec", "-i", name, "--", "sh", "-ec", HELD_COMMAND, "haco-parallel", owner],
                stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0,
            )
            processes.append((process, owner))
            read_receipt(process, f"PARALLEL-READY {owner}\n".encode("ascii"), min(deadline, time.monotonic() + 120))
            if index in (1, 2, 4, 10, 20):
                # No release input is sent until every selected command is ready.
                # This observes overlapping executions, not merely starts.
                if any(child.poll() is not None for child, _ in processes):
                    raise RuntimeError("parallel command ended before the shared release")
                for current_name, original in owned.items():
                    status = json.loads(invoke("env", "status", current_name, "--json"))
                    if status.get("environment") != original or status.get("state") != "running":
                        raise RuntimeError("parallel Environment identity or running state changed")
                print(json.dumps({"operation": "parallel_environment_acceptance", "phase": "held",
                                  "fixture_environments": index, "inventory_environments": len(current),
                                  "overlapping_commands": index, "codex_inferences": 0,
                                  "create_and_start_seconds": timings.copy(), **memory_snapshot()},
                                 sort_keys=True), flush=True)

        for process, owner in processes:
            process.stdin.write(f"{owner}\n".encode("ascii"))
            process.stdin.close()
        for process, owner in processes:
            completion_deadline = min(deadline, time.monotonic() + 60)
            read_receipt(process, f"PARALLEL-DONE {owner}\n".encode("ascii"), completion_deadline)
            ready, _, _ = select.select([process.stdout], [], [], max(0, completion_deadline - time.monotonic()))
            if not ready or os.read(process.stdout.fileno(), 1):
                raise RuntimeError("parallel command produced unexpected trailing output")
            process.wait(timeout=max(0, completion_deadline - time.monotonic()))
            if process.returncode != 17:
                raise RuntimeError("parallel command did not preserve its exit code")

        stop_times, start_times = [], []
        for name in owned:
            started = time.monotonic()
            invoke("stop", name)
            stop_times.append(time.monotonic() - started)
        for index, (name, original) in enumerate(owned.items(), start=1):
            status = json.loads(invoke("env", "status", name, "--json"))
            if status.get("environment") != original or status.get("state") != "stopped":
                raise RuntimeError("parallel stop changed Environment ownership")
            started = time.monotonic()
            invoke("start", name)
            start_times.append(time.monotonic() - started)
            result = invoke("exec", name, "--", "cat", "/workspace/parallel-owner")
            if result != f"{token}-{index}":
                raise RuntimeError("parallel Workspace data mixed or changed after restart")
        if rows() != baseline | owned:
            raise RuntimeError("parallel execution changed retained Environment ownership")
        print(json.dumps({"operation": "parallel_environment_acceptance", "phase": "resumed",
                          "fixture_environments": count, "inventory_environments": len(baseline) + count,
                          "completed_commands": count, "codex_inferences": 0,
                          "stop_seconds": stop_times, "start_seconds": start_times,
                          **memory_snapshot()}, sort_keys=True), flush=True)
    finally:
        primary = sys.exc_info()[1]
        cleanup_errors = []
        try:
            stop_children(processes)
        except Exception:
            cleanup_errors.append("parallel fixture local child cleanup failed")
        # Cleanup has its own shared reserve after the observation deadline.
        # Expiration retains unconfirmed Environments rather than deleting by name.
        deadline = time.monotonic() + cleanup_seconds
        for name, original in reversed(owned.items()):
            try:
                cleanup_environment(name, original, invoke, rows, primary)
            except Exception:
                cleanup_errors.append("parallel fixture retained an Environment after failed cleanup")
        if cleanup_errors:
            if primary is not None:
                for message in cleanup_errors:
                    primary.add_note(message)
            else:
                raise RuntimeError("; ".join(cleanup_errors)) from None
    if rows() != baseline:
        raise RuntimeError("parallel fixture did not restore its original Environment inventory")
    stages = "-".join(str(stage) for stage in (1, 2, 4, 10, 20) if stage <= count)
    held = "FOUR" if count == 4 else str(count)
    print(f"ENVIRONMENT PARALLEL {stages} / {held} HELD EXECS / WORKSPACE ISOLATION / RESTART / OWNED CLEANUP: PASS")
