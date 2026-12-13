"""Fail-closed observation checks for the native concurrency fixture."""

import copy
import json
import subprocess
import sys
import time
import unittest

from environment_exec_cancel import cleanup_process
from environment_exec_parallel import read_receipt, read_rows, require_distinct_owners, stop_children


class ParallelObservationTests(unittest.TestCase):
    def read(self, data, expected=b"PARALLEL-READY owned\n"):
        # Real pipes exercise bounded reads, EOF and malicious guest output.
        process = subprocess.Popen(
            [sys.executable, "-c", "import os,sys; os.write(1,bytes.fromhex(sys.argv[1]))", data.hex()],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0,
        )
        try:
            read_receipt(process, expected, time.monotonic() + 5)
        finally:
            cleanup_process(process, sys.exc_info()[1])

    def test_exact_receipt(self):
        self.read(b"PARALLEL-READY owned\n")

    def test_all_owned_children_reaped_and_pipes_closed(self):
        processes = []
        try:
            for index in range(2):
                process = subprocess.Popen(
                    [sys.executable, "-c", "import time; time.sleep(60)"],
                    stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0,
                )
                processes.append((process, str(index)))
            stop_children(processes)
            for process, _ in processes:
                self.assertIsNotNone(process.returncode)
                self.assertTrue(process.stdin.closed)
                self.assertTrue(process.stdout.closed)
        finally:
            for process, _ in processes:
                if process.poll() is None:
                    process.kill()
                    process.wait(timeout=5)
                process.stdin.close()
                process.stdout.close()

    def test_wrong_owner_empty_eof_and_excess_output_rejected_without_echo(self):
        for data in (b"PARALLEL-READY other-secret\n", b"", b"PARALLEL-READY owned", b"secret" * 30):
            with self.subTest(length=len(data)):
                with self.assertRaises(RuntimeError) as raised:
                    self.read(data)
                self.assertNotIn("secret", str(raised.exception))

    def test_inventory_rejects_duplicate_or_invalid_names(self):
        for values in ([{"name": "same"}, {"name": "same"}], [{"name": 1}], [None], {}):
            with self.subTest(values=values):
                with self.assertRaises(RuntimeError):
                    read_rows(lambda *args, **kwargs: json.dumps(values))

    def test_separate_inventory_is_retained(self):
        source = [{"name": "a", "runtime_ref": "one"}, {"name": "b", "runtime_ref": "two"}]
        self.assertEqual(read_rows(lambda *args, **kwargs: json.dumps(source)),
                         {"a": source[0], "b": source[1]})

    def test_duplicate_or_missing_workspace_runtime_ownership_rejected(self):
        original = {
            "a": {"name": "a", "created_at": "time-a", "runtime_ref": "runtime-a",
                  "workspace": {"id": "work-a", "path": "managed:work-a"}},
            "b": {"name": "b", "created_at": "time-b", "runtime_ref": "runtime-b",
                  "workspace": {"id": "work-b", "path": "managed:work-b"}},
        }
        require_distinct_owners(original)
        for field in ("id", "path"):
            changed = copy.deepcopy(original)
            changed["b"]["workspace"][field] = changed["a"]["workspace"][field]
            with self.assertRaises(RuntimeError):
                require_distinct_owners(changed)
        for field in ("name", "created_at", "runtime_ref", "workspace"):
            changed = copy.deepcopy(original)
            changed["b"].pop(field)
            with self.assertRaises(RuntimeError):
                require_distinct_owners(changed)
        changed = copy.deepcopy(original)
        changed["b"]["runtime_ref"] = changed["a"]["runtime_ref"]
        with self.assertRaises(RuntimeError):
            require_distinct_owners(changed)
        changed["b"] = None
        with self.assertRaises(RuntimeError):
            require_distinct_owners(changed)


if __name__ == "__main__":
    unittest.main()
