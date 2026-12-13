"""Exercise setup refusal/reuse without granting the test host Incus authority."""
import importlib.util
import hashlib
import io
import os
from pathlib import Path
import stat
import subprocess
import tempfile
import unittest
from unittest import mock
import zipfile

root = Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location("tooling", root / "host_tooling.py")
tooling = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tooling)
exec(compile((root / "host_packer.py").read_text(), "host_packer.py", "exec"), tooling.__dict__)
tooling.INCUS_LTS_SCRIPT = "fixture installer"


class PluginSeedSetupTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.seed = self.root / "cache" / "seed"
        self.name = "packer-plugin-incus_v1.0.5_x5.0_linux_amd64"
        self.binary = b"verified plugin fixture"
        self.foreign_inode = None
        original_directory, original_lstat, original_fstat = tooling.directory, os.lstat, os.fstat

        def directory(path):
            if path == str(self.root):
                return
            self.assertTrue(path.startswith(str(self.root) + "/"))
            original_directory(path)

        def owner(info):
            self.assertEqual(info.st_uid, os.geteuid())
            values = list(info)
            values[4] = 123 if info.st_ino == self.foreign_inode else 0
            values[5] = 0
            return os.stat_result(values)

        for target, name, value in (
                (tooling, "INCUS_PLUGIN_SEED", str(self.seed)),
                (tooling, "INCUS_PLUGIN_BINARIES", {"amd64": (len(self.binary), hashlib.sha256(self.binary).hexdigest())}),
                (tooling, "architecture", lambda: "amd64"), (tooling, "directory", directory),
                (tooling.os, "lstat", lambda path: owner(original_lstat(path))),
                (tooling.os, "fstat", lambda fd: owner(original_fstat(fd)))):
            patch = mock.patch.object(target, name, value)
            patch.start()
            self.addCleanup(patch.stop)
        patch = mock.patch.object(tooling.urllib.request, "build_opener")
        self.opener = patch.start()
        self.addCleanup(patch.stop)
        self.cache = self.seed.parent / (self.name + ".zip")
        self.cache.parent.mkdir()
        self.write_archive()

    def write_archive(self, *, name=None, mode=stat.S_IFREG | 0o755, extra=False, binary=None):
        output = io.BytesIO()
        with zipfile.ZipFile(output, "w") as archive:
            member = zipfile.ZipInfo(name or self.name)
            member.external_attr = mode << 16
            archive.writestr(member, self.binary if binary is None else binary)
            if extra:
                archive.writestr("unselected", b"must not extract")
        data = output.getvalue()
        self.cache.write_bytes(data)
        patch = mock.patch.object(tooling, "INCUS_PLUGIN_ARCHIVES", {"amd64": hashlib.sha256(data).hexdigest()})
        patch.start()
        self.addCleanup(patch.stop)

    def test_verified_seed_reuses_exact_private_binary(self):
        tooling.incus_plugin_seed()
        target = self.seed / self.name
        self.assertEqual(target.read_bytes(), self.binary)
        self.assertEqual(stat.S_IMODE(target.stat().st_mode), 0o500)
        self.assertEqual(stat.S_IMODE(self.seed.stat().st_mode), 0o700)
        inode = target.stat().st_ino
        tooling.incus_plugin_seed()
        self.assertEqual(target.stat().st_ino, inode)
        self.opener.assert_not_called()

    def test_archive_and_binary_pins_both_apply_before_seed_publication(self):
        self.cache.write_bytes(b"corrupt")
        with self.assertRaisesRegex(ValueError, "cache checksum"):
            tooling.incus_plugin_seed()
        self.assertFalse((self.seed / self.name).exists())
        self.write_archive(binary=b"x" * len(self.binary))
        with self.assertRaisesRegex(ValueError, "binary checksum"):
            tooling.incus_plugin_seed()
        self.assertFalse((self.seed / self.name).exists())
        self.opener.assert_not_called()

    def test_only_one_exact_regular_archive_member_is_accepted(self):
        for mutation in ({"name": "../outside"}, {"mode": stat.S_IFLNK | 0o755},
                         {"mode": stat.S_IFREG | 0o4755}, {"extra": True}, {"binary": b"oversized payload!"}):
            with self.subTest(mutation=mutation):
                self.write_archive(**mutation)
                with self.assertRaises(ValueError):
                    tooling.incus_plugin_seed()
                self.assertFalse((self.seed / self.name).exists())
        self.opener.assert_not_called()

    def test_existing_seed_links_foreign_ownership_and_corruption_are_not_repaired(self):
        tooling.incus_plugin_seed()
        target = self.seed / self.name
        for kind in ("symlink", "hardlink", "foreign", "corrupt", "mode"):
            with self.subTest(kind=kind):
                target.unlink()
                target.write_bytes(self.binary)
                target.chmod(0o500)
                if kind in ("symlink", "hardlink"):
                    outside = self.root / kind
                    outside.write_bytes(self.binary)
                    outside.chmod(0o500)
                    target.unlink()
                    if kind == "symlink":
                        target.symlink_to(outside)
                    else:
                        os.link(outside, target)
                elif kind == "foreign":
                    self.foreign_inode = target.stat().st_ino
                elif kind == "corrupt":
                    target.chmod(0o700)
                    target.write_bytes(b"x" * len(self.binary))
                    target.chmod(0o500)
                else:
                    target.chmod(0o700)
                before = target.read_bytes()
                with self.assertRaises(ValueError):
                    tooling.incus_plugin_seed()
                self.assertEqual(target.read_bytes(), before)
                self.foreign_inode = None
        self.opener.assert_not_called()

    def test_download_uses_pinned_https_without_ambient_proxy(self):
        data = self.cache.read_bytes()
        self.cache.unlink()
        response = mock.MagicMock()
        response.__enter__.return_value = response
        response.url = "https://release-assets.githubusercontent.com/fixed"
        response.read.return_value = data
        self.opener.return_value.open.return_value = response
        with mock.patch.object(tooling.urllib.request, "ProxyHandler", wraps=tooling.urllib.request.ProxyHandler) as proxy:
            tooling.incus_plugin_seed()
        proxy.assert_called_once_with({})
        self.opener.return_value.open.assert_called_once_with(
            "https://github.com/bketelsen/packer-plugin-incus/releases/download/v1.0.5/" + self.name + ".zip", timeout=60)
        response.read.assert_called_once_with(tooling.INCUS_PLUGIN_LIMIT + 1)
        self.assertEqual(self.cache.read_bytes(), data)

    def test_worker_and_setup_pin_the_same_official_binary(self):
        spec = importlib.util.spec_from_file_location("worker", root.parent / "packer" / "build.py")
        worker = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(worker)
        # setUp substitutes a small payload only for the filesystem cases above.
        namespace = dict(tooling.__dict__)
        exec(compile((root / "host_packer.py").read_text(), "host_packer.py", "exec"), namespace)
        self.assertEqual(worker.INCUS_PLUGIN_BINARIES, namespace["INCUS_PLUGIN_BINARIES"])
        self.assertEqual(str(worker.INCUS_PLUGIN_SEED), namespace["INCUS_PLUGIN_SEED"])


