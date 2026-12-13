#!/usr/bin/env python3
from contextlib import contextmanager
import json
import os
from pathlib import Path
import tempfile
import subprocess
import sys
import unittest
from unittest.mock import patch
from ci_diagnostics import (PACKER_RECEIPT_READER, initial_image_result, inventory,
                            packer_projection, packer_result, parse_initial_image_projection, probe)
from ci_report import write_report


@contextmanager
def initial_receipt_fixture():
    previous = os.open(".", os.O_RDONLY | os.O_DIRECTORY)
    try:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            state = root / "haco-root"
            state.mkdir(mode=0o700)
            directory = state / "initial-image"
            directory.mkdir(mode=0o700)
            os.chdir(root)
            try:
                yield directory / "result.json"
            finally:
                os.fchdir(previous)
    finally:
        os.close(previous)


class DiagnosticsTests(unittest.TestCase):
    def test_report_is_confined_and_replaces_only_the_selected_entry(self):
        with tempfile.TemporaryDirectory() as tmp:
            workspace = Path(tmp) / "work"
            workspace.mkdir()
            outside = Path(tmp) / "retained"
            outside.write_text("kept")
            target = workspace / "report.json"
            os.link(outside, target)
            runner = {"GITHUB_ACTIONS": "true", "GITHUB_WORKSPACE": str(workspace), "RUNNER_TEMP": str(workspace)}
            with patch.dict(os.environ, runner):
                write_report(target, {"schema": 1})
                with self.assertRaises(ValueError):
                    write_report(workspace / ".." / "retained", {"schema": 2})
                with self.assertRaises(TypeError):
                    write_report(target, {"bad": object()})
            self.assertEqual(json.loads(target.read_text()), {"schema": 1})
            self.assertEqual(outside.read_text(), "kept")
            self.assertEqual(list(workspace.iterdir()), [target])

    def test_command_failures_remain_unavailable_or_timed_out(self):
        for error, state in ((OSError("private"), "unavailable"),
                             (subprocess.TimeoutExpired(["fixture"], 10), "timeout")):
            with self.subTest(error=type(error).__name__):
                with patch("subprocess.run", side_effect=error):
                    self.assertEqual(probe([]), {"state": state})
                    self.assertEqual(inventory([], ["name"]), {"state": "unavailable"})

    def test_probe_preserves_status_with_invalid_subprocess_bytes(self):
        for stdout, expected in ((b"version 1.2\n", "version 1.2"), (b"\xff", "omitted")):
            with self.subTest(stdout=stdout):
                command = [sys.executable, "-I", "-S", "-c",
                           f"import os; os.write(1, {stdout!r}); os.write(2, b'private\\xff'); raise SystemExit(7)"]
                with patch("threading.excepthook") as thread_error:
                    self.assertEqual(probe(command), {"exit_code": 7, "value": expected})
                thread_error.assert_not_called()

    def test_inventory_ignores_invalid_stderr_but_rejects_invalid_json(self):
        for stdout, status, expected in (
            (b'[{"name":"haco-ci","status":"Running"}]', 0,
             {"state": "observed", "objects": [{"name": "haco-ci", "status": "Running"}]}),
            (b"\xff", 0, {"state": "unavailable"}),
            (b'[{"name":"haco-\xff","status":"Running"}]', 0, {"state": "unavailable"}),
            (b'[{"name":"haco-ci","description":"private\xff"}]', 0, {"state": "unavailable"}),
            (b"[]", 7, {"state": "unavailable", "exit_code": 7}),
        ):
            with self.subTest(stdout=stdout):
                command = [sys.executable, "-I", "-S", "-c",
                           f"import os; os.write(1, {stdout!r}); os.write(2, b'private\\xff'); raise SystemExit({status})"]
                with patch("threading.excepthook") as thread_error:
                    self.assertEqual(inventory(command, ["name", "status"]), expected)
                thread_error.assert_not_called()

    def test_only_state_is_retained(self):
        raw = json.dumps([{"name": "haco-ci", "status": "Running", "config": {"password": "secret"},
                           "devices": {"private": "secret"}, "description": "secret"}])
        with patch("subprocess.run", return_value=subprocess.CompletedProcess([], 0, raw.encode("utf-8"), b"Authorization: secret")):
            result = inventory(["incus"], ["name", "status"])
        self.assertEqual(result, {"state": "observed", "objects": [{"name": "haco-ci", "status": "Running"}]})

    def test_invalid_or_failed_inventory_is_not_empty_success(self):
        for code, raw in ((1, "[]"), (-9, "[]"), (0, "not-json"), (0, "{}"), (0, '"secret"')):
            with patch("subprocess.run", return_value=subprocess.CompletedProcess([], code, raw.encode("utf-8"), b"secret")):
                self.assertNotEqual(inventory([], ["name"])["state"], "observed")

    def test_version_probe_omits_unexpected_output(self):
        with patch("subprocess.run", return_value=subprocess.CompletedProcess([], 1, b"Authorization: Bearer secret\nextra", b"private")):
            self.assertEqual(probe([]), {"exit_code": 1, "value": "omitted"})


