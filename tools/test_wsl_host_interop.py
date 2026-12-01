import importlib.util
import contextlib
import json
import test_host_notification as notification_acceptance
import os
import hashlib
from pathlib import Path
import unittest
import shutil
import subprocess
import tempfile
from unittest import mock
import types
import stat
import io
import sys

spec = importlib.util.spec_from_file_location("interop", Path(__file__).resolve().parents[1] / "install/setup-wsl-host-interop.py")
interop = importlib.util.module_from_spec(spec)
sys.modules[spec.name] = interop
spec.loader.exec_module(interop)


class InteropTests(unittest.TestCase):
    def test_only_real_drive_mounts_and_multiple_drives(self):
        mounts = [{"target": "/mnt/" + name, "fstype": kind, "options": options} for name, kind, options in [
            ("c", "9p", "rw,aname=drvfs;path=C:"), ("d", "drvfs", "rw"),
            ("e", "ext4", "rw"), ("fake", "drvfs", "rw"), ("z/other", "drvfs", "rw")]]
        self.assertEqual(interop.drive_mounts(mounts), ["/mnt/c", "/mnt/d"])

    def test_owner_profiles_and_device_collision_fail_closed(self):
        devices = interop.desired_devices(["/mnt/c", "/mnt/e"])
        config = {"config": {"user.hacocoon.role": "trusted-host"}, "profiles": [], "devices": {}}
        self.assertEqual(set(interop.plan(config, devices)), set(devices))
        config["devices"] = devices.copy()
        self.assertEqual(interop.plan(config, devices), [])
        for changed in [dict(config, profiles=["default"]), dict(config, config={}),
                        dict(config, devices={"foreign": {"path": "/mnt/c"}}),
                        dict(config, devices={"haco-wsl-init": {"type": "disk", "source": "/evil"}})]:
            with self.assertRaises(ValueError):
                interop.plan(changed, devices)



class WindowsPathTests(unittest.TestCase):
    def test_system_directory_uses_native_installer_path_on_other_drive(self):
        with tempfile.TemporaryDirectory() as root:
            drive = Path(root) / 'drive'
            system = drive / 'Installed Windows' / 'System32'
            system.mkdir(parents=True)
            record = Path(root) / 'system32'
            native = r'D:\Installed Windows\System32'
            original_lstat = Path.lstat
            def fixture_lstat(path):
                actual = original_lstat(path)
                if path in (record, record.parent):
                    return types.SimpleNamespace(st_uid=0, st_nlink=actual.st_nlink, st_mode=actual.st_mode)
                return actual
            with mock.patch.object(Path, 'lstat', fixture_lstat), mock.patch.object(interop, 'SYSTEM_DIRECTORY', record), mock.patch.object(
                    interop.subprocess, 'check_output', return_value=str(system) + '\n') as translate:
                interop.record_system_directory(native, [drive])
                translate.assert_called_once_with(['/usr/bin/wslpath', '-a', '-u', native], text=True)
                self.assertEqual(record.readlink(), system)
                interop.record_system_directory(native, [drive])
                with self.assertRaises(ValueError):
                    interop.record_system_directory(native, [Path(root) / 'other'])
                with self.assertRaises(ValueError):
                    interop.install_host_system_directory(['incus'], [Path(root) / 'other'])
                record.unlink()
                record.write_text('occupied')
                with self.assertRaises(ValueError):
                    interop.record_system_directory(native, [drive])
                self.assertEqual(record.read_text(), 'occupied')
                record.unlink()
                record.symlink_to(Path(root) / 'different')
                with self.assertRaises(ValueError):
                    interop.record_system_directory(native, [drive])
                self.assertEqual(record.readlink(), Path(root) / 'different')

    def test_only_existing_drive_entries_no_linux_or_traversal(self):
        value = '/usr/local/bin:/mnt/c/Windows/System32:/mnt/q/Tools With Spaces:/mnt/e/absent:/mnt/q/../secret:/mnt/q/bin\nBAD:/mnt/q/Tools With Spaces'
        self.assertEqual(interop.windows_paths(value, ['/mnt/c', '/mnt/q']),
                         ['/mnt/c/Windows/System32', '/mnt/q/Tools With Spaces'])

    def test_native_socket_path_restored_after_run_recreation(self):
        # /run tmpfs hides an Incus disk mounted directly there on reboot.
        # Exercise the standard tmpfiles rule against a fresh filesystem root.
        device = interop.desired_devices(['/mnt/q'])['haco-wsl-interop']
        self.assertEqual(device['source'], '/run/WSL')
        self.assertFalse(device['path'].startswith('/run/'))
        self.assertEqual(device['readonly'], 'true')
        if not shutil.which('systemd-tmpfiles'):
            self.skipTest('systemd-tmpfiles required for native layout regression')
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            (root / 'etc/tmpfiles.d').mkdir(parents=True)
            (root / 'run').mkdir()
            rules = [line for line in interop.SOCKET_LAYOUT.splitlines() if line.startswith("printf ")]
            self.assertEqual(len(rules), 1)
            rule = rules[0].split("'", 4)[3]
            config = root / 'etc/tmpfiles.d/hacocoon-wsl.conf'
            config.write_text(rule + '\n')
            subprocess.run(['systemd-tmpfiles', '--root=' + str(root), '--create', str(config)], check=True)
            self.assertEqual((root / 'run/WSL').readlink(), Path(device['path']))
            # A fresh /run after reboot gets the same native address again.
            (root / 'run/WSL').unlink()
            subprocess.run(['systemd-tmpfiles', '--root=' + str(root), '--create', str(config)], check=True)
            self.assertEqual((root / 'run/WSL').readlink(), Path(device['path']))

    def test_no_fixed_drive_letter_list(self):
        mounts = [{'target': '/mnt/q', 'fstype': '9p', 'options': 'rw,aname=drvfs;path=Q:'}]
        self.assertEqual(interop.drive_mounts(mounts), ['/mnt/q'])
        devices = interop.desired_devices(interop.drive_mounts(mounts))
        self.assertEqual(devices['haco-wsl-drive-q']['path'], '/mnt/q')
        self.assertNotIn('haco-wsl-drive-c', devices)

