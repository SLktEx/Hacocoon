import io
import hashlib
import json
import os
import select
import re
import shutil
import signal
import subprocess
import tempfile
import time
import unittest
from dataclasses import replace
from pathlib import Path
from unittest import mock

import environment_docker_detached as detached


def fixture_owner(role='complete'):
    token = 'b' * 32
    return detached.OwnedContainer('a' * 64, 'haco-detached-' + token + '-' + role,
                                   role, token, 'sha256:' + 'c' * 64,
                                   '/workspace/detached-' + token + '/' + role,
                                   '2026-12-13T01:02:03.123456789Z')


def native_inspect(owned, running=True):
    return {
        'Id': owned.identity, 'Name': '/' + owned.name, 'Image': owned.image, 'RestartCount': 0,
        'Config': {'Image': owned.image, 'User': '1000:1000',
                   'Labels': {detached.LABEL: owned.owner, detached.ROLE_LABEL: owned.role}},
        'HostConfig': {'NetworkMode': 'none', 'ReadonlyRootfs': True, 'Privileged': False,
                       'AutoRemove': False, 'RestartPolicy': {'Name': 'no', 'MaximumRetryCount': 0},
                       'CapDrop': ['ALL'], 'CapAdd': None, 'Devices': [],
                       'SecurityOpt': ['no-new-privileges']},
        'State': {'Running': running, 'Paused': False, 'Restarting': False, 'Dead': False,
                  'OOMKilled': False, 'Status': 'running' if running else 'exited',
                  'StartedAt': owned.started, 'ExitCode': 0 if running else 17},
        'Mounts': [{'Type': 'bind', 'Source': owned.path, 'Destination': '/work', 'RW': True}],
    }


