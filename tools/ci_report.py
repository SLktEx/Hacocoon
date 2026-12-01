"""Publish a complete JSON evidence file in the selected report directory."""
import json
import os
from pathlib import Path
import tempfile


def write_report(path, data):
    parent = path.parent.resolve()
    if os.environ.get("GITHUB_ACTIONS") == "true":
        roots = [Path(os.environ[key]).resolve(strict=True)
                 for key in ("GITHUB_WORKSPACE", "RUNNER_TEMP") if os.environ.get(key)]
        if not any(parent.is_relative_to(root) for root in roots):
            raise ValueError("CI report must be inside the workspace or runner temp directory")
    parent.mkdir(parents=True, exist_ok=True)
    if not path.name or path.name in (".", ".."):
        raise ValueError("report file name required")
    destination = parent / path.name
    # Replacing a directory entry never truncates the file behind a link.
    fd, temporary = tempfile.mkstemp(dir=parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            json.dump(data, stream, ensure_ascii=True, indent=2)
            stream.write("\n")
        if parent.resolve(strict=True) != parent:
            raise ValueError("report directory changed")
        os.replace(temporary, destination)
    finally:
        Path(temporary).unlink(missing_ok=True)