@unittest.skipUnless(hasattr(os, 'geteuid') and os.geteuid() == 0, 'native root-owned Linux record fixture required')
class RegistrationBindingTests(unittest.TestCase):
    def test_read_does_not_enroll_or_rewrite(self):
        import uuid
        with tempfile.TemporaryDirectory() as directory:
            record = Path(directory) / 'registration.json'
            with mock.patch.object(interop, 'REGISTRATION_RECORD', record):
                with self.assertRaises(FileNotFoundError): interop.registration_record()
                self.assertFalse(record.exists())
                created = interop.capture_registration('{' + str(uuid.uuid4()) + '}')
                before = record.read_bytes()
                info = record.stat()
                self.assertEqual(interop.registration_record(), created)
                self.assertEqual(record.read_bytes(), before)
                self.assertEqual(record.stat().st_ino, info.st_ino)

    def test_capture_preserves_identity_and_rejects_replacement(self):
        import uuid
        from concurrent.futures import ThreadPoolExecutor
        value = '{' + str(uuid.uuid4()) + '}'
        with tempfile.TemporaryDirectory() as directory:
            record = Path(directory) / 'registration.json'
            with mock.patch.object(interop, 'REGISTRATION_RECORD', record):
                with ThreadPoolExecutor(max_workers=4) as workers:
                    results = list(workers.map(interop.capture_registration, [value] * 8))
                self.assertTrue(all(item == results[0] for item in results))
                self.assertEqual(record.stat().st_mode & 0o777, 0o600)
                self.assertEqual(record.stat().st_nlink, 1)
                saved = record.read_bytes()
                with self.assertRaises(ValueError):
                    interop.capture_registration('{' + str(uuid.uuid4()) + '}')
                self.assertEqual(record.read_bytes(), saved)
                self.assertEqual(list(Path(directory).iterdir()), [record])

    def test_hostile_records_are_retained(self):
        import uuid
        value = '{' + str(uuid.uuid4()) + '}'
        with tempfile.TemporaryDirectory() as directory:
            record = Path(directory) / 'registration.json'
            with mock.patch.object(interop, 'REGISTRATION_RECORD', record):
                interop.capture_registration(value)
                valid = record.read_bytes()
                for data in [valid.replace(b'"schema_version":1', b'"schema_version":2'),
                             valid.replace(b'"schema_version":1', b'"schema_version":1,"schema_version":1'),
                             valid.replace(b'"schema_version":1', b'"schema_version":1,"future":true'), b'x' * 4097]:
                    record.write_bytes(data)
                    with self.assertRaises(ValueError): interop.capture_registration(value)
                    with self.assertRaises(ValueError): interop.registration_record()
                    self.assertEqual(record.read_bytes(), data)
                record.write_bytes(valid)
                record.chmod(0o644)
                with self.assertRaises(ValueError): interop.capture_registration(value)
                record.chmod(0o600)
                link = Path(directory) / 'extra'
                os.link(record, link)
                with self.assertRaises(ValueError): interop.capture_registration(value)
                link.unlink()
                record.unlink()
                record.symlink_to(Path(directory) / 'absent')
                with self.assertRaises(OSError): interop.capture_registration(value)
                self.assertTrue(record.is_symlink())

    def test_ancestor_redirection_and_guid_refusal(self):
        import uuid
        value = '{' + str(uuid.uuid4()) + '}'
        with tempfile.TemporaryDirectory() as directory:
            real = Path(directory) / 'real'
            real.mkdir()
            link = Path(directory) / 'link'
            link.symlink_to(real, target_is_directory=True)
            with mock.patch.object(interop, 'REGISTRATION_RECORD', link / 'registration.json'):
                with self.assertRaises(OSError): interop.capture_registration(value)
            self.assertEqual(list(real.iterdir()), [])
        for value in ['', 'default', '--shutdown', '{00000000-0000-0000-0000-000000000000}', str(uuid.uuid4())]:
            with self.assertRaises(ValueError): interop.canonical_registration_id(value)