class QueryBoundsTests(unittest.TestCase):
    def test_query_output_limit_is_enforced_in_child(self):
        actual_run = subprocess.run
        def child(argv, **kwargs):
            return actual_run(["/usr/bin/python3", "-c", "import os; os.write(1,b'x'*(2<<20)); os.write(1,b'y')"], **kwargs)
        with mock.patch.object(tooling.subprocess, "run", side_effect=child):
            with self.assertRaises(subprocess.CalledProcessError):
                tooling.nested_query("/1.0")


class NestedSetupTests(unittest.TestCase):
    def setUp(self):
        self.calls = []
        self.responses = {
            "/1.0": {"config": {}},
            "/1.0/instances": [], "/1.0/images": [], "/1.0/storage-pools": [],
            "/1.0/projects": ["/1.0/projects/default"],
            "/1.0/profiles?recursion=1": [{"name":"default", "config":{}, "devices":{}}],
            "/1.0/storage-pools?recursion=1": [], "/1.0/networks?recursion=1": [],
        }
        for name, replacement in (
                ("run", lambda args: self.calls.append(args)),
                ("nested_query", lambda path: self.responses[path]),
                ("directory", lambda path: None)):
            patch = mock.patch.object(tooling, name, replacement)
            patch.start()
            self.addCleanup(patch.stop)
        for owner, name, options in (
                (tooling.os, "chmod", {}),
                (tooling.os.path, "exists", {"return_value": True}),
                (tooling.subprocess, "run", {})):
            patch = mock.patch.object(owner, name, **options)
            patch.start()
            self.addCleanup(patch.stop)

    def test_fresh_daemon_and_owned_reuse(self):
        tooling.nested_incus()
        self.assertIn(["/usr/bin/incus", "config", "set", "user.hacocoon.packer", tooling.NESTED_OWNER], self.calls)
        self.assertTrue(any("storage" in c and "create" in c for c in self.calls))
        self.responses["/1.0"]["config"] = {"user.hacocoon.packer": tooling.NESTED_OWNER}
        self.responses["/1.0/storage-pools?recursion=1"] = [{"name": "haco-packer", "driver": "dir", "config": {"user.hacocoon.owner": tooling.NESTED_OWNER}}]
        self.responses["/1.0/networks?recursion=1"] = [{"name": "haco-packer0", "type": "bridge", "managed": True, "config": {"user.hacocoon.owner": tooling.NESTED_OWNER, "ipv4.nat": "true", "ipv6.address": "none"}}]
        self.calls.clear()
        tooling.nested_incus()
        self.assertFalse(any("create" in c or "delete" in c for c in self.calls))

    def test_foreign_workloads_are_never_adopted(self):
        for path in ("/1.0/instances", "/1.0/images", "/1.0/storage-pools"):
            with self.subTest(path=path):
                self.responses[path] = ["foreign"]
                with self.assertRaises(ValueError):
                    tooling.nested_incus()
                self.responses[path] = []
        self.assertFalse(any("config" in c and "set" in c for c in self.calls))

    def test_foreign_profile_is_never_adopted(self):
        self.responses["/1.0/profiles?recursion=1"][0]["config"] = {"limits.cpu":"2"}
        with self.assertRaises(ValueError):
            tooling.nested_incus()
        self.assertFalse(any("config" in c and "set" in c for c in self.calls))

    def test_foreign_listener_owner_or_compression_is_refused(self):
        for config in ({"core.https_address": ":8443"}, {"user.hacocoon.packer": "foreign"}, {"images.compression_algorithm": "gzip"}):
            with self.subTest(config=config):
                self.responses["/1.0"]["config"] = config
                with self.assertRaises(ValueError):
                    tooling.nested_incus()
        self.assertFalse(any("config" in c and "set" in c for c in self.calls))

    def test_owned_network_configuration_drift_is_refused(self):
        self.responses["/1.0"]["config"] = {"user.hacocoon.packer": tooling.NESTED_OWNER}
        self.responses["/1.0/networks?recursion=1"] = [{"name": "haco-packer0", "type": "bridge", "managed": True, "config": {"user.hacocoon.owner": tooling.NESTED_OWNER, "ipv4.nat": "false", "ipv6.address": "none"}}]
        with self.assertRaises(ValueError):
            tooling.nested_incus()
        self.assertFalse(any("delete" in c for c in self.calls))

    def test_wrong_packer_cache_never_installs_binary(self):
        with mock.patch.object(tooling, "read_file", return_value=b"corrupt download"), mock.patch.object(tooling, "publish") as publish:
            with self.assertRaises(ValueError):
                tooling.packer_binary()
            publish.assert_not_called()

    def test_incompatible_incus_version_stops_before_adoption(self):
        tooling.subprocess.run.side_effect = subprocess.CalledProcessError(1, "verify-server")
        with self.assertRaises(subprocess.CalledProcessError):
            tooling.nested_incus()
        self.assertFalse(any("config" in c and "set" in c for c in self.calls))


if __name__ == "__main__":
    unittest.main()
