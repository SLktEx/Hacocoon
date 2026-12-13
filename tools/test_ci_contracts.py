#!/usr/bin/env python3
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from check_ci_contracts import check, ROOT


class ContractTests(unittest.TestCase):
    def setUp(self):
        self.specs = json.loads((ROOT / "tools/ci_contracts.json").read_text())

    def test_repository_contracts(self):
        for spec in self.specs.values():
            self.assertEqual(check((ROOT / ".github/workflows" / spec["file"]).read_text(), spec), [])

    def test_real_packer_gate_cannot_disappear_or_be_conditional(self):
        spec = self.specs["incus-core-e2e"]
        source = (ROOT / ".github/workflows" / spec["file"]).read_text()
        step = '[product] Build and import real Packer Incus images'
        for mutation in (source.replace(step, 'removed real build'),
                         source.replace('name: "' + step + '"',
                                        'name: "' + step + '"\n        if: false')):
            self.assertTrue(check(mutation, spec))

    def test_removed_trigger_paths_job_and_evidence_rejected(self):
        spec = self.specs["ubuntu-installer-e2e"]
        source = (ROOT / ".github/workflows" / spec["file"]).read_text()
        mutations = [
            source.replace("  pull_request:", "  push:"),
            source.replace("  pull_request:", '  pull_request:\n    paths: ["cmd/**"]'),
            source.replace("  ubuntu-user-path:", "  removed:"),
            source.replace("  ubuntu-user-path:\n", "  ubuntu-user-path:\n    if: false\n"),
            source.replace("  ubuntu-user-path:\n", "  ubuntu-user-path:\n    continue-on-error: true\n"),
            source.replace("    needs: [ubuntu-user-path]", "    needs: []"),
            source.replace("    if: ${{ !cancelled() }}", "    if: success()"),
            source.replace("    if: ${{ !cancelled() }}", "    if: always()"),
            source.replace("      - main", "      - main\n      - '!main'"),
            source.replace("check-latest: false", "check-latest: true"),
            source.replace("go-version: 1.27.0", "go-version: 1.27.x"),
            source.replace("[product] Exercise installed product CLI lifecycle", "removed product lifecycle"),
            source.replace('      - name: "[product] Exercise installed product CLI lifecycle"', '      - name: "[product] Exercise installed product CLI lifecycle"\n        if: false'),
            source.replace("run: python3 tools/ci_history.py --gate", "if: false\n        run: python3 tools/ci_history.py --gate"),
        ]
        for mutation in mutations:
            with self.subTest(mutation=mutation[:70]):
                self.assertTrue(check(mutation, spec))

    @unittest.skipUnless(os.name == "posix", "the Incus CI fixture runs on Linux")
    def test_local_cli_journey_keeps_runner_identity_tls_config_and_exit_status(self):
        source = (ROOT / "tools/ci-incus.sh").read_text()
        body = source.split("run_core_e2e() (\n", 1)[1].split("\n)\n", 1)[0]
        for uid, config_exit, child_exit, expected in (
                (1001, 0, 0, 0), (1001, 0, 7, 7), (1001, 9, 0, 9), (0, 0, 0, 1)):
            with self.subTest(uid=uid, config_exit=config_exit, child_exit=child_exit):
                with tempfile.TemporaryDirectory(prefix="haco cli ") as tmp:
                    root = Path(tmp)
                    tls = root / "tls"
                    tls.mkdir()
                    (tls / "config.yml").write_text("retained TLS config")
                    environment = {**os.environ, "RUNNER_TEMP": tmp, "INCUS_CONF": str(tls),
                                   "FIXTURE_UID": str(uid), "FIXTURE_CONFIG_EXIT": str(config_exit),
                                   "FIXTURE_CHILD_EXIT": str(child_exit)}
                    script = r'''
set -euo pipefail
require_github_hosted_runner() { :; }
fail() { exit 1; }
id() {
  case "$1" in
    -u) printf '%s\n' "$FIXTURE_UID" ;;
    -g) printf '1101\n' ;;
    -G) printf '1101 1201\n' ;;
    *) exit 99 ;;
  esac
}
python3() { printf '%s\n' "$INCUS_CONF" > "$RUNNER_TEMP/lifecycle-conf"; }
incus() {
  [[ "$*" == 'remote switch local' ]] || exit 98
  printf '%s\n' "$INCUS_CONF" > "$RUNNER_TEMP/local-conf"
  printf 'selected local\n' > "$INCUS_CONF/config.yml"
  return "$FIXTURE_CONFIG_EXIT"
}
sudo() {
  printf '%s\n' "$@" > "$RUNNER_TEMP/launch-args"
  return "$FIXTURE_CHILD_EXIT"
}
run_core_e2e() (
''' + body + "\n)\nrun_core_e2e\n"
                    completed = subprocess.run(["bash", "-c", script], env=environment,
                                               capture_output=True, text=True, timeout=5)
                    self.assertEqual(completed.returncode, expected, completed.stderr)
                    self.assertEqual((tls / "config.yml").read_text(), "retained TLS config")
                    self.assertEqual(list(root.glob("haco-core-incus-client.*")), [])
                    if uid == 0:
                        self.assertFalse((root / "lifecycle-conf").exists())
                        continue
                    self.assertEqual((root / "lifecycle-conf").read_text().strip(), str(tls))
                    if config_exit:
                        self.assertFalse((root / "launch-args").exists())
                        continue
                    local_conf = (root / "local-conf").read_text().strip()
                    self.assertEqual((root / "launch-args").read_text().splitlines(), [
                        "--preserve-env=PATH,HOME,GOFLAGS,GOCOVERDIR,GOTOOLCHAIN",
                        "/usr/bin/setpriv", "--reuid=1001", "--regid=1101",
                        "--groups=1101,1201,incus-admin", "--inh-caps=-all", "--",
                        "env", "INCUS_CONF=" + local_conf, "HACO_E2E_INCUS=1",
                        "bash", "test/e2e/incus.sh"])


if __name__ == "__main__":
    unittest.main()