class DistributionTests(unittest.TestCase):
    def test_validated_record_and_collision(self):
        with tempfile.TemporaryDirectory() as directory:
            record = Path(directory) / 'distribution.json'
            original = Path.stat
            def owned(path, *args, **kwargs):
                info = original(path, *args, **kwargs)
                return types.SimpleNamespace(st_mode=info.st_mode, st_uid=0, st_size=info.st_size)
            # lstat does not delegate to Path.stat on every Python version.
            # Model root ownership for both calls while retaining symlink modes.
            def owned_lstat(path):
                return owned(path, follow_symlinks=False)
            with (mock.patch.object(interop, 'DISTRIBUTION_RECORD', record),
                  mock.patch.object(Path, 'stat', owned),
                  mock.patch.object(Path, 'lstat', owned_lstat),
                  mock.patch.dict(interop.os.environ, {'WSL_DISTRO_NAME':'Hacocoon-Test'})):
                self.assertEqual(interop.distribution_record(True), 'Hacocoon-Test')
                self.assertEqual(interop.distribution_record(), 'Hacocoon-Test')
                with mock.patch.dict(interop.os.environ, {'WSL_DISTRO_NAME':'Other'}):
                    with self.assertRaises(ValueError): interop.distribution_record(True)
                self.assertEqual(interop.distribution_record(), 'Hacocoon-Test')
                record.write_text('"bad;command"')
                with self.assertRaises(ValueError): interop.distribution_record()
                record.unlink()
                record.symlink_to(Path(directory) / 'missing')
                with self.assertRaises(ValueError): interop.distribution_record(True)

    def test_foreign_host_distribution_is_rejected(self):
        config = {'profiles':[], 'config':{'user.hacocoon.role':'trusted-host', 'environment.WSL_DISTRO_NAME':'Other'}}
        with self.assertRaises(ValueError): interop.plan(config, {}, 'Hacocoon')


