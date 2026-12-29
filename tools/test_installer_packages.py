#!/usr/bin/env python3
from __future__ import annotations

import hashlib
import io
import importlib.util
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
VERSION = "v9.8.7-test"


def digest(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


with tempfile.TemporaryDirectory() as temp:
    temp_root = Path(temp)
    dist = temp_root / "dist"
    out = temp_root / "out"
    dist.mkdir()

    checksum_lines = []
    for arch in ("amd64", "arm64"):
        archive = dist / f"haco_linux_{arch}.tar.gz"
        archive.write_bytes(f"fake-{arch}-archive\n".encode())
        checksum_lines.append(f"{digest(archive)}  {archive.name}\n")
        native = dist / f"haco_review_windows_{arch}.zip"
        with zipfile.ZipFile(native, "w") as zf:
            zf.writestr("haco-review.exe", f"fake-review-{arch}".encode())
        checksum_lines.append(f"{digest(native)}  {native.name}\n")
        helper = dist / f"haco_wsl_windows_{arch}.zip"
        with zipfile.ZipFile(helper, "w") as zf:
            zf.writestr("haco-wsl.exe", f"fake-wsl-{arch}".encode())
        checksum_lines.append(f"{digest(helper)}  {helper.name}\n")
        tunnel = dist / f"haco_tunnel_windows_{arch}.zip"
        with zipfile.ZipFile(tunnel, "w") as zf:
            zf.writestr("haco-tunnel.exe", f"fake-tunnel-{arch}".encode())
        checksum_lines.append(f"{digest(tunnel)}  {tunnel.name}\n")

    (dist / "checksums.txt").write_text("".join(checksum_lines), encoding="utf-8")

    subprocess.run(
        [
            sys.executable,
            str(ROOT / "tools" / "package_installers.py"),
            "--dist",
            str(dist),
            "--output",
            str(out),
            "--version",
            VERSION,
        ],
        cwd=ROOT,
        check=True,
    )

    expected_release = {
        "haco_linux_amd64.tar.gz",
        "haco_linux_arm64.tar.gz",
        "hacocoon-windows-amd64.zip",
        "hacocoon-windows-arm64.zip",
        "hacocoon-ubuntu-amd64.tar.gz",
        "hacocoon-ubuntu-arm64.tar.gz",
        "checksums.txt",
    }
    actual_release = {path.name for path in out.iterdir()}
    if actual_release != expected_release:
        raise SystemExit(f"unexpected release payload: {sorted(actual_release)!r}")

    for arch in ("amd64", "arm64"):
        other = "arm64" if arch == "amd64" else "amd64"
        archive_name = f"haco_linux_{arch}.tar.gz"
        checksum_line = f"{digest(dist / archive_name)}  {archive_name}\n"

        with zipfile.ZipFile(out / f"hacocoon-windows-{arch}.zip") as zf:
            names = zf.namelist()
            expected = [
                "install-windows.bat",
                "install-windows.ps1",
                "windows-review.ps1",
                "haco-review.exe",
                "haco-wsl.exe",
                "haco-tunnel.exe",
                "install.sh",
                "incus-lts.sh",
                "setup-wsl-host-interop.py",
                "incus-boot-guard.py",
                "hacocoon-environments.vsix",
                archive_name,
                "checksums.txt",
                "VERSION",
            ]
            if names != expected:
                raise SystemExit(f"unexpected Windows {arch} package: {names!r}")
            vsix = zf.read("hacocoon-environments.vsix")
            with zipfile.ZipFile(io.BytesIO(vsix)) as extension:
                for name in ("package.json", "extension.js"):
                    assert extension.read("extension/" + name) == (ROOT / "clients/vscode-environments" / name).read_bytes()
            for forbidden in ("haco-windows.cmd", "haco-windows.ps1"):
                if forbidden in names:
                    raise SystemExit(f"Windows {arch} package unexpectedly contains native haco launcher {forbidden}")
            if f"haco_linux_{other}.tar.gz" in names:
                raise SystemExit(f"Windows {arch} package contains the wrong architecture")
            native_checksum = hashlib.sha256(f"fake-review-{arch}".encode()).hexdigest() + "  haco-review.exe\n"
            native_checksum += hashlib.sha256(f"fake-wsl-{arch}".encode()).hexdigest() + "  haco-wsl.exe\n"
            native_checksum += hashlib.sha256(f"fake-tunnel-{arch}".encode()).hexdigest() + "  haco-tunnel.exe\n"
            if zf.read("haco-tunnel.exe") != f"fake-tunnel-{arch}".encode():
                raise SystemExit("Wrong Windows tunnel architecture")
            if zf.read("haco-wsl.exe") != f"fake-wsl-{arch}".encode():
                raise SystemExit("Wrong Windows helper architecture")
            if zf.read("checksums.txt").decode() != checksum_line + native_checksum:
                raise SystemExit(f"Windows {arch} inner checksum mismatch")
            if zf.read("VERSION").decode() != VERSION + "\n":
                raise SystemExit(f"Windows {arch} version mismatch")

            windows_installer = zf.read("install-windows.ps1").decode("utf-8")
            for required in (
                "function Invoke-WslInstall",
                'Join-Path ([Environment]::SystemDirectory) "wsl.exe"',
                "& $systemWsl @Arguments",
                "New-WslInstance $InstanceName $args",
                "Invoke-WslInstall $Name $Arguments",
                "$createExitCode = $LASTEXITCODE",
            ):
                if required not in windows_installer:
                    raise SystemExit(
                        f"Windows {arch} package is missing native WSL creation behavior: {required!r}"
                    )
            if "Creating the dedicated Hacocoon WSL instance requires an elevated PowerShell." in windows_installer:
                raise SystemExit(f"Windows {arch} package still contains the old elevation hard failure")
            if 'Start-Process' in windows_installer or 'Invoke-ElevatedWsl' in windows_installer:
                raise SystemExit(f"Windows {arch} package still creates a separate elevated console")
            if "$createExitCode = if (Test-Administrator)" in windows_installer:
                raise SystemExit(
                    f"Windows {arch} package captures wsl.exe stdout into its exit-code variable"
                )

            for required in (
                '[switch]$InteractiveUserSetup', '[switch]$UseCachedWslImage',
                '[switch]$DownloadWslImageOnly',
                '$ManagedLoginUser = "hacocoon"', 'Ensure-ManagedWslLoginUser',
                'Complete-InteractiveWslUserSetup', 'Configure-ManagedWslOobe',
                'Invoke-WslRootShellScript', '"HACO_INSTALL_USER=$loginUser"',
                '--user root --exec env', 'Running common Ubuntu install.sh',
                '$actualSha256 = Get-Sha256Hex $temporaryPath',
                '[Security.Cryptography.SHA256]::Create()',
            ):
                if required not in windows_installer:
                    raise SystemExit(f"Windows installer lost current contract: {required!r}")
            for forbidden in (
                'NOPASSWD', '/etc/sudoers', 'HACO_BOOTSTRAP_LOGIN_USER',
                'Invoke-WslCaptureWithInput', '"--exec", "sh", "-s"',
                'Complete normal Ubuntu user setup, then run this installer again.',
                '"--lock"',
            ):
                if forbidden in windows_installer:
                    raise SystemExit(f"Windows installer restored rejected behavior: {forbidden!r}")
            windows_bat = zf.read("install-windows.bat").decode("utf-8")
            for forbidden in (
                "__install-launcher",
                "WINDOWS_LAUNCHER",
                "HACO_LAUNCHER_EXIT",
                "%LOCALAPPDATA%\\Hacocoon\\bin\\haco.cmd",
                "%LOCALAPPDATA%\\Hacocoon\\bin\\haco-windows.ps1",
            ):
                if forbidden in windows_bat:
                    raise SystemExit(f"Windows {arch} installer still contains native launcher behavior: {forbidden!r}")
            if "Hacocoon Windows installation complete." not in windows_bat:
                raise SystemExit(f"Windows {arch} installer does not expose final completion")

        with tarfile.open(out / f"hacocoon-ubuntu-{arch}.tar.gz", "r:gz") as tf:
            names = tf.getnames()
            expected = ["install-ubuntu.sh", "install.sh", "incus-lts.sh", "setup-wsl-host-interop.py", "incus-boot-guard.py", "hacocoon-environments.vsix", archive_name, "checksums.txt", "VERSION"]
            assert tf.extractfile("hacocoon-environments.vsix").read() == vsix
            if names != expected:
                raise SystemExit(f"unexpected Ubuntu {arch} package: {names!r}")
            if f"haco_linux_{other}.tar.gz" in names:
                raise SystemExit(f"Ubuntu {arch} package contains the wrong architecture")
            if tf.extractfile("checksums.txt").read().decode() != checksum_line:
                raise SystemExit(f"Ubuntu {arch} inner checksum mismatch")
            if tf.extractfile("VERSION").read().decode() != VERSION + "\n":
                raise SystemExit(f"Ubuntu {arch} version mismatch")

    release_checksums = {}
    for line in (out / "checksums.txt").read_text(encoding="utf-8").splitlines():
        value, name = line.split(None, 1)
        release_checksums[name] = value
    for name in expected_release - {"checksums.txt"}:
        if release_checksums.get(name) != digest(out / name):
            raise SystemExit(f"release checksum mismatch for {name}")

    # The outer release checksums must not bless a Linux archive that disagrees
    # with the GoReleaser checksum embedded in both installer bundles.
    for arch in ("amd64", "arm64"):
        bad_archive = dist / f"haco_linux_{arch}.tar.gz"
        original = bad_archive.read_bytes()
        bad_archive.write_bytes(original + b"corrupted-after-checksum")
        rejected_out = temp_root / f"rejected-linux-{arch}"
        rejected = subprocess.run(
            [sys.executable, str(ROOT / "tools" / "package_installers.py"),
             "--dist", str(dist), "--output", str(rejected_out),
             "--version", VERSION, "--arch", arch],
            cwd=ROOT, capture_output=True, text=True,
        )
        if rejected.returncode == 0 or "Linux archive checksum mismatch" not in rejected.stderr:
            raise SystemExit(f"corrupt Linux {arch} archive was not refused (exit {rejected.returncode})")
        if list(rejected_out.iterdir()):
            raise SystemExit(f"corrupt Linux {arch} archive published release files")
        bad_archive.write_bytes(original)

    # Neither the reclaim helper nor the tunnel client may be published after
    # its verified archive bytes change. Both use the common extraction boundary.
    for component, label in (("wsl", "WSL helper"), ("tunnel", "tunnel")):
        bad_helper = dist / f"haco_{component}_windows_amd64.zip"
        original = bad_helper.read_bytes()
        bad_helper.write_bytes(original + b"corrupted-after-checksum")
        rejected_out = temp_root / f"rejected-{component}"
        rejected = subprocess.run(
            [sys.executable, str(ROOT / "tools" / "package_installers.py"),
             "--dist", str(dist), "--output", str(rejected_out),
             "--version", VERSION, "--arch", "amd64"],
            cwd=ROOT, capture_output=True, text=True,
        )
        if rejected.returncode == 0 or f"Windows {label} archive checksum mismatch" not in rejected.stderr:
            raise SystemExit(f"corrupt {component} archive was not refused")
        if (rejected_out / "hacocoon-windows-amd64.zip").exists():
            raise SystemExit(f"corrupt {component} published a Windows bundle")
        bad_helper.write_bytes(original)

# A ConPTY cmd.exe session emits OSC title sequences before and after installer
# output. Normalization must remove each OSC sequence independently instead of
# greedily deleting user-visible text between them.
driver_path = ROOT / "test/e2e/windows/install.py"
spec = importlib.util.spec_from_file_location("windows_installer_user_path_e2e_test", driver_path)
if spec is None or spec.loader is None:
    raise SystemExit(f"cannot load Windows user-path driver from {driver_path}")
driver = importlib.util.module_from_spec(spec)
sys.modules[spec.name] = driver
try:
    spec.loader.exec_module(driver)
    osc_sample = (
        "\x1b]0;before\x1b\\"
        "Hacocoon Windows installation complete."
        "\x1b]0;after\x1b\\"
    )
    normalized = driver.normalize_terminal(osc_sample)
finally:
    sys.modules.pop(spec.name, None)
if normalized != "Hacocoon Windows installation complete.":
    raise SystemExit(f"Windows terminal normalization deleted visible output: {normalized!r}")

# Cache preparation is an image download, not an incomplete installation whose
# failure can be hidden on cache hits. Keep it independent of WSL lifecycle.
cache_workflow = (ROOT / ".github/workflows/windows-wsl-image-cache.yml").read_text(encoding="utf-8")
if "& $installer -DownloadWslImageOnly" not in cache_workflow:
    raise SystemExit("WSL cache warmer must use the download-only installer mode")
for forbidden in ("-UseCachedWslImage", "-InstanceName", "wsl.exe", "continue-on-error"):
    if forbidden in cache_workflow:
        raise SystemExit(f"WSL cache warmer restored lifecycle work or hidden failure: {forbidden!r}")

print("INSTALLER PACKAGES OK")
