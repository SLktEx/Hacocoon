#!/usr/bin/env python3
import json
import os
from pathlib import Path
import tempfile
import subprocess
import sys
import unittest
from unittest.mock import patch
from ci_diagnostics import initial_image_result, inventory, probe
from ci_report import write_report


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

    def test_only_validated_fields_leave_the_private_receipt(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "result.json"
            diagnostic = self.diagnostic()
            self.record(path, {"state": "failed", "stage": "build",
                               "builder": "haco-packer-" + "a" * 32, "diagnostic": diagnostic,
                               "instance": "private-identity", "base": {"name": "private-name"},
                               "execution": {"stdout": "Authorization: private", "stderr": "private-output"}})
            expected = {"operation": "initial_image_receipt", "state": "observed", "receipt_state": "failed",
                        "build_stage": "build", "builder_present": True, "diagnostic": diagnostic}
            self.assertEqual(initial_image_result(path), expected)
            completed = subprocess.run([sys.executable, str(Path(__file__).with_name("ci_diagnostics.py")),
                                        "--initial-image-result", str(path)], capture_output=True, text=True, timeout=5)
            self.assertEqual(completed.returncode, 0)
            self.assertEqual(completed.stdout, "")
            self.assertEqual(json.loads(completed.stderr), expected)
            self.assertNotIn("private", completed.stderr)

    def test_absent_diagnostics_are_distinct_from_invalid_receipts(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "result.json"
            self.assertEqual(initial_image_result(path)["state"], "missing")
            self.record(path, {"state": "running"})
            result = initial_image_result(path)
            self.assertEqual(result["state"], "observed")
            self.assertEqual(result["receipt_state"], "running")
            self.assertNotIn("diagnostic", result)
            for raw in (b'null', b'[]', b'{"state":"failed","state":"running"}',
                        b'{"state":"failed","private":"\xff"}', b' ' * ((64 << 10) + 1)):
                with self.subTest(raw_prefix=raw[:20]):
                    path.write_bytes(raw)
                    self.assertEqual(initial_image_result(path)["state"], "invalid")

    def test_malformed_diagnostic_fields_are_not_public_strings(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "result.json"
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
                    result = initial_image_result(path)
                    self.assertEqual(result, {"operation": "initial_image_receipt", "state": "invalid"})
            for value in ({"state": "private-output"}, {"state": "failed", "stage": ["private"]},
                          {"state": "failed", "builder": "../../private"}):
                self.record(path, value)
                self.assertEqual(initial_image_result(path)["state"], "invalid")

    def test_links_nonregular_files_and_public_modes_are_not_read(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            retained = root / "retained"
            self.record(retained, {"state": "failed"})
            path = root / "result.json"
            path.symlink_to(retained)
            self.assertEqual(initial_image_result(path)["state"], "unavailable")
            path.unlink()
            os.link(retained, path)
            self.assertEqual(initial_image_result(path)["state"], "invalid")
            path.unlink()
            os.mkfifo(path, 0o600)
            self.assertEqual(initial_image_result(path)["state"], "invalid")
            path.unlink()
            self.record(path, {"state": "failed"})
            path.chmod(0o644)
            self.assertEqual(initial_image_result(path)["state"], "invalid")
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
                                       HACO_TEST_CALLS=str(calls), HACO_TEST_EXIT=str(setup_exit),
                                       HACO_TEST_DIAGNOSTIC_EXIT=str(diagnostic_exit))
                    completed = subprocess.run(["bash", "-eu", "-c", 'haco="$HACO_TEST_CLI"\n' + definition + "run_host_setup"],
                                               cwd=repository, env=environment, capture_output=True, text=True, timeout=5)
                    self.assertEqual(completed.returncode, setup_exit)
                    self.assertEqual(calls.read_text().splitlines(), ["setup"] + (["diagnostic"] if setup_exit else []))
                    self.assertEqual(completed.stdout, "")
                    if diagnostic_exit:
                        self.assertEqual(json.loads(completed.stderr)["state"], "unavailable")


if __name__ == "__main__":
    unittest.main()
