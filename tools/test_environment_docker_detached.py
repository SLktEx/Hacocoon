import io
import json
import os
import select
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


if __name__ == '__main__':
    unittest.main()