@unittest.skipUnless(os.name == "posix", "the ordinary Incus journey runs on Linux")
class InitialImageDiagnosticsTests(unittest.TestCase):
    def record(self, path, value):
        path.write_text(json.dumps(value), encoding="utf-8")
        path.chmod(0o600)

    def diagnostic(self):
        return {"phase": "result", "reason": "nonzero", "exit_code": 7,
                "stdout_bytes": 123, "stderr_bytes": 456,
                "stdout_truncated": False, "stderr_truncated": True,
                "build_stage": "build", "build_state": "recovery-required"}

    def test_arbitrary_cli_paths_are_rejected_before_reading(self):
        helper = Path(__file__).with_name("ci_diagnostics.py").resolve()
        with initial_receipt_fixture() as path:
            self.record(path, {"state": "failed"})
            for value in (str(path), "../result.json", "/etc/shadow", "", "installed/../incus-fixture"):
                with self.subTest(value=value), patch("ci_diagnostics.os.open") as opened:
                    self.assertEqual(initial_image_result(value)["state"], "invalid")
                    opened.assert_not_called()
                completed = subprocess.run([sys.executable, str(helper), "--initial-image-result", value],
                                           capture_output=True, text=True, timeout=5)
                self.assertEqual(completed.returncode, 2)
                self.assertEqual(completed.stdout, "")
                self.assertNotIn('"receipt_state"', completed.stderr)
            self.assertEqual(json.loads(path.read_text()), {"state": "failed"})

    def test_fixed_installed_location_uses_only_literal_components(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            directory = root / "var" / "lib" / "hacocoon" / "initial-image"
            directory.mkdir(mode=0o700, parents=True)
            self.record(directory / "result.json", {"state": "succeeded"})
            opened = []
            original_open = os.open
            def open_installed(name, flags, **kwargs):
                opened.append(name)
                return original_open(root if name == "/" else name, flags, **kwargs)
            with patch("ci_diagnostics.os.open", side_effect=open_installed):
                self.assertEqual(initial_image_result("installed")["receipt_state"], "succeeded")
            self.assertEqual(opened, ["/", "var", "lib", "hacocoon", "initial-image", "result.json"])

    def test_directory_links_permissions_and_foreign_owners_are_refused(self):
        for component in ("haco-root", "initial-image"):
            with self.subTest(component=component), initial_receipt_fixture() as path:
                self.record(path, {"state": "failed"})
                directory = path.parent.parent if component == "haco-root" else path.parent
                retained = directory.with_name(component + "-retained")
                directory.rename(retained)
                directory.symlink_to(retained, target_is_directory=True)
                self.assertEqual(initial_image_result("incus-fixture")["state"], "unavailable")
        for level, mode in ((2, 0o755), (1, 0o777), (0, 0o755)):
            with self.subTest(level=level, mode=mode), initial_receipt_fixture() as path:
                self.record(path, {"state": "failed"})
                directory = path.parents[level]
                directory.chmod(mode)
                self.assertEqual(initial_image_result("incus-fixture")["state"], "invalid")
        with initial_receipt_fixture() as path:
            self.record(path, {"state": "failed"})
            owner = os.geteuid()
            with patch("ci_diagnostics.os.geteuid", return_value=owner + 1):
                self.assertEqual(initial_image_result("incus-fixture")["state"], "invalid")

    def test_parent_replacement_cannot_redirect_the_opened_receipt(self):
        with initial_receipt_fixture() as path:
            self.record(path, {"state": "failed"})
            outside = path.parents[2] / "outside"
            outside.mkdir(mode=0o700)
            self.record(outside / "result.json", {"state": "succeeded"})
            original_open = os.open
            def replace_parent(name, flags, **kwargs):
                if name == "result.json":
                    self.assertIn("dir_fd", kwargs)
                    path.parent.rename(path.parent.with_name("retained"))
                    path.parent.symlink_to(outside, target_is_directory=True)
                return original_open(name, flags, **kwargs)
            with patch("ci_diagnostics.os.open", side_effect=replace_parent):
                self.assertEqual(initial_image_result("incus-fixture")["receipt_state"], "failed")
            self.assertEqual(json.loads((outside / "result.json").read_text()), {"state": "succeeded"})

    def test_only_validated_fields_leave_the_private_receipt(self):
        with initial_receipt_fixture() as path:
            diagnostic = self.diagnostic()
            self.record(path, {"state": "failed", "stage": "build",
                               "builder": "haco-packer-" + "a" * 32, "diagnostic": diagnostic,
                               "instance": "private-identity", "base": {"name": "private-name"},
                               "execution": {"stdout": "Authorization: private", "stderr": "private-output"}})
            expected = {"operation": "initial_image_receipt", "state": "observed", "receipt_state": "failed",
                        "build_stage": "build", "builder_present": True, "diagnostic": diagnostic}
            self.assertEqual(initial_image_result("incus-fixture"), expected)
            completed = subprocess.run([sys.executable, str(Path(__file__).with_name("ci_diagnostics.py")),
                                        "--initial-image-result", "incus-fixture"], capture_output=True, text=True, timeout=5)
            self.assertEqual(completed.returncode, 0)
            self.assertEqual(completed.stdout, "")
            self.assertEqual(json.loads(completed.stderr), expected)
            self.assertNotIn("private", completed.stderr)

    def test_absent_diagnostics_are_distinct_from_invalid_receipts(self):
        with initial_receipt_fixture() as path:
            self.assertEqual(initial_image_result("incus-fixture")["state"], "missing")
            self.record(path, {"state": "running"})
            result = initial_image_result("incus-fixture")
            self.assertEqual(result["state"], "observed")
            self.assertEqual(result["receipt_state"], "running")
            self.assertNotIn("diagnostic", result)
            for raw in (b'null', b'[]', b'{"state":"failed","state":"running"}',
                        b'{"state":"failed","private":"\xff"}', b' ' * ((64 << 10) + 1)):
                with self.subTest(raw_prefix=raw[:20]):
                    path.write_bytes(raw)
                    self.assertEqual(initial_image_result("incus-fixture")["state"], "invalid")

    def test_malformed_diagnostic_fields_are_not_public_strings(self):
        with initial_receipt_fixture() as path:
            for key, value in (("phase", "private-output"), ("reason", "private-output"),
                               ("exit_code", True), ("exit_code", -2), ("exit_code", 256),
                               ("stdout_bytes", -1), ("stderr_bytes", 1 << 63),
                               ("stdout_bytes", 1.0), ("stderr_truncated", 1),
                               ("build_stage", "private-output"), ("build_state", "private-output"),
                               ("stdout", "private-output")):
                with self.subTest(key=key, value=value):
                    diagnostic = self.diagnostic()
                    diagnostic[key] = value
                    self.record(path, {"state": "failed", "diagnostic": diagnostic})
                    result = initial_image_result("incus-fixture")
                    self.assertEqual(result, {"operation": "initial_image_receipt", "state": "invalid"})
            for value in ({"state": "private-output"}, {"state": "failed", "stage": ["private"]},
                          {"state": "failed", "builder": "../../private"}):
                self.record(path, value)
                self.assertEqual(initial_image_result("incus-fixture")["state"], "invalid")

    def test_links_nonregular_files_and_public_modes_are_not_read(self):
        with initial_receipt_fixture() as path:
            retained = path.parent / "retained"
            self.record(retained, {"state": "failed"})
            path.symlink_to(retained)
            self.assertEqual(initial_image_result("incus-fixture")["state"], "unavailable")
            path.unlink()
            os.link(retained, path)
            self.assertEqual(initial_image_result("incus-fixture")["state"], "invalid")
            path.unlink()
            os.mkfifo(path, 0o600)
            self.assertEqual(initial_image_result("incus-fixture")["state"], "invalid")
            path.unlink()
            self.record(path, {"state": "failed"})
            path.chmod(0o644)
            self.assertEqual(initial_image_result("incus-fixture")["state"], "invalid")
            self.assertEqual(json.loads(retained.read_text()), {"state": "failed"})

    def test_existing_setup_wrapper_preserves_exit_and_never_retries(self):
        repository = Path(__file__).resolve().parent.parent
        source = (repository / "test/e2e/incus.sh").read_text()
        body = source.split("run_host_setup() {\n", 1)[1].split("\n}\n", 1)[0]
        definition = "run_host_setup() {\n" + body + "\n}\n"
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            commands = root / "commands"
            commands.mkdir()
            haco = root / "fake haco"
            haco.write_text('#!/bin/sh\n[ "$1" = setup ] || exit 99\nprintf "setup\\n" >> "$HACO_TEST_CALLS"\nexit "$HACO_TEST_EXIT"\n')
            haco.chmod(0o700)
            python = commands / "python3"
            python.write_text('#!/bin/sh\nprintf "diagnostic\\n" >> "$HACO_TEST_CALLS"\nexit "$HACO_TEST_DIAGNOSTIC_EXIT"\n')
            python.chmod(0o700)
            calls = root / "calls"
            for setup_exit, diagnostic_exit in ((0, 0), (7, 0), (7, 2)):
                with self.subTest(setup_exit=setup_exit, diagnostic_exit=diagnostic_exit):
                    calls.write_text("")
                    environment = dict(os.environ, PATH=str(commands) + os.pathsep + os.environ["PATH"],
                                       HACO_TEST_CLI=str(haco), HACO_ROOT=str(root / "private"),
                                       HACO_TEST_ROOT=str(root), HACO_TEST_CALLS=str(calls), HACO_TEST_EXIT=str(setup_exit),
                                       HACO_TEST_DIAGNOSTIC_EXIT=str(diagnostic_exit))
                    completed = subprocess.run(["bash", "-eu", "-c", 'haco="$HACO_TEST_CLI"\nroot="$HACO_TEST_ROOT"\n' + definition + "run_host_setup"],
                                               cwd=repository, env=environment, capture_output=True, text=True, timeout=5)
                    self.assertEqual(completed.returncode, setup_exit)
                    self.assertEqual(calls.read_text().splitlines(), ["setup"] + (["diagnostic"] if setup_exit else []))
                    self.assertEqual(completed.stdout, "")
                    if diagnostic_exit:
                        self.assertEqual(json.loads(completed.stderr)["state"], "unavailable")


@unittest.skipUnless(os.name == "posix", "private receipts are read on Linux")
class PackerDiagnosticsTests(unittest.TestCase):
    identity = "a" * 32
    operation = "b" * 32
    instance = "12345678-1234-1234-1234-123456789abc"
    base = "ubuntu-26.04-ssh-" + operation

    def setUp(self):
        namespace = {"__name__": "receipt_test"}
        exec(PACKER_RECEIPT_READER, namespace)
        self.reader = namespace["observe"]

    def record(self):
        return {"id": self.identity, "base_name": self.base, "state": "recovery-required", "stage": "import",
                "import_step": "request", "import_error": "unsupported",
                "import_result": {"base": {"name": self.base}, "state": "failed", "builder": "build-" + self.identity},
                "execution": {"stdout": "private output", "stderr": "Authorization: private"}}

    def initial(self):
        return {"state": "failed", "stage": "import", "builder": "haco-packer-" + self.identity,
                "instance": self.instance, "operation": self.operation, "base": {"name": self.base}}

    def write(self, path, value):
        path.write_text(json.dumps(value), encoding="utf-8")
        path.chmod(0o600)

    def test_guest_reader_projects_only_known_fields_and_optional_import_result(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / self.identity
            directory.mkdir(mode=0o700)
            path = directory / "receipt.json"
            value = self.record()
            self.write(path, value)
            result = self.reader(tmp, self.identity, self.base)
            self.assertEqual(result, {"state": "observed", "receipt_state": "recovery-required", "build_stage": "import",
                                      "import_step": "request", "import_error": "unsupported", "import_result_state": "failed",
                                      "revision_present": False, "builder_present": True})
            self.assertNotIn("private", json.dumps(result))
            self.assertNotIn(self.identity, json.dumps(result))
            value.pop("import_result")
            value.pop("import_step")
            value.pop("import_error")
            value["state"] = "artifact-ready"
            self.write(path, value)
            self.assertEqual(self.reader(tmp, self.identity, self.base),
                             {"state": "observed", "receipt_state": "artifact-ready", "build_stage": "import"})

    def test_failed_init_reader_classifies_only_specific_complete_messages(self):
        cases = (
            ("Plugin host rate limited the plugin getter", "plugin-rate-limit"),
            ("no matching version found in releases", "plugin-version-unavailable"),
            ("no release version found for constraints", "plugin-version-unavailable"),
            ("no matching version found in releases; no release version found for constraints", "plugin-version-unavailable"),
            ("Plugin host rate limited the plugin getter; no matching version found in releases", "unclassified"),
            ("HTTP 403 Forbidden", "unclassified"),
            ("private unknown error", "unclassified"),
        )
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / self.identity
            directory.mkdir(mode=0o700)
            path = directory / "receipt.json"
            for message, expected in cases:
                with self.subTest(message=message):
                    value = {"id": self.identity, "base_name": self.base, "state": "failed", "stage": "init",
                             "execution": {"exit_code": 1, "stdout": "private-output", "stderr": message + " secret-token\x1b[2J https://private.invalid/key",
                                           "stdout_truncated": False, "stderr_truncated": False}}
                    self.write(path, value)
                    before = path.read_bytes()
                    result = self.reader(tmp, self.identity, self.base)
                    self.assertEqual(result, {"state": "observed", "receipt_state": "failed", "build_stage": "init", "init_error": expected})
                    self.assertEqual(path.read_bytes(), before)
                    self.assertNotIn("private", json.dumps(result))
                    self.assertNotIn(self.identity, json.dumps(result))

    def test_failed_init_missing_malformed_truncated_and_oversized_output_stays_unclassified(self):
        execution = {"exit_code": 1, "stdout": "", "stderr": "Plugin host rate limited the plugin getter",
                     "stdout_truncated": False, "stderr_truncated": False}
        malformed = [None, [], "private", {}, dict(execution, private="secret")]
        malformed.extend({key: value for key, value in execution.items() if key != missing} for missing in execution)
        malformed.extend(dict(execution, **{key: bad}) for key, bad in (
            ("exit_code", -1), ("exit_code", 0), ("exit_code", 256), ("exit_code", True),
            ("stdout", []), ("stderr", None), ("stdout", "\ud800"),
            ("stdout", "x" * 16385), ("stderr", "あ" * 5462),
            ("stdout_truncated", True), ("stderr_truncated", True),
            ("stdout_truncated", 0), ("stderr_truncated", None),
        ))
        malformed.append(dict(execution, stdout="Plugin host rate limited", stderr=" the plugin getter"))
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / self.identity
            directory.mkdir(mode=0o700)
            path = directory / "receipt.json"
            for index, candidate in enumerate(malformed):
                with self.subTest(index=index):
                    value = {"id": self.identity, "base_name": self.base, "state": "failed", "stage": "init"}
                    if candidate is not None:
                        value["execution"] = candidate
                    self.write(path, value)
                    self.assertEqual(self.reader(tmp, self.identity, self.base),
                                     {"state": "observed", "receipt_state": "failed", "build_stage": "init", "init_error": "unclassified"})
            value["execution"] = dict(execution, stdout="x" * 16384)
            self.write(path, value)
            self.assertEqual(self.reader(tmp, self.identity, self.base)["init_error"], "plugin-rate-limit")

    def test_init_classification_is_not_emitted_for_other_states_or_stages(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / self.identity
            directory.mkdir(mode=0o700)
            path = directory / "receipt.json"
            for state, stage in (("preparing", "init"), ("recovery-required", "init"),
                                 ("failed", "fmt"), ("failed", "build"), ("imported", "import")):
                with self.subTest(state=state, stage=stage):
                    self.write(path, {"id": self.identity, "base_name": self.base, "state": state, "stage": stage,
                                      "execution": {"stderr": "Plugin host rate limited the plugin getter"},
                                      "init_error": "private-untrusted-field"})
                    self.assertEqual(self.reader(tmp, self.identity, self.base),
                                     {"state": "observed", "receipt_state": state, "build_stage": stage})

    def test_init_error_is_revalidated_at_both_receiving_boundaries(self):
        fixed = {"state": "observed", "receipt_state": "failed", "build_stage": "init"}
        outer = {"operation": "initial_image_receipt", "state": "observed", "receipt_state": "failed",
                 "build_stage": "init", "builder_present": True}
        for category in ("plugin-rate-limit", "plugin-version-unavailable", "unclassified"):
            projected = dict(fixed, init_error=category)
            self.assertEqual(packer_projection(projected), projected)
            document = dict(outer, packer=projected)
            self.assertEqual(parse_initial_image_projection(json.dumps(document).encode()), document)
        for key, bad in (("init_error", "private"), ("init_error", ["private"]), ("init_error", None),
                         ("init_error", True), ("build_stage", "build"), ("receipt_state", "preparing"),
                         ("execution", {"stderr": "secret"})):
            with self.subTest(key=key):
                projected = dict(fixed, init_error="plugin-rate-limit")
                projected[key] = bad
                self.assertEqual(packer_projection(projected), {"state": "invalid"})
                result = parse_initial_image_projection(json.dumps(dict(outer, packer=projected)).encode())
                self.assertEqual(result, dict(outer, packer={"state": "invalid"}))
                self.assertNotIn("private", json.dumps(result))

    def test_guest_reader_rejects_foreign_identity_and_hostile_receipt_fields(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / self.identity
            directory.mkdir(mode=0o700)
            path = directory / "receipt.json"
            for key, bad in (("id", "c" * 32), ("base_name", "foreign"), ("stage", ["private"]),
                             ("state", "private"), ("import_error", "private"), ("import_step", "private"),
                             ("import_result", {"state": "private"}),
                             ("import_result", {"state": "ready", "base": {"name": "foreign"}}),
                             ("import_result", {"state": "ready", "base": {"revision": "private"}}),
                             ("import_result", {"state": "failed", "builder": "build-" + "c" * 32})):
                with self.subTest(key=key, bad=bad):
                    value = self.record()
                    value[key] = bad
                    self.write(path, value)
                    self.assertEqual(self.reader(tmp, self.identity, self.base), {"state": "invalid"})
            for raw in (b"[", b"\xff", b'{"id":"a","id":"b"}', b" " * 262145):
                path.write_bytes(raw)
                self.assertEqual(self.reader(tmp, self.identity, self.base), {"state": "invalid"})
            self.assertEqual(self.reader(tmp, "../private", self.base), {"state": "invalid"})

    def test_guest_reader_does_not_follow_links_or_read_nonprivate_entries(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            directory = root / self.identity
            directory.mkdir(mode=0o700)
            path = directory / "receipt.json"
            retained = root / "retained"
            self.write(retained, self.record())
            expected = retained.read_bytes()
            for kind in ("symlink", "hardlink", "fifo", "public", "directory"):
                with self.subTest(kind=kind):
                    if kind == "symlink":
                        path.symlink_to(retained)
                    elif kind == "hardlink":
                        os.link(retained, path)
                    elif kind == "fifo":
                        os.mkfifo(path, 0o600)
                    else:
                        self.write(path, self.record())
                        (path if kind == "public" else directory).chmod(0o755)
                    self.assertNotEqual(self.reader(tmp, self.identity, self.base)["state"], "observed")
                    path.unlink()
                    directory.chmod(0o700)
            self.write(path, self.record())
            with patch("os.geteuid", return_value=os.geteuid() + 1):
                self.assertEqual(self.reader(tmp, self.identity, self.base), {"state": "invalid"})
            root.chmod(0o777)
            self.assertEqual(self.reader(tmp, self.identity, self.base), {"state": "invalid"})
            root.chmod(0o700)
            path.unlink()
            directory.rmdir()
            directory.symlink_to(root, target_is_directory=True)
            self.assertNotEqual(self.reader(tmp, self.identity, self.base)["state"], "observed")
            self.assertEqual(retained.read_bytes(), expected)

    def test_outer_observation_requires_same_owned_host_and_exact_builder(self):
        projected = {"state": "observed", "receipt_state": "artifact-ready", "build_stage": "import"}
        for mode, state, expected_calls in (("same", "observed", 5), ("previous-prefix", "observed", 5),
                                             ("foreign", "ownership_unconfirmed", 2),
                                             ("changed", "ownership_unconfirmed", 5), ("private", "invalid", 5),
                                             ("oversized", "invalid", 3), ("failed", "invalid", 3)):
            calls = []
            value = self.initial()
            if mode == "previous-prefix":
                value["base"]["name"] = "ubuntu-26.04-openssh-" + self.operation
            def run(args, *, stdout, stderr, timeout):
                calls.append(args)
                self.assertEqual(timeout, 10)
                self.assertEqual(stderr, subprocess.DEVNULL)
                if args[1] == "exec":
                    self.assertEqual(args[2:9], ["haco-host", "--project", "hacocoon", "--", "/usr/bin/python3", "-I", "-c"])
                    self.assertEqual(args[9:], [PACKER_RECEIPT_READER, self.identity, value["base"]["name"]])
                    payload = dict(projected, private="private") if mode == "private" else projected
                    stdout.write(b" " * 4097 if mode == "oversized" else json.dumps(payload).encode())
                    return subprocess.CompletedProcess(args, 1 if mode == "failed" else 0)
                self.assertEqual(args[:4], ["incus", "config", "get", "haco-host"])
                if args[4] == "user.hacocoon.role":
                    stdout.write(b"trusted-host")
                else:
                    current = self.instance if mode != "foreign" and not (mode == "changed" and len(calls) == 5) else "foreign"
                    stdout.write(current.encode())
                return subprocess.CompletedProcess(args, 0)
            with self.subTest(mode=mode), patch("subprocess.run", side_effect=run):
                result = packer_result(value)
                self.assertEqual(result["state"], state)
                self.assertEqual(len(calls), expected_calls)
                self.assertNotIn("private", json.dumps(result))
        for key, bad in (("builder", ""), ("builder", "build-" + self.identity), ("instance", "../private"),
                         ("operation", "../private"), ("base", {"name": "foreign"}),
                         ("base", {"name": "ubuntu-26.04-ssh-" + "c" * 32}),
                         ("base", {"name": "foreign-" + self.operation})):
            value = self.initial()
            value[key] = bad
            with patch("subprocess.run") as run:
                self.assertNotEqual(packer_result(value)["state"], "observed")
                run.assert_not_called()
        for error in (OSError("private"), subprocess.TimeoutExpired(["incus"], 10)):
            with patch("subprocess.run", side_effect=error):
                self.assertEqual(packer_result(self.initial()), {"state": "unavailable"})

    def test_invalid_initial_record_never_enters_host_and_stdin_entry_needs_no_checkout(self):
        with initial_receipt_fixture() as path:
            self.write(path, dict(self.initial(), diagnostic={"reason": "private"}))
            with patch("subprocess.run") as run:
                self.assertEqual(initial_image_result("incus-fixture", include_packer=True)["state"], "invalid")
                run.assert_not_called()
            path.unlink()
            source = Path(__file__).with_name("ci_diagnostics.py").read_bytes()
            completed = subprocess.run([sys.executable, "-I", "-", "--initial-image-result", "incus-fixture", "--packer-result"],
                                       input=source, capture_output=True, timeout=5)
            self.assertEqual(completed.returncode, 0)
            self.assertEqual(completed.stdout, b"")
            self.assertEqual(json.loads(completed.stderr)["state"], "missing")

    def test_return_transport_revalidates_fixed_projection(self):
        fixed = {"operation": "initial_image_receipt", "state": "observed", "receipt_state": "failed",
                 "build_stage": "import", "builder_present": True, "packer": {"state": "unavailable"}}
        self.assertEqual(parse_initial_image_projection(json.dumps(fixed).encode()), fixed)
        for raw in (b"private text", b"\xff", b" " * 8193, b'{"state":"missing","state":"failed"}',
                    json.dumps(dict(fixed, private="secret")).encode(),
                    json.dumps(dict(fixed, builder_present=1)).encode(),
                    json.dumps(dict(fixed, receipt_state=["private"])).encode()):
            self.assertEqual(parse_initial_image_projection(raw), {"operation": "initial_image_receipt", "state": "invalid"})
        malformed = dict(fixed, packer={"state": "observed", "receipt_state": "failed", "build_stage": "import", "private": "secret"})
        result = parse_initial_image_projection(json.dumps(malformed).encode())
        self.assertEqual(result["packer"], {"state": "invalid"})
        self.assertNotIn("secret", json.dumps(result))


if __name__ == "__main__":
    unittest.main()