class NotificationServiceTests(unittest.TestCase):
    @unittest.skipUnless(hasattr(os, 'O_NOFOLLOW'), 'Linux executable ownership contract')
    def test_executable_revision_changes_and_refuses_unsafe_files(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'notify'
            path.write_bytes(b'first')
            path.chmod(0o700)
            original = os.fstat
            def owned(fd):
                info = original(fd)
                return types.SimpleNamespace(st_mode=info.st_mode, st_uid=0, st_nlink=info.st_nlink, st_size=info.st_size, st_mtime_ns=info.st_mtime_ns)
            with mock.patch.object(os, 'fstat', owned):
                first = interop.notification_executable_revision(path)
                self.assertEqual(first, hashlib.sha256(b'first').hexdigest())
                path.write_bytes(b'second')
                self.assertNotEqual(first, interop.notification_executable_revision(path))
                link = Path(directory) / 'link'
                link.symlink_to(path)
                with self.assertRaises(OSError): interop.notification_executable_revision(link)
                path.chmod(0o722)
                with self.assertRaises(ValueError): interop.notification_executable_revision(path)
                path.chmod(0o700)
                os.link(path, Path(directory) / 'hardlink')
                with self.assertRaises(ValueError): interop.notification_executable_revision(path)

    def test_unit_environment_is_quoted_and_parser_accepts_it(self):
        unit = interop.notification_unit(['/mnt/c/Tools With Spaces', '/mnt/c/Percent%And"Quote'], 'Hacocoon-Test', 'a' * 64)
        self.assertIn('HACO_CONTROL_SOCKET=/var/lib/hacocoon-control.sock', unit)
        self.assertIn('HOME=/root', unit)
        self.assertIn('UMask=0077', unit)
        self.assertIn('%%', unit)
        self.assertNotIn('/var/lib/hacocoon/audit', unit)
        with self.assertRaises(ValueError): interop.notification_unit(['/mnt/c/bad\nvalue'], 'Hacocoon', 'a' * 64)
        with self.assertRaises(ValueError): interop.notification_unit([], 'Hacocoon;command', 'a' * 64)
        if not shutil.which('systemd-analyze'):
            self.skipTest('systemd-analyze required for unit parser acceptance')
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'hacocoon-notify.service'
            # Verify the real unit syntax with an available harmless executable.
            path.write_text(unit.replace('/usr/local/bin/haco-notify', '/bin/true'))
            subprocess.run(['systemd-analyze', 'verify', str(path)], check=True, capture_output=True)

    def test_owned_service_enable_disable_and_foreign_refusal(self):
        with tempfile.TemporaryDirectory() as directory:
            directory = Path(directory)
            target = directory / 'hacocoon-notify.service'
            def fresh_systemd(args, **kwargs):
                if args[1] == 'reset-failed':
                    raise subprocess.CalledProcessError(1, args, stderr='Unit not loaded')
                return subprocess.CompletedProcess(args, 1 if args[1] == 'is-failed' else 0)
            run = mock.Mock(side_effect=fresh_systemd)
            unit = interop.notification_unit(['/mnt/c/Windows/System32'], 'Hacocoon', 'a' * 64)
            original = Path.lstat
            def owned(path, *args, **kwargs):
                info = original(path, *args, **kwargs)
                return types.SimpleNamespace(st_mode=info.st_mode, st_uid=0, st_nlink=info.st_nlink, st_size=info.st_size)
            with mock.patch.object(Path, 'lstat', owned):
                interop.install_notification_unit(unit, True, directory, run)
                self.assertEqual(target.read_text(), unit)
                self.assertEqual([call.args[0][1] for call in run.call_args_list], ['daemon-reload','is-failed','enable','restart','is-active'])
                run.reset_mock()
                run.side_effect = None
                run.return_value = subprocess.CompletedProcess([], 0)
                interop.install_notification_unit(unit, None, directory, run)
                self.assertEqual(run.call_args_list[0].args[0], ['systemctl','is-enabled','--quiet','hacocoon-notify.service'])
                self.assertEqual([call.args[0][1] for call in run.call_args_list], ['is-enabled','is-active','enable'])
                run.reset_mock()
                run.side_effect = lambda args, **kwargs: subprocess.CompletedProcess(args, 3 if args[1] == 'is-active' and not kwargs.get('check') else 0)
                interop.install_notification_unit(unit, None, directory, run)
                self.assertIn(mock.call(['systemctl','restart','hacocoon-notify.service'], check=True), run.call_args_list)
                self.assertIn(mock.call(['systemctl','reset-failed','hacocoon-notify.service'], check=True), run.call_args_list)
                run.side_effect = None
                run.reset_mock()
                changed = unit.replace('a' * 64, 'b' * 64)
                interop.install_notification_unit(changed, True, directory, run)
                self.assertIn(mock.call(['systemctl','restart','hacocoon-notify.service'], check=True), run.call_args_list)
                run.reset_mock()
                interop.install_notification_unit(unit, False, directory, run)
                run.assert_called_once_with(['systemctl','disable','--now','hacocoon-notify.service'], check=True)
                run.reset_mock()
                run.return_value = subprocess.CompletedProcess([], 1)
                interop.install_notification_unit(unit, None, directory, run)
                run.assert_called_once_with(['systemctl','is-enabled','--quiet','hacocoon-notify.service'], check=False)
                run.reset_mock()
                target.write_text('[Service]\nExecStart=/bin/false\n')
                with self.assertRaises(ValueError): interop.install_notification_unit(unit, True, directory, run)
                run.assert_not_called()
                self.assertIn('/bin/false', target.read_text())
                target.unlink()
                target.symlink_to('/dev/null')
                with self.assertRaises(ValueError): interop.install_notification_unit(unit, True, directory, run)
                run.assert_not_called()


class NotificationFailureTests(unittest.TestCase):
    def test_service_failures_preserve_operation_without_subprocess_output(self):
        for operation, code in interop.NotificationServiceFailure.codes.items():
            for raises in (False, True):
                with self.subTest(operation=operation, raises=raises), tempfile.TemporaryDirectory() as name:
                    directory = Path(name)
                    unit = interop.notification_unit([], 'Hacocoon', 'a' * 64)
                    # Exact owned fixture; only systemctl is replaced here.
                    (directory / 'hacocoon-notify.service').write_text(unit if operation in ('is-enabled', 'is-active', 'disable') else unit.replace('a' * 64, 'b' * 64))
                    original = Path.lstat
                    def owned(path, *args, **kwargs):
                        info = original(path, *args, **kwargs)
                        return types.SimpleNamespace(st_mode=info.st_mode, st_uid=0, st_nlink=info.st_nlink, st_size=info.st_size)
                    def fail(args, **kwargs):
                        if args[1] == operation:
                            if raises:
                                raise subprocess.CalledProcessError(4, ['SECRET-command'], output='SECRET-output', stderr='SECRET-stderr')
                            return subprocess.CompletedProcess(args, 4)
                        return subprocess.CompletedProcess(args, 0)
                    run = mock.Mock(side_effect=fail)
                    enabled = None if operation == 'is-enabled' else operation != 'disable'
                    with mock.patch.object(Path, 'lstat', owned), self.assertRaises(interop.NotificationServiceFailure) as caught:
                        interop.install_notification_unit(unit, enabled, directory, run)
                    self.assertEqual(caught.exception.exit_code, code)
                    self.assertNotIn('SECRET', str(caught.exception))
                    self.assertEqual(run.call_args_list[-1].args[0][1], operation)
                    self.assertEqual(sum(c.args[0][1] == operation for c in run.call_args_list), 1)

    def test_guest_exit_status_reaches_installed_helper_without_raw_output(self):
        for operation, code in interop.NotificationServiceFailure.codes.items():
            with self.subTest(operation=operation), mock.patch.object(interop, 'notification_executable_revision', return_value='a' * 64):
                error = subprocess.CalledProcessError(code, ['SECRET-command'], stderr='SECRET-stderr')
                with mock.patch.object(interop.subprocess, 'run', side_effect=error) as run, self.assertRaises(interop.NotificationServiceFailure) as caught:
                    interop.configure_notifications(['incus'], [], 'Hacocoon', None)
                program = run.call_args.kwargs['input']
                compile(program, '<installed notification program>', 'exec')
                self.assertEqual(caught.exception.exit_code, code)
                with mock.patch.object(interop, 'main', side_effect=caught.exception), mock.patch.object(interop.sys, 'stderr', io.StringIO()) as output, self.assertRaises(SystemExit) as exited:
                    interop.cli_main()
                self.assertEqual(exited.exception.code, code)
                self.assertEqual(output.getvalue().strip(), 'notification service operation failed: ' + operation)

    def test_unknown_guest_failure_is_not_reclassified(self):
        error = subprocess.CalledProcessError(58, ['incus'])
        with mock.patch.object(interop, 'notification_executable_revision', return_value='a' * 64), mock.patch.object(interop.subprocess, 'run', side_effect=error):
            with self.assertRaises(subprocess.CalledProcessError) as caught:
                interop.configure_notifications(['incus'], [], 'Hacocoon', None)
        self.assertIs(caught.exception, error)


class NativeBinfmtTests(unittest.TestCase):
    handler = 'enabled\ninterpreter /init\nflags: P\noffset 0\nmagic 4d5a\n'

    def test_healthy_native_handler_is_not_recreated(self):
        for flags in ('P', 'PF'):
            with self.subTest(flags=flags), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                (root / 'status').write_text('enabled\n')
                entry = root / 'WSLInterop'
                handler = self.handler.replace('flags: P', 'flags: ' + flags)
                entry.write_text(handler)
                run = mock.Mock()
                for _ in range(2):
                    interop.ensure_native_binfmt(root, root / 'missing-generator', run)
                run.assert_not_called()
                self.assertEqual(entry.read_text(), handler)

    def test_incompatible_handlers_are_not_repaired(self):
        for flags in ('P', 'PF'):
            handler = self.handler.replace('flags: P', 'flags: ' + flags)
            invalid = [
                handler.replace('enabled', 'disabled'),
                handler.replace('/init', '/foreign'),
                handler.replace('offset 0', 'offset 1'),
                handler.replace('magic 4d5a', 'magic 7f454c46'),
                handler.replace('magic 4d5a\n', ''),
                handler.replace('flags: ' + flags + '\n', ''),
                handler + 'mask ffff\n',
                handler + 'flags: F\n',
                handler + ('flags: PF\n' if flags == 'P' else 'flags: P\n'),
            ]
            for value in invalid:
                with self.subTest(flags=flags, handler=value), tempfile.TemporaryDirectory() as name:
                    root = Path(name)
                    (root / 'status').write_text('enabled\n')
                    entry = root / 'WSLInterop'
                    entry.write_text(value)
                    run = mock.Mock()
                    with self.assertRaisesRegex(interop.NativeBinfmtIncompatible, 'incompatible or disabled'):
                        interop.ensure_native_binfmt(root, root / 'missing-generator', run)
                    run.assert_not_called()
                    self.assertEqual(entry.read_text(), value)

    def test_unlisted_flags_are_rejected(self):
        for flags in ('', 'F', 'O', 'C', 'PO', 'PC', 'POCF', 'PFZ', 'FP', 'PPF', 'P F'):
            with self.subTest(flags=flags), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                (root / 'status').write_text('enabled\n')
                (root / 'WSLInterop').write_text(self.handler.replace('flags: P', 'flags: ' + flags))
                run = mock.Mock()
                with self.assertRaisesRegex(interop.NativeBinfmtIncompatible, 'incompatible or disabled'):
                    interop.ensure_native_binfmt(root, root / 'missing-generator', run)
                run.assert_not_called()

    def test_every_native_entry_must_be_compatible(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            (root / 'status').write_text('enabled\n')
            (root / 'WSLInterop').write_text(self.handler)
            other = root / 'WSLInterop-later'
            other.write_text(self.handler.replace('flags: P', 'flags: PF'))
            run = mock.Mock()
            interop.ensure_native_binfmt(root, root / 'missing-generator', run)
            run.assert_not_called()
            other.write_text(self.handler.replace('/init', '/foreign'))
            with self.assertRaisesRegex(interop.NativeBinfmtIncompatible, 'incompatible or disabled'):
                interop.ensure_native_binfmt(root, root / 'missing-generator', run)
            run.assert_not_called()

    def test_missing_handler_uses_only_wsl_native_service(self):
        for generator_flags in ('P', 'PF'):
            for restored_flags in ('P', 'PF'):
                with self.subTest(generator=generator_flags, restored=restored_flags), tempfile.TemporaryDirectory() as name:
                    root = Path(name)
                    (root / 'status').write_text('enabled\n')
                    generated = root / 'override.conf'
                    generated.write_text('ExecStart=/bin/sh -c native :WSLInterop:M::MZ::/init:' + generator_flags)
                    handler = self.handler.replace('flags: P', 'flags: ' + restored_flags)
                    def restore(args, **kwargs):
                        (root / 'WSLInterop').write_text(handler)
                    run = mock.Mock(side_effect=restore)
                    # Model root-owned WSL metadata without changing real units.
                    metadata = types.SimpleNamespace(st_mode=stat.S_IFREG | 0o644, st_uid=0)
                    with mock.patch.object(Path, 'lstat', return_value=metadata):
                        interop.ensure_native_binfmt(root, generated, run)
                        interop.ensure_native_binfmt(root, generated, run)
                    run.assert_called_once_with(['systemctl', 'restart', 'systemd-binfmt.service'], check=True)
                    self.assertEqual((root / 'WSLInterop').read_text(), handler)

    def test_native_binfmt_failure_has_fixed_exit_without_raw_output(self):
        with mock.patch.object(interop, 'main', side_effect=interop.NativeBinfmtIncompatible('SECRET')):
            with self.assertRaises(SystemExit) as result:
                interop.cli_main()
        self.assertEqual(result.exception.code, 42)

    def test_disabled_binfmt_is_not_repaired(self):
        for flags in ('P', 'PF'):
            with self.subTest(flags=flags), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                (root / 'status').write_text('disabled\n')
                (root / 'WSLInterop').write_text(self.handler.replace('flags: P', 'flags: ' + flags))
                run = mock.Mock()
                with self.assertRaisesRegex(ValueError, 'WSL native binfmt is disabled'):
                    interop.ensure_native_binfmt(root, root / 'missing-generator', run)
                run.assert_not_called()

    def test_native_service_result_is_revalidated(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            (root / 'status').write_text('enabled\n')
            generated = root / 'override.conf'
            generated.write_text('ExecStart=/bin/sh -c native :WSLInterop:M::MZ::/init:P')
            entry = root / 'WSLInterop'
            metadata = types.SimpleNamespace(st_mode=stat.S_IFREG | 0o644, st_uid=0)
            for restored in (None, self.handler.replace('flags: P', 'flags: POCF'),
                             self.handler.replace('/init', '/foreign').replace('flags: P', 'flags: PF')):
                with self.subTest(restored=restored):
                    entry.unlink(missing_ok=True)
                    def restore(args, **kwargs):
                        if restored is not None:
                            entry.write_text(restored)
                    run = mock.Mock(side_effect=restore)
                    with mock.patch.object(Path, 'lstat', return_value=metadata):
                        with self.assertRaises(ValueError):
                            interop.ensure_native_binfmt(root, generated, run)
                    run.assert_called_once_with(['systemctl', 'restart', 'systemd-binfmt.service'], check=True)


class HostNotificationDiagnosticsTests(unittest.TestCase):
    # systemd's key=value property API; field order is not significant.
    valid = b'ActiveState=activating\nSubState=auto-restart\nResult=exit-code\nExecMainStatus=1\nNRestarts=2\n'

    def runner(self, raw=None, code=0, error=None):
        raw = self.valid if raw is None else raw
        def observe(args, **kwargs):
            self.assertEqual(args, ['systemctl', 'show', '--no-pager',
                                   '--property=ActiveState,SubState,Result,ExecMainStatus,NRestarts',
                                   'hacocoon-notify.service'])
            self.assertEqual(kwargs['timeout'], 3)
            self.assertEqual(kwargs['stderr'], subprocess.DEVNULL)
            self.assertEqual(kwargs['stdin'], subprocess.DEVNULL)
            self.assertFalse(kwargs['check'])
            if error is not None:
                raise error
            kwargs['stdout'].write(raw)
            return subprocess.CompletedProcess(args, code)
        return mock.Mock(side_effect=observe)

    def test_only_selected_validated_properties_are_recorded(self):
        for raw in (self.valid, b'\n'.join(reversed(self.valid.splitlines())) + b'\n'):
            result = notification_acceptance.notification_service_diagnostic(3, self.runner(raw))
            self.assertEqual(result['original_exit_code'], 3)
            self.assertEqual(result['observation'], 'observed')
            self.assertEqual(result['properties'], {'ActiveState': 'activating', 'SubState': 'auto-restart',
                             'Result': 'exit-code', 'ExecMainStatus': 1, 'NRestarts': 2})

    def test_malformed_or_private_values_never_enter_diagnostics(self):
        malformed = [self.valid + b'Environment=secret-token\n', self.valid + b'ActiveState=active\n',
                     self.valid.replace(b'auto-restart', b'private-token'),
                     self.valid.replace(b'NRestarts=2', b'NRestarts=-1'),
                     self.valid.replace(b'NRestarts=2', b'NRestarts=4294967296'),
                     self.valid.replace(b'ExecMainStatus=1', b'ExecMainStatus=2147483648'),
                     self.valid.replace(b'NRestarts=2', 'NRestarts=２'.encode()),
                     self.valid.replace(b'Result=exit-code\n', b''), b'\xff']
        for raw in malformed:
            result = notification_acceptance.notification_service_diagnostic(3, self.runner(raw))
            self.assertEqual(result['observation'], 'invalid')
            self.assertNotIn('properties', result)
            self.assertNotIn('secret-token', json.dumps(result))
            self.assertNotIn('private-token', json.dumps(result))
        self.assertEqual(notification_acceptance.notification_service_diagnostic(3, self.runner(b'x' * 4097))['observation'], 'oversized')

    def test_failed_observation_cannot_supply_plausible_state(self):
        result = notification_acceptance.notification_service_diagnostic(3, self.runner(code=1))
        self.assertEqual(result['observation'], 'query_failed')
        self.assertNotIn('properties', result)
        for error, expected in ((OSError('secret-token'), 'unavailable'),
                                (subprocess.TimeoutExpired(['private-command'], 3, output=b'secret-token'), 'timeout')):
            result = notification_acceptance.notification_service_diagnostic(3, self.runner(error=error))
            self.assertEqual(result['observation'], expected)
            self.assertEqual(result['original_exit_code'], 3)
            self.assertNotIn('secret-token', json.dumps(result))

    def test_success_does_not_probe_or_change_service(self):
        run = mock.Mock(return_value=subprocess.CompletedProcess([], 0))
        notification_acceptance.require_notification_service_active(run)
        run.assert_called_once_with(['systemctl', 'is-active', '--quiet', 'hacocoon-notify.service'], check=True)

    def test_original_failure_survives_even_if_diagnostic_later_reads_active(self):
        original = subprocess.CalledProcessError(3, ['systemctl', 'is-active', '--quiet', 'hacocoon-notify.service'])
        active = self.valid.replace(b'activating', b'active').replace(b'auto-restart', b'running')
        observer = self.runner(active)
        def check(args, **kwargs):
            if args[1] == 'is-active':
                raise original
            return observer(args, **kwargs)
        run = mock.Mock(side_effect=check)
        with contextlib.redirect_stderr(io.StringIO()) as output, self.assertRaises(subprocess.CalledProcessError) as raised:
            notification_acceptance.require_notification_service_active(run)
        self.assertIs(raised.exception, original)
        self.assertEqual(run.call_count, 2)
        report = json.loads(output.getvalue())
        self.assertEqual(report['original_exit_code'], 3)
        self.assertEqual(report['properties']['ActiveState'], 'active')

    def test_diagnostic_failure_never_replaces_original_failure(self):
        for problem in (OSError('private'), subprocess.TimeoutExpired(['systemctl'], 3, output=b'private')):
            original = subprocess.CalledProcessError(3, ['systemctl', 'is-active', '--quiet', 'hacocoon-notify.service'])
            run = mock.Mock(side_effect=[original, problem])
            with contextlib.redirect_stderr(io.StringIO()) as output, self.assertRaises(subprocess.CalledProcessError) as raised:
                notification_acceptance.require_notification_service_active(run)
            self.assertIs(raised.exception, original)
            self.assertEqual(run.call_count, 2)
            self.assertNotIn('private', output.getvalue())
        original = subprocess.CalledProcessError(3, ['systemctl', 'is-active', '--quiet', 'hacocoon-notify.service'])
        run = mock.Mock(side_effect=[original, OSError('private')])
        with mock.patch('builtins.print', side_effect=OSError('closed output')), self.assertRaises(subprocess.CalledProcessError) as raised:
            notification_acceptance.require_notification_service_active(run)
        self.assertIs(raised.exception, original)
        closed = io.StringIO()
        closed.close()
        run = mock.Mock(side_effect=[original, OSError('private')])
        with contextlib.redirect_stderr(closed), self.assertRaises(subprocess.CalledProcessError) as raised:
            notification_acceptance.require_notification_service_active(run)
        self.assertIs(raised.exception, original)


if __name__ == '__main__':
    unittest.main()
