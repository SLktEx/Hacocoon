"""Optional quiet wall-clock execution check for the existing native fixture."""

import time


def verify_duration(name, invoke, seconds):
    if type(seconds) is not int or not 1 <= seconds <= 86400:
        raise ValueError("exec observation duration must be between 1 and 86400 seconds")
    started = time.monotonic()
    output = invoke(
        "exec", name, "--", "sh", "-ec",
        'printf "duration-start\\n"; sleep "$1"; printf "duration-end\\n"; exit 7',
        "sh", str(seconds), expected=7, timeout=seconds + 300, limit=128,
    )
    elapsed = time.monotonic() - started
    if output != "duration-start\nduration-end\n" or elapsed < seconds:
        raise RuntimeError("ordinary exec did not complete the requested quiet duration")
    return elapsed