class DockerOwnershipTests(unittest.TestCase):
    def test_fifo_completion_and_stop_branches_execute_without_elapsed_sleep(self):
        # Exercise the actual POSIX FIFO/trap body without requiring Docker.
        # UID, mounts, daemon lifetime and container ownership are native-only.
        body = detached.WORKLOAD[detached.WORKLOAD.index("trap 'exit 23' TERM"):]
        for stop in (False, True):
            with self.subTest(stop=stop), tempfile.TemporaryDirectory() as directory:
                Path(directory, 'output').mkdir()
                fifo = Path(directory, 'release')
                os.mkfifo(fifo)
                script = 'set -efu\n' + body.replace('/work/', directory + '/')
                process = subprocess.Popen(['/bin/sh', '-ec', script], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                try:
                    ready, _, _ = select.select([process.stdout], [], [], 3)
                    self.assertTrue(ready, 'shell did not announce readiness')
                    self.assertEqual(process.stdout.readline(129), b'DETACHED-READY\n')
                    if stop:
                        process.send_signal(signal.SIGTERM)
                    else:
                        deadline = time.monotonic() + 3
                        while True:
                            try:
                                descriptor = os.open(fifo, os.O_WRONLY | os.O_NONBLOCK)
                                break
                            except OSError:
                                if time.monotonic() >= deadline:
                                    raise
                                time.sleep(.01)
                        with os.fdopen(descriptor, 'w') as writer:
                            writer.write('release\n')
                    output, error = process.communicate(timeout=3)
                    self.assertEqual(process.returncode, 23 if stop else 17)
                    self.assertEqual(output, b'' if stop else b'DETACHED-DONE\n')
                    artifact = Path(directory, 'output/artifact')
                    if stop:
                        # POSIX shells may report the interrupted FIFO open on
                        # stderr before running TERM's trap. Only completion's
                        # stdout/stderr pair is part of the recovery contract.
                        self.assertNotIn(b'DETACHED-STDERR', error)
                        self.assertFalse(artifact.exists())
                    else:
                        self.assertEqual(error, b'DETACHED-STDERR\n')
                        self.assertEqual(artifact.read_bytes(), b'uid=1000\ncompleted\n')
                finally:
                    if process.poll() is None:
                        process.kill()
                        process.wait(timeout=3)
                    process.stdout.close()
                    process.stderr.close()

    def test_complete_identity_and_exit_are_required(self):
        owned = fixture_owner()
        for running in (True, False):
            row = native_inspect(owned, running)
            self.assertEqual(detached.inspect_owned(json.dumps([row]), owned, running),
                             (owned.started, 0 if running else 17))
        for field, value in [('identity', '--all'), ('owner', '../foreign'), ('role', 'other'),
                             ('path', '/'), ('image', 'mutable:latest'), ('name', 'other')]:
            with self.subTest(field=field), self.assertRaises(RuntimeError):
                detached.inspect_owned(json.dumps([native_inspect(owned)]), replace(owned, **{field: value}), True)

    def test_foreign_malformed_or_weakened_native_state_is_rejected(self):
        owned = fixture_owner()
        changed = [
            (('Id',), 'd' * 64), (('Name',), '/foreign'), (('Image',), 'sha256:' + 'd' * 64),
            (('RestartCount',), 1), (('RestartCount',), False),
            (('Config', 'Image'), 'mutable:latest'), (('Config', 'User'), '0:0'),
            (('Config', 'Labels', detached.LABEL), 'foreign'),
            (('Config', 'Labels', detached.ROLE_LABEL), 'sentinel'),
            (('HostConfig', 'NetworkMode'), 'host'), (('HostConfig', 'ReadonlyRootfs'), False),
            (('HostConfig', 'Privileged'), True), (('HostConfig', 'AutoRemove'), True),
            (('HostConfig', 'RestartPolicy', 'Name'), 'always'),
            (('HostConfig', 'RestartPolicy', 'MaximumRetryCount'), False),
            (('HostConfig', 'CapDrop'), []), (('HostConfig', 'CapAdd'), ['SYS_ADMIN']),
            (('HostConfig', 'Devices'), [{}]), (('HostConfig', 'SecurityOpt'), ['seccomp=unconfined']),
            (('State', 'Running'), 1), (('State', 'Paused'), True), (('State', 'Restarting'), True),
            (('State', 'Dead'), True), (('State', 'OOMKilled'), True), (('State', 'Status'), 'created'),
            (('State', 'StartedAt'), '2026-12-13T01:03:00Z'), (('State', 'ExitCode'), True),
            (('State', 'ExitCode'), -1), (('State', 'ExitCode'), 256),
            (('Mounts',), [{'Type': 'bind', 'Source': '/', 'Destination': '/work', 'RW': True}]),
            (('Mounts',), [{'Type': 'bind', 'Source': owned.path, 'Destination': '/work', 'RW': 1}]),
            (('Mounts',), []),
        ]
        for path, value in changed:
            row = native_inspect(owned)
            target = row
            for key in path[:-1]:
                target = target[key]
            target[path[-1]] = value
            with self.subTest(path=path, value=value), self.assertRaises(RuntimeError):
                detached.inspect_owned(json.dumps([row]), owned, True)
        valid = json.dumps([native_inspect(owned)])
        for raw in ('[]', '{}', 'null', '[null]', valid + '{}', '[' + ' ' * 65536 + ']',
                    valid.replace('"RestartCount": 0', '"RestartCount": 0, "RestartCount": 0')):
            with self.subTest(raw_kind=raw[:30]), self.assertRaises(RuntimeError):
                detached.inspect_owned(raw, owned, True)

    def test_unconfirmed_identity_never_reaches_stop_or_remove(self):
        fixture = detached.DetachedFixture('/candidate/haco', 'packer-docker-verify',
                                           'haco-packer-e2e-' + 'd' * 16,
                                           'haco-packer-docker-verify', 'sha256:' + 'c' * 64)
        owned = fixture_owner()
        for operation, running in ((fixture.stop, True), (fixture.remove, False)):
            row = native_inspect(owned, running)
            row['Config']['Labels'][detached.LABEL] = 'foreign'
            fixture.docker = mock.Mock(return_value=json.dumps([row]))
            with self.assertRaises(RuntimeError):
                operation(owned)
            fixture.docker.assert_called_once_with('container', 'inspect', owned.identity)

    def test_private_artifact_reader_rejects_links_fifo_and_changed_bytes(self):
        with tempfile.TemporaryDirectory() as directory:
            regular = Path(directory, 'artifact')
            regular.write_text('public\n')
            symlink = Path(directory, 'symlink')
            symlink.symlink_to(regular)
            fifo = Path(directory, 'fifo')
            os.mkfifo(fifo)
            command = ['python3', '-I', '-c', detached.READ_FILE]
            self.assertEqual(subprocess.run(command + [str(regular), str(os.getuid()), 'public\n'],
                                             stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                             timeout=3, check=True).stdout, b'public\n')
            for path, wanted in ((symlink, 'public\n'), (fifo, 'public\n'), (regular, 'different')):
                with self.subTest(path=path.name):
                    result = subprocess.run(command + [str(path), str(os.getuid()), wanted],
                                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=3)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertEqual(result.stdout, b'')
            os.link(regular, Path(directory, 'hardlink'))
            self.assertNotEqual(subprocess.run(command + [str(regular), str(os.getuid()), 'public\n'],
                                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                               timeout=3).returncode, 0)


class DockerWaitCancellationTests(unittest.TestCase):
    def setUp(self):
        self.fixture = detached.DetachedFixture('/candidate/haco', 'packer-docker-verify',
                                                'haco-packer-e2e-' + 'd' * 16,
                                                'haco-packer-docker-verify', 'sha256:' + 'c' * 64)
        self.owned = fixture_owner('cancel')
        self.fixture.inspect = mock.Mock()
        self.fixture.script = mock.Mock(return_value='absent\n')
        self.process = mock.Mock(returncode=130)
        self.process.poll.return_value = None

    def run_cancel(self, ready='ready\n', cleanup=None):
        with mock.patch.object(detached.subprocess, 'Popen', return_value=self.process), \
                mock.patch.object(detached, 'read_identity', return_value=('12', '34', '56')), \
                mock.patch.object(detached, 'run_product', return_value=ready), \
                mock.patch.object(detached, 'cleanup_process', cleanup or mock.Mock()):
            self.fixture.cancel_waiter(self.owned)

    def test_waiter_only_cancellation_releases_lock_before_followup(self):
        order = []
        self.process.send_signal.side_effect = lambda value: order.append(('signal', value))
        self.process.wait.side_effect = lambda **kwargs: order.append(('waited', 130))
        self.fixture.script.side_effect = lambda *args, **kwargs: order.append(('observed', None)) or 'absent\n'
        self.run_cancel()
        self.assertEqual([x[0] for x in order], ['signal', 'waited', 'observed'])
        self.assertEqual(order[0][1], detached.signal.SIGINT)
        self.assertEqual(self.fixture.inspect.call_args_list,
                         [mock.call(self.owned, True), mock.call(self.owned, True)])
        self.assertEqual(self.fixture.script.call_args.args,
                         (detached.OBSERVE_COMMAND, '12', '34', '56'))

    def test_unknown_readiness_does_not_become_container_cancellation(self):
        cleanup = mock.Mock()
        with self.assertRaises(RuntimeError):
            self.run_cancel('unknown\n', cleanup)
        self.process.send_signal.assert_not_called()
        self.fixture.script.assert_not_called()
        self.assertIsInstance(cleanup.call_args.args[1], RuntimeError)

    def test_wrong_cancel_exit_and_changed_environment_are_failures(self):
        for code, observation in ((0, 'absent\n'), (130, 'environment_changed\n'), (130, 'unknown\n')):
            with self.subTest(code=code, observation=observation):
                self.process.returncode = code
                self.fixture.script.return_value = observation
                with self.assertRaises(RuntimeError):
                    self.run_cancel()

    def test_failure_output_excludes_raw_exception(self):
        output = io.StringIO()
        with mock.patch.object(detached.os, 'geteuid', return_value=0), \
                mock.patch.object(detached.DetachedFixture, 'verify', side_effect=RuntimeError('secret=private')), \
                mock.patch('sys.stdout', output):
            code = detached.main(['/candidate/haco', 'packer-docker-verify',
                                  'haco-packer-e2e-' + 'd' * 16, 'haco-packer-docker-verify',
                                  'sha256:' + 'c' * 64])
        self.assertEqual(code, 1)
        self.assertEqual(json.loads(output.getvalue()), {'state': 'failed', 'phase': 'prepare'})
        self.assertNotIn('secret', output.getvalue())


class DockerCoreDurationTests(unittest.TestCase):
    def fixture(self, seconds=300):
        return detached.DetachedFixture('/candidate/haco', 'packer-docker-verify',
                                        'haco-packer-e2e-' + 'd' * 16,
                                        'haco-packer-docker-verify', 'sha256:' + 'c' * 64, seconds)

    def long_observation(self):
        owned = replace(fixture_owner(), core_seconds=300)
        row = native_inspect(owned, False)
        row['Config'].update(WorkingDir='/src', Env=list(detached.CORE_ENV))
        row['HostConfig'].update(Memory=2 * 1024**3, PidsLimit=256)
        row['Mounts'] += [
            {'Type': 'bind', 'Source': detached.CORE_SOURCE, 'Destination': '/src', 'RW': False},
            {'Type': 'bind', 'Source': detached.CORE_SDK, 'Destination': '/go', 'RW': False},
        ]
        return owned, row

    def test_fixed_duration_does_not_change_normal_budget_or_mount_authority(self):
        with mock.patch.object(detached.time, 'monotonic', return_value=100):
            self.assertEqual(self.fixture(0).deadline, 220)
            self.assertEqual(self.fixture(300).deadline, 520)
        for value in (True, -1, 301, 3600, '300'):
            with self.subTest(value=value), self.assertRaises(ValueError):
                self.fixture(value)
        owned, row = self.long_observation()
        self.assertEqual(detached.inspect_owned(json.dumps([row]), owned, False), (owned.started, 17))
        for key, value in (('RW', True), ('Source', '/'), ('Destination', '/run/docker.sock')):
            changed = json.loads(json.dumps(row))
            changed['Mounts'][2][key] = value
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                detached.inspect_owned(json.dumps([changed]), owned, False)
        row['Config']['Env'].append('GITHUB_TOKEN=fixture-rejected')
        with self.assertRaises(RuntimeError):
            detached.inspect_owned(json.dumps([row]), owned, False)

    def test_caller_elapsed_and_fixed_receipt_are_checked_before_success(self):
        fixture = self.fixture()
        owned, row = self.long_observation()
        fixture.docker = mock.Mock(return_value=json.dumps([row]))
        fixture.callers_exited[owned.identity] = 0
        result = {'elapsed_cs': 30001, 'rounds': 2, 'core_passed': 24, 'core_sha256': 'a' * 64}
        fixture.invoke = mock.Mock(return_value=json.dumps(result))
        with mock.patch.object(detached.time, 'monotonic', return_value=299), self.assertRaises(RuntimeError):
            fixture.await_core_completion(owned)
        fixture.invoke.assert_not_called()
        with mock.patch.object(detached.time, 'monotonic', return_value=301):
            fixture.await_core_completion(owned)
        self.assertEqual(fixture.core_receipt, dict(result, after_caller_ms=301000))
        for field, value in (('elapsed_cs', 29999), ('rounds', False), ('core_passed', 0),
                             ('core_sha256', 'malformed'), ('unknown', 'field')):
            fixture.invoke.return_value = json.dumps(dict(result, **{field: value}))
            with self.subTest(field=field), mock.patch.object(detached.time, 'monotonic', return_value=301), self.assertRaises(RuntimeError):
                fixture.await_core_completion(owned)

    def test_composed_workload_preserves_modes_and_runs_real_core_tests(self):
        # Exercise the actual composed UID/mode/release/body path. Injected
        # UID input and clock readings are only local logic fixtures; this is
        # not nonroot isolation or elapsed-time/native acceptance.
        go = shutil.which('go')
        self.assertIsNotNone(go)
        with tempfile.TemporaryDirectory() as directory:
            # This package has only standard-library imports. Copy its actual
            # code/tests into a minimal module; do not download or fake vendor.
            source = Path(directory, 'source')
            (source / 'internal').mkdir(parents=True)
            shutil.copytree(Path(__file__).resolve().parents[1] / 'internal/core', source / 'internal/core')
            (source / 'go.mod').write_text('module github.com/SLktEx/Hacocoon\n\ngo 1.26.7\n')
            output = Path(directory, 'output')
            output.mkdir()
            for name in ('home', 'cache', 'tmp'):
                (output / name).mkdir()
            status = Path(directory, 'status')
            status.write_text('Name:\tunit\nUid:\t1000\t1000\t1000\t1000\n')
            Path(directory, 'release').write_text('release\n')
            environment = dict(item.split('=', 1) for item in detached.CORE_ENV)
            environment = {key: value.replace('/work/output', str(output)) for key, value in environment.items()}
            environment.pop('GOROOT')
            script, count = re.subn(r'        read_clock\(\) \{.*?        \}\n',
                                   '        readings=0\n        read_clock() {\n'
                                   '            clock=$((12345 + readings * 15000))\n'
                                   '            readings=$((readings + 1))\n        }\n',
                                   detached.WORKLOAD, flags=re.S)
            self.assertEqual(count, 1)
            script = script.replace('/go/bin/go', go).replace('/work/', directory + '/')
            script = script.replace('/proc/self/status', str(status))
            for socket in ('/run/docker.sock', '/var/lib/incus/unix.socket', '/run/hacocoon/control.sock'):
                script = script.replace(socket, directory + '/absent-' + Path(socket).name)
            for mode in ('0', '300'):
                with self.subTest(mode=mode):
                    result = subprocess.run(['/bin/sh', '-ec', script, 'core-unit', mode],
                                            cwd=source, env=environment,
                                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=120)
                    self.assertEqual(result.returncode, 17, result.stderr[:2048])
                    self.assertEqual(result.stdout, b'DETACHED-READY\nDETACHED-DONE\n')
                    self.assertEqual(result.stderr, b'DETACHED-STDERR\n')
                    self.assertEqual((output / 'artifact').read_bytes(), b'uid=1000\ncompleted\n')
                    if mode == '0':
                        self.assertFalse((output / 'core-duration').exists())
                        self.assertFalse((output / 'core-tests.jsonl').exists())
                    else:
                        self.assertEqual((output / 'core-duration').read_text(), '30000 2\n')
                        rows = [json.loads(line) for line in (output / 'core-tests.jsonl').read_text().splitlines()]
                        self.assertTrue(any(row.get('Action') == 'pass' and row.get('Test') for row in rows))
                        self.assertFalse(any(row.get('Action') in ('fail', 'skip') for row in rows))
                        self.assertEqual((output / 'core-tests.stderr').read_bytes(), b'')

    def test_core_reader_rejects_invalid_duration_failure_and_links(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            duration, log, error = (root / name for name in ('core-duration', 'core-tests.jsonl', 'core-tests.stderr'))
            duration.write_text('30001 2\n')
            raw = b'{"Action":"pass","Test":"TestCore"}\n{"Action":"pass"}\n'
            log.write_bytes(raw)
            error.write_bytes(b'')
            # Only the expected OS identity changes for this local reader unit;
            # the native invocation and script require UID/GID1000.
            script = detached.CORE_RECEIPT.replace('st_uid != 1000', 'st_uid != ' + str(os.getuid()))
            script = script.replace('st_gid != 1000', 'st_gid != ' + str(os.getgid()))
            def read():
                return subprocess.run(['python3', '-I', '-c', script, directory],
                                      capture_output=True, timeout=3)
            value = read()
            self.assertEqual(value.returncode, 0, value.stderr[:256])
            self.assertEqual(json.loads(value.stdout)['core_sha256'], hashlib.sha256(raw).hexdigest())
            for invalid in ('29999 2\n', '42001 2\n', '30000 0\n', '30000 1.0\n'):
                duration.write_text(invalid)
                result = read()
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(result.stdout, b'')
            duration.write_text('30001 2\n')
            for invalid in (b'{"Action":"fail"}\n', b'{"Action":"skip"}\n', b'{"Action":"pass","Test":"Partial"}\n'):
                log.write_bytes(invalid)
                self.assertNotEqual(read().returncode, 0)
            log.write_bytes(raw)
            os.link(log, root / 'linked')
            self.assertNotEqual(read().returncode, 0)
            (root / 'linked').unlink()
            log.unlink()
            os.mkfifo(log)
            self.assertNotEqual(read().returncode, 0)


if __name__ == '__main__':
    unittest.main()
