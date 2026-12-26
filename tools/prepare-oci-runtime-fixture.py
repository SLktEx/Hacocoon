#!/usr/bin/env python3
"""Fetch pinned runtime distributions into a new E2E-only directory.

Never installs or executes downloaded tools on the Physical Host. The Incus
fixture rechecks hashes before putting them into its disposable instances.
"""
import hashlib
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.request

ASSETS = (
    ("nerdctl-full.tar.gz", "https://github.com/containerd/nerdctl/releases/download/v2.3.5/nerdctl-full-2.3.5-linux-amd64.tar.gz",
     "b697295c623639734aaab737523c808fd3cc8d3046039fd94fff1744e4c317aa"),
    ("docker.tgz", "https://download.docker.com/linux/static/stable/x86_64/docker-28.5.2.tgz",
     "ea90cfd12e1eeb12aa1c971741adb8bd4ed88e2a574eaac13f5029a1dbc6300d"),
)

GO_VERSION = "1.26.12"
GO_SHA256 = "625e6b3f7170876645a980a9c5813c1bba8b3182ba2d06f002b8dcbb599b9f1f"
PROJECT_ARCHIVE_LIMIT = 128 * 1024 * 1024


def fetch_asset(destination, name, url, expected, limit=512 * 1024 * 1024):
    digest, size = hashlib.sha256(), 0
    with urllib.request.urlopen(url, timeout=60) as response, (destination / name).open("xb") as output:
        while chunk := response.read(1024 * 1024):
            size += len(chunk)
            if size > limit:
                raise RuntimeError("oversized fixture distribution")
            digest.update(chunk)
            output.write(chunk)
    if digest.hexdigest() != expected:
        raise RuntimeError("fixture digest mismatch: " + name)
    print(name + " verified " + expected, flush=True)


def archive_inventory(path, prefix=None):
    """Only bounded ordinary files/directories; no links, sparse files or .git."""
    total, count = 0, 0
    with tarfile.open(path) as archive:
        for member in archive:
            name = pathlib.PurePosixPath(member.name)
            count += 1
            total += member.size
            if (name.is_absolute() or ".." in name.parts or ".git" in name.parts
                    or not name.parts or (prefix and name.parts[0] != prefix)
                    or not (member.isfile() or member.isdir()) or member.sparse is not None
                    or member.size < 0 or count > 50000 or total > 768 * 1024 * 1024):
                raise RuntimeError("unsafe or oversized project input archive")
    return total


def project_inputs(destination):
    """Prepare public project tooling, not capabilities missing from the Base."""
    repository = pathlib.Path(__file__).resolve().parents[1]
    if shutil.disk_usage(destination).free < 4 * 1024**3:
        raise RuntimeError("project preparation requires 4 GiB available space")
    subprocess.run(["git", "diff", "--exit-code", "HEAD"], cwd=repository,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True, timeout=30)
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repository, text=True, timeout=30).strip()
    if not re.fullmatch(r"[a-f0-9]{40}", revision):
        raise RuntimeError("project commit identity unavailable")
    subprocess.run(["git", "archive", "--format=tar", "--output=" + str(destination / "source.tar"), revision],
                   cwd=repository, check=True, timeout=30)
    if (destination / "source.tar").stat().st_size > PROJECT_ARCHIVE_LIMIT:
        raise RuntimeError("oversized project source")
    archive_inventory(destination / "source.tar")
    go = shutil.which("go")
    if not go:
        raise RuntimeError("existing CI Go tool is required for public vendoring")
    with tempfile.TemporaryDirectory(prefix="public-project-", dir=destination) as temporary:
        work = pathlib.Path(temporary)
        source = work / "source"
        source.mkdir()
        with tarfile.open(destination / "source.tar") as archive:
            archive.extractall(source, filter="data")
        # No ambient Go workspace, Git config, private-module exception or credentials.
        environment = {"PATH": str(pathlib.Path(go).parent) + os.pathsep + "/usr/bin:/bin",
                       "HOME": str(work / "home"), "GOPATH": str(work / "cache"),
                       "GOCACHE": str(work / "build-cache"), "GOENV": "off", "GOWORK": "off",
                       "GOTOOLCHAIN": "local", "GOPROXY": "https://proxy.golang.org",
                       "GOSUMDB": "sum.golang.org", "CGO_ENABLED": "0"}
        original = {name: (source / name).read_bytes() for name in ("go.mod", "go.sum")}
        module = json.loads(subprocess.check_output([go, "mod", "edit", "-json"], cwd=source,
                                                  env=environment, timeout=30))
        if module.get("Replace") or module.get("Exclude"):
            raise RuntimeError("project fixture does not accept replacement or excluded dependencies")
        subprocess.run([go, "mod", "vendor"], cwd=source, env=environment, check=True, timeout=120)
        if any((source / name).read_bytes() != content for name, content in original.items()):
            raise RuntimeError("project vendoring changed the recorded dependency locks")
        with tarfile.open(destination / "vendor.tar", "w") as archive:
            archive.add(source / "vendor", arcname="vendor")
    if (destination / "vendor.tar").stat().st_size > PROJECT_ARCHIVE_LIMIT:
        raise RuntimeError("oversized public vendor input")
    archive_inventory(destination / "vendor.tar", "vendor")
    fetch_asset(destination, "go.tar.gz", f"https://go.dev/dl/go{GO_VERSION}.linux-amd64.tar.gz",
                GO_SHA256, PROJECT_ARCHIVE_LIMIT)
    archive_inventory(destination / "go.tar.gz", "go")
    files = {}
    for name in ("source.tar", "vendor.tar", "go.tar.gz"):
        with (destination / name).open("rb") as content:
            digest = hashlib.file_digest(content, "sha256").hexdigest()
        files[name] = {"bytes": (destination / name).stat().st_size, "sha256": digest}
    manifest = {"version": 1, "source_commit": revision, "go_version": GO_VERSION, "files": files}
    (destination / "manifest.json").write_text(json.dumps(manifest, sort_keys=True) + "\n")
    print("public Hacocoon project inputs verified at " + revision, flush=True)


def main():
    project = len(sys.argv) == 3 and sys.argv[1] == "--project"
    if not project and len(sys.argv) != 2:
        raise SystemExit("usage: prepare-oci-runtime-fixture.py [--project] NEW_DIRECTORY")
    destination = pathlib.Path(sys.argv[-1]).absolute()
    destination.mkdir(mode=0o700, parents=False, exist_ok=False)
    if project:
        project_inputs(destination)
        return
    for name, url, expected in ASSETS:
        fetch_asset(destination, name, url, expected)


if __name__ == "__main__":
    main()
