"""Ordinary persistent Environment execution on a disposable real-Incus host."""
import argparse
import json
import os
import secrets
import sys
from environment_exec_arguments import verify_arguments
from environment_exec_duration import verify_duration
from environment_exec_stream import verify_streaming
from environment_exec_cancel import cleanup_environment, run_product, verify_cancellation
from environment_exec_parallel import verify_parallel


def main():
    if os.environ.get("GITHUB_ACTIONS") != "true" or os.environ.get("HACO_CI_RUNNER_ENVIRONMENT") != "github-hosted":
        raise SystemExit("Environment acceptance requires the disposable GHA host")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("product")
    parser.add_argument("image")
    parser.add_argument("--duration-seconds", type=int, default=0,
                        help="also observe a quiet exec for 1–86400 seconds (default: disabled)")
    parser.add_argument("--parallel-environments", type=int, choices=(4, 10, 20), default=4,
                        help="stage independent offline Environments through 1, 2, 4, then 10/20 (default: 4)")
    options = parser.parse_args()
    if not 0 <= options.duration_seconds <= 86400:
        parser.error("--duration-seconds must be between 1 and 86400, or 0 to disable")
    product, image = options.product, options.image
    name = "exec-" + secrets.token_hex(5)

    def invoke(*args, **kwargs):
        return run_product(product, *args, **kwargs)

    def rows(*, timeout=300):
        return {row["name"]: row for row in json.loads(invoke("env", "ls", "--json", timeout=timeout))}

    baseline = rows()
    created, original = False, None
    try:
        invoke("open", "--new", image, "--name", name, "--client", "none")
        created = True
        # Capture ownership before further guest work. If lookup fails, retain the
        # unverified target rather than letting a name-only cleanup guess ownership.
        original = rows().get(name)
        if not original or not original.get("runtime_ref") or not original.get("created_at"):
            original = None
            raise RuntimeError("created Environment identity was unavailable")
        assert invoke("exec", name, "--", "sh", "-ec", 'test "$PWD" = /workspace; printf exec-ok') == "exec-ok"
        invoke("exec", name, "--", "sh", "-c", "exit 17", expected=17)
        verify_arguments(name, invoke)
        verify_streaming(product, name, rows)
        if options.duration_seconds:
            elapsed = verify_duration(name, invoke, options.duration_seconds)
            if rows().get(name) != original:
                raise RuntimeError("long execution changed the retained Environment")
            print(f"ENVIRONMENT EXEC QUIET DURATION {options.duration_seconds}s / EXIT 7: PASS ({elapsed:.3f}s)")
        verify_cancellation(product, name, original, invoke, rows)
        invoke("stop", name)
        invoke("exec", name, "--", "true", expected=1)
    finally:
        if created:
            cleanup_environment(name, original, invoke, rows, sys.exc_info()[1])
    assert rows() == baseline
    print("ENVIRONMENT EXEC / EXIT 17 / STREAM / CANCEL / STOPPED REFUSAL: PASS")
    verify_parallel(product, image, options.parallel_environments)


if __name__ == "__main__":
    main()
