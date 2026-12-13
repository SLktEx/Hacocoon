#!/usr/bin/env python3
"""Public project input boundary regressions; no network or native runtime."""
import importlib.util
import io
from pathlib import Path
import tarfile
import tempfile
import unittest

SPEC = importlib.util.spec_from_file_location(
    "prepare_fixture", Path(__file__).with_name("prepare-oci-runtime-fixture.py"))
fixture = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(fixture)


class ProjectArchiveTests(unittest.TestCase):
    def test_inventory_rejects_unsafe_members(self):
        cases = (("vendor/public.go", tarfile.REGTYPE, None),
                 ("../escape", tarfile.REGTYPE, "unsafe"),
                 ("/absolute", tarfile.REGTYPE, "unsafe"),
                 ("vendor/.git/config", tarfile.REGTYPE, "unsafe"),
                 ("wrong/public.go", tarfile.REGTYPE, "unsafe"),
                 ("vendor/link", tarfile.SYMTYPE, "unsafe"),
                 ("vendor/link", tarfile.LNKTYPE, "unsafe"),
                 ("vendor/fifo", tarfile.FIFOTYPE, "unsafe"))
        for name, kind, refusal in cases:
            with self.subTest(name=name, kind=kind), tempfile.TemporaryDirectory() as directory:
                path = Path(directory) / "input.tar"
                with tarfile.open(path, "w") as archive:
                    member = tarfile.TarInfo(name)
                    member.type = kind
                    member.size = 1 if kind == tarfile.REGTYPE else 0
                    member.linkname = "/private" if kind in (tarfile.SYMTYPE, tarfile.LNKTYPE) else ""
                    archive.addfile(member, io.BytesIO(b"x") if member.size else None)
                if refusal:
                    with self.assertRaisesRegex(RuntimeError, "unsafe"):
                        fixture.archive_inventory(path, "vendor")
                else:
                    self.assertEqual(fixture.archive_inventory(path, "vendor"), 1)


if __name__ == "__main__":
    unittest.main()
