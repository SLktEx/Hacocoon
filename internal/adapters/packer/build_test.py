import base64
import importlib.util
import hashlib
import json
import os
from pathlib import Path
import stat
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("worker", Path(__file__).with_name("build.py"))
worker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(worker)


class WorkerTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        patch = mock.patch.object(worker, "ROOT", self.root)
        patch.start()
        self.addCleanup(patch.stop)
        patch = mock.patch.object(worker, "trusted_host")
        patch.start()
        self.addCleanup(patch.stop)
        patch = mock.patch.object(worker, "incus_plugin_bytes", return_value=b"verified plugin fixture")
        patch.start()
        self.addCleanup(patch.stop)
        self.build = worker.Build("a" * 32, "tools", 1 << 40)
        self.calls = []
        self.timeouts = []
        self.images = [{"fingerprint": "b" * 64, "type": "container", "public": False,
                        "architecture": "amd64", "properties": {worker.OWNER: "a" * 32}}]
        self.project_exists = True
        self.instances = []
        self.fail = None

        def run(*args, capture=False, timeout=120):
            if args[:3] == ("incus", "profile", "delete"):
                raise RuntimeError("Incus default profile cannot be deleted")
            self.calls.append(args)
            self.timeouts.append((args, timeout))
            if self.fail == self.build.value["stage"]:
                raise RuntimeError("private error")
            if args[:3] == ("incus", "image", "export"):
                (self.build.directory / "export" / "image.tar").write_bytes(b"native archive fixture")
            if args[:3] == ("incus", "image", "delete"):
                self.images = []
            if args[:3] == ("incus", "project", "delete"):
                self.project_exists = False

        def query(path):
            if path.startswith("/1.0/projects/"):
                return {"name": self.build.value["project"], "config": {worker.OWNER: "a" * 32}}
            if path.startswith("/1.0/images"):
                return self.images
            if path.startswith("/1.0/instances"):
                return self.instances
            if path.startswith("/1.0/projects?"):
                return [{"name": self.build.value["project"]}] if self.project_exists else []
            raise AssertionError(path)

        self.build.run = run
        self.build.query = query
        self.template = {"files": [{"path": "base.pkr.hcl", "data": base64.b64encode(b"source").decode()}]}

    def test_export_limit_retains_exact_identity(self):
        self.build.max_bytes = 4
        with self.assertRaises(ValueError):
            self.build.prepare(self.template)
        self.assertEqual(self.build.value["stage"], "export")
        self.assertEqual(self.build.value["fingerprint"], "b" * 64)
        self.assertTrue(self.project_exists)
        self.assertFalse(any(c[:3] == ("incus", "image", "delete") for c in self.calls))

    def test_export_and_exact_cleanup_before_import(self):
        self.build.prepare(self.template)
        self.assertIn(("incus", "profile", "set", "default", "security.idmap.size", "65536"), self.calls)
        for args, timeout in self.timeouts:
            if args[:3] == ("/usr/local/bin/packer", "plugins", "install"):
                self.assertEqual(timeout, 120)
            elif args[0] == "/usr/local/bin/packer" or args[:3] == ("incus", "image", "export"):
                self.assertIsNone(timeout, args)
        receipt = json.loads((self.build.directory / "receipt.json").read_text())
        self.assertEqual(receipt["state"], "artifact-ready")
        self.assertEqual(receipt["fingerprint"], "b" * 64)
        self.assertEqual(receipt["cleanup_images"], ["b" * 64])
        self.assertFalse((self.build.directory / "source").exists())
        self.assertEqual(sorted(p.name for p in self.build.directory.iterdir()), ["export", "receipt.json"])
        self.assertIn(("incus", "image", "delete", "b" * 64), self.calls)
        self.assertFalse(any("--force" in call for call in self.calls))

    def test_packer_stages_abort_before_publication(self):
        for stage in ("fmt", "init", "validate", "build"):
            with self.subTest(stage=stage):
                self.setUp()
                self.fail = stage
                with self.assertRaises(RuntimeError):
                    self.build.prepare(self.template)
                self.assertFalse(any(call[:3] == ("incus", "image", "export") for call in self.calls))
                self.assertFalse(any(call[:3] == ("incus", "image", "delete") for call in self.calls))

    def test_invalid_context_never_runs_packer(self):
        self.template["files"][0]["path"] = "../escape"
        with self.assertRaises(ValueError):
            self.build.prepare(self.template)
        self.assertEqual(self.calls, [])

    def test_missing_seed_retains_init_failure_before_remote_init_or_project(self):
        with mock.patch.object(worker, "incus_plugin_bytes", side_effect=FileNotFoundError):
            with self.assertRaisesRegex(ValueError, "complete normal haco setup"):
                self.build.prepare(self.template)
        self.assertEqual(self.calls, [("/usr/local/bin/packer", "fmt", ".")])
        self.assertEqual(self.build.value["stage"], "init")
        self.assertEqual(self.build.value["execution"]["exit_code"], -1)
        self.assertTrue((self.build.directory / "receipt.json").is_file())

    def test_local_install_does_not_rewrite_custom_plugin_or_version_requirement(self):
        template = b'packer { required_plugins { other = { source = "example.org/owner/custom", version = "= 9999.0.0" } } }'
        self.template["files"][0]["data"] = base64.b64encode(template).decode()
        original_run = self.build.run

        def run(*args, **kwargs):
            if args[:2] == ("/usr/local/bin/packer", "init"):
                self.assertEqual((self.build.directory / "source" / "base.pkr.hcl").read_bytes(), template)
                raise RuntimeError("unsatisfied original plugin requirement")
            return original_run(*args, **kwargs)

        self.build.run = run
        with self.assertRaisesRegex(RuntimeError, "unsatisfied original"):
            self.build.prepare(self.template)
        self.assertTrue(any(call[1:3] == ("plugins", "install") for call in self.calls))
        self.assertFalse(any(call[:3] == ("incus", "project", "create") for call in self.calls))

    def test_foreign_or_missing_output_never_exports(self):
        self.images[0]["properties"] = {}
        with self.assertRaises(ValueError):
            self.build.prepare(self.template)
        self.assertFalse(any(call[:3] == ("incus", "image", "export") for call in self.calls))
        self.assertTrue(self.project_exists)

    def test_plugin_cleanup_failure_retains_images(self):
        self.instances = [{"name": "exact-owned-instance"}]
        with self.assertRaises(ValueError):
            self.build.prepare(self.template)
        self.assertTrue(self.images)
        self.assertTrue(self.project_exists)
        self.assertEqual(self.build.value["stage"], "cleanup")

    def test_export_failure_retains_identity(self):
        self.fail = "export"
        with self.assertRaises(RuntimeError):
            self.build.prepare(self.template)
        self.assertEqual(self.build.value["fingerprint"], "b" * 64)
        self.assertTrue(self.images)


class PluginSeedTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.seed = self.root / "seed"
        self.seed.mkdir(mode=0o700)
        self.binary = self.seed / "packer-plugin-incus_v1.0.5_x5.0_linux_amd64"
        self.data = b"verified plugin fixture"
        self.binary.write_bytes(self.data)
        self.binary.chmod(0o500)
        self.foreign = False
        actual_open, actual_fstat = os.open, os.fstat

        def open_file(path, flags, *args, **kwargs):
            # Model the immutable system-root anchor with a private test root;
            # all descendant opens and no-follow flags use real filesystem IO.
            return actual_open(self.root if path == "/" else path, flags, *args, **kwargs)

        def owned_stat(fd):
            info = actual_fstat(fd)
            self.assertEqual(info.st_uid, os.geteuid())
            fields = {key: getattr(info, key) for key in (
                "st_mode", "st_nlink", "st_size", "st_dev", "st_ino", "st_mtime_ns", "st_ctime_ns")}
            foreign = self.foreign and stat.S_ISREG(info.st_mode)
            return SimpleNamespace(**fields, st_uid=123 if foreign else 0, st_gid=0)

        for owner, name, value in (
                (worker, "INCUS_PLUGIN_SEED", Path("/seed")),
                (worker, "INCUS_PLUGIN_BINARIES", {"amd64": (len(self.data), hashlib.sha256(self.data).hexdigest())}),
                (worker.platform, "machine", lambda: "x86_64"),
                (worker.os, "open", open_file), (worker.os, "fstat", owned_stat)):
            patch = mock.patch.object(owner, name, value)
            patch.start()
            self.addCleanup(patch.stop)

    def test_verified_seed_is_copied_for_each_independent_operation(self):
        self.assertEqual(worker.incus_plugin_bytes(), self.data)
        with mock.patch.object(worker, "ROOT", self.root):
            builds = [worker.Build(c * 32, "tools", 1 << 40) for c in ("a", "b")]
        for build in builds:
            build.directory.mkdir(mode=0o700)
            (build.directory / "tmp").mkdir(mode=0o700)
            build.run = mock.Mock()
            build.install_incus_plugin()
            private = build.directory / "tmp" / "incus-plugin"
            self.assertEqual(private.read_bytes(), self.data)
            self.assertNotEqual(private.stat().st_ino, self.binary.stat().st_ino)
            self.assertEqual(private.stat().st_nlink, 1)
            self.assertEqual(stat.S_IMODE(private.stat().st_mode), 0o700)
            build.run.assert_called_once_with("/usr/local/bin/packer", "plugins", "install", "--path",
                                              str(private), "github.com/bketelsen/incus")
            self.assertEqual(build.env["PACKER_PLUGIN_PATH"], str(build.directory / "plugins"))
            self.assertNotIn("GITHUB_TOKEN", build.env)
        self.assertNotEqual(builds[0].env["PACKER_PLUGIN_PATH"], builds[1].env["PACKER_PLUGIN_PATH"])
        (builds[0].directory / "tmp" / "incus-plugin").write_bytes(b"changed private copy")
        self.assertEqual(self.binary.read_bytes(), self.data)
        self.assertEqual((builds[1].directory / "tmp" / "incus-plugin").read_bytes(), self.data)

    def test_missing_corrupt_or_unsafe_seed_never_invokes_packer(self):
        variants = ("missing", "corrupt", "oversized", "symlink", "hardlink", "fifo", "mode", "foreign", "parent-link", "parent-writable")
        for index, kind in enumerate(variants):
            with self.subTest(kind=kind):
                self.foreign = kind == "foreign"
                self.binary.unlink()
                self.binary.write_bytes(self.data)
                self.binary.chmod(0o500)
                outside = self.root / ("outside-" + kind)
                if kind == "missing":
                    self.binary.unlink()
                elif kind == "corrupt":
                    self.binary.chmod(0o700)
                    self.binary.write_bytes(b"x" * len(self.data))
                    self.binary.chmod(0o500)
                elif kind == "oversized":
                    self.binary.chmod(0o700)
                    self.binary.write_bytes(self.data + b"x")
                    self.binary.chmod(0o500)
                elif kind in ("symlink", "hardlink", "fifo"):
                    outside.write_bytes(self.data)
                    outside.chmod(0o500)
                    self.binary.unlink()
                    if kind == "symlink":
                        self.binary.symlink_to(outside)
                    elif kind == "hardlink":
                        os.link(outside, self.binary)
                    else:
                        os.mkfifo(self.binary, 0o500)
                elif kind == "mode":
                    self.binary.chmod(0o700)
                elif kind == "parent-writable":
                    self.seed.chmod(0o720)
                elif kind == "parent-link":
                    self.seed.rename(outside)
                    self.seed.symlink_to(outside, target_is_directory=True)
                with mock.patch.object(worker, "ROOT", self.root):
                    build = worker.Build(f"{index:032x}", "tools", 1 << 40)
                build.directory.mkdir(mode=0o700)
                (build.directory / "tmp").mkdir(mode=0o700)
                build.run = mock.Mock()
                with self.assertRaisesRegex(ValueError, "Incus plugin seed"):
                    build.install_incus_plugin()
                build.run.assert_not_called()
                receipt = json.loads((build.directory / "receipt.json").read_text())
                self.assertEqual(receipt["execution"]["exit_code"], -1)
                self.assertNotIn(str(self.root), receipt["execution"]["stderr"])
                self.assertEqual("haco setup" in receipt["execution"]["stderr"], kind == "missing")
                self.assertFalse((build.directory / "tmp" / "incus-plugin").exists())
                if kind == "parent-link":
                    self.seed.unlink()
                    outside.rename(self.seed)
                self.seed.chmod(0o700)
                if kind == "missing":
                    self.binary.write_bytes(self.data)

    def test_existing_private_destination_is_never_followed_or_overwritten(self):
        with mock.patch.object(worker, "ROOT", self.root):
            build = worker.Build("c" * 32, "tools", 1 << 40)
        build.directory.mkdir(mode=0o700)
        (build.directory / "tmp").mkdir(mode=0o700)
        (build.directory / "tmp" / "incus-plugin").symlink_to(self.binary)
        build.run = mock.Mock()
        with self.assertRaises(FileExistsError):
            build.install_incus_plugin()
        build.run.assert_not_called()
        self.assertEqual(self.binary.read_bytes(), self.data)


if __name__ == "__main__":
    unittest.main()
