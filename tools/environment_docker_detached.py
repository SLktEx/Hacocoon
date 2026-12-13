"""Offline Docker caller-lifetime acceptance in the existing private Packer Env."""

import json
import os
import re
import secrets
import signal
import subprocess
import sys
import time
from dataclasses import dataclass

from environment_exec_cancel import (
    OBSERVE_COMMAND, STAT_READER, cleanup_process, read_identity, remaining, run_product,
)


DOCKER = "/usr/local/bin/docker"
SOCKET = "unix:///run/docker.sock"
LABEL = "org.hacocoon.detached-fixture"
ROLE_LABEL = LABEL + ".role"
ID = re.compile(r"[0-9a-f]{64}")

CORE_SOURCE = "/workspace/nonroot/self-build/source"
CORE_SDK = "/workspace/nonroot/self-build/sdk/go"
CORE_ENV = (
    "PATH=/usr/bin:/bin", "HOME=/work/output/home", "GOCACHE=/work/output/cache",
    "GOTMPDIR=/work/output/tmp", "TMPDIR=/work/output/tmp", "GOPATH=/work/output/gopath",
    "GOROOT=/go", "GOTOOLCHAIN=local", "GOENV=off", "GOWORK=off", "GOPROXY=off",
    "GOSUMDB=off", "CGO_ENABLED=0", "GOMAXPROCS=2", "LC_ALL=C",
)

# This fixed experiment mode reuses the already verified public project/SDK.
# No sleep supplies its duration: successful real core tests run until uptime
# has advanced by at least 300 seconds after the release handshake.
CORE_WORKLOAD = r'''
case "${1:-0}" in
    0) ;;
    300)
        umask 077
        # Bound individual files without preventing ordinary Go cache archives.
        # The recovered JSON receipt is independently limited to one MiB.
        ulimit -f 262144
        /go/bin/go telemetry off
        read_clock() {
            IFS=' ' read -r uptime ignored < /proc/uptime
            whole=${uptime%.*}
            fraction=${uptime#*.}
            case "$whole" in ''|*[!0-9]*) exit 91;; esac
            case "$fraction" in [0-9][0-9]) ;; *) exit 91;; esac
            clock=$((whole * 100 + 1$fraction - 100))
        }
        read_clock
        beginning=$clock
        rounds=0
        while :; do
            /go/bin/go test -mod=vendor -buildvcs=false -count=1 -timeout=30s -json ./internal/core \
                > /work/output/core-tests.jsonl 2> /work/output/core-tests.stderr
            rounds=$((rounds + 1))
            read_clock
            test "$clock" -ge "$beginning"
            elapsed=$((clock - beginning))
            if test "$elapsed" -ge 30000; then break; fi
        done
        printf '%s %s\n' "$elapsed" "$rounds" > /work/output/core-duration
        ;;
    *) exit 91 ;;
esac
'''

WORKLOAD = r'''
set -efu
uid=
while IFS=: read -r key value; do
    if test "$key" = Uid; then
        # Keep the caller's fixed workload mode outside the UID parse scope.
        (set -- $value; test "$1" = 1000 && test "$2" = 1000)
        uid=1000
        break
    fi
done < /proc/self/status
test "$uid" = 1000
test ! -e /run/docker.sock
test ! -e /var/lib/incus/unix.socket
test ! -e /run/hacocoon/control.sock
trap 'exit 23' TERM
printf 'ready\n' > /work/output/ready
printf 'DETACHED-READY\n'
IFS= read -r release < /work/release
test "$release" = release
''' + CORE_WORKLOAD + r'''
printf 'uid=1000\ncompleted\n' > /work/output/artifact
printf 'DETACHED-DONE\n'
printf 'DETACHED-STDERR\n' >&2
exit 17
'''

WAIT_COMMAND = STAT_READER + r'''
read_stat /proc/1/stat 1 || exit 90
init_start=$start
read_stat /proc/$$/stat "$$" || exit 90
printf 'EXEC-IDENTITY %s %s %s\n' "$$" "$start" "$init_start"
exec /usr/local/bin/docker --host unix:///run/docker.sock wait "$1"
'''

# Ordinary exec serializes the Env lifecycle. This bounded native observer only
# reads the exact waiter's /proc identity while that exec owns the lock. It does
# not release it, signal a process, access Docker or change Environment state.
WAIT_OBSERVER = r'''
import os, sys
pid, expected, init, container = sys.argv[1:]
def start(value):
    with open('/proc/' + value + '/stat', 'rb') as source:
        data = source.read(4097)
    if len(data) > 4096 or not data.startswith((value + ' (').encode()):
        raise ValueError()
    fields = data.rsplit(b') ', 1)[1].split()
    if len(fields) < 20 or not fields[19].isdigit():
        raise ValueError()
    return fields[19].decode('ascii')
state = 'unknown'
try:
    if start('1') != init:
        state = 'environment_changed'
    elif start(pid) != expected:
        state = 'reused'
    else:
        with open('/proc/' + pid + '/cmdline', 'rb') as source:
            command = source.read(4097)
        executable = os.readlink('/proc/' + pid + '/exe')
        wanted = [b'/usr/local/bin/docker', b'--host', b'unix:///run/docker.sock', b'wait', container.encode('ascii'), b'']
        state = 'ready' if executable == '/usr/local/bin/docker' and command.split(b'\0') == wanted else 'present'
        if start(pid) != expected:
            state = 'reused'
    if start('1') != init:
        state = 'environment_changed'
except (OSError, ValueError, IndexError):
    state = 'unknown'
print(state)
'''

READ_FILE = r'''
import os, stat, sys
path, uid, wanted = sys.argv[1:]
with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as source:
    info = os.fstat(source.fileno())
    if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_uid != int(uid) or info.st_gid != int(uid):
        raise SystemExit(1)
    value = source.read(129)
    if len(value) != info.st_size or value != wanted.encode('ascii'):
        raise SystemExit(1)
sys.stdout.write(value.decode('ascii'))
'''

CORE_RECEIPT = r'''
import hashlib, json, os, re, stat, sys
directory = os.open(sys.argv[1], os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
try:
    owner = os.fstat(directory)
    if owner.st_uid != 1000 or owner.st_gid != 1000:
        raise SystemExit(1)
    values = {}
    for name, limit in (('core-duration', 128), ('core-tests.jsonl', 1024**2), ('core-tests.stderr', 4096)):
        descriptor = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory)
        with os.fdopen(descriptor, 'rb') as source:
            before = os.fstat(source.fileno())
            if (not stat.S_ISREG(before.st_mode) or before.st_nlink != 1
                    or before.st_uid != 1000 or before.st_gid != 1000 or before.st_size > limit):
                raise SystemExit(1)
            value = source.read(limit + 1)
            after = os.fstat(source.fileno())
            if (len(value) != before.st_size or before.st_size != after.st_size
                    or before.st_mtime_ns != after.st_mtime_ns or before.st_ctime_ns != after.st_ctime_ns):
                raise SystemExit(1)
            values[name] = value
    match = re.fullmatch(rb'([0-9]{5}) ([1-9][0-9]{0,5})\n', values['core-duration'])
    if not match or not 30000 <= int(match[1]) <= 42000 or values['core-tests.stderr']:
        raise SystemExit(1)
    rows = [json.loads(line) for line in values['core-tests.jsonl'].splitlines()]
    passed = sum(row.get('Action') == 'pass' and bool(row.get('Test')) for row in rows)
    if (not passed or not any(row.get('Action') == 'pass' and not row.get('Test') for row in rows)
            or any(row.get('Action') in ('fail', 'skip') for row in rows)):
        raise SystemExit(1)
    print(json.dumps({'elapsed_cs': int(match[1]), 'rounds': int(match[2]), 'core_passed': passed,
                      'core_sha256': hashlib.sha256(values['core-tests.jsonl']).hexdigest()}, sort_keys=True))
finally:
    os.close(directory)
'''


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate native field")
        result[key] = value
    return result


@dataclass(frozen=True)
class OwnedContainer:
    identity: str
    name: str
    role: str
    owner: str
    image: str
    path: str
    started: str = ""
    core_seconds: int = 0


def inspect_owned(raw, owned, running):
    """A rejected observation never supplies a replacement deletion target."""
    try:
        if (len(raw.encode('utf-8')) > 64 * 1024 or not ID.fullmatch(owned.identity)
                or owned.role not in ('complete', 'cancel', 'sentinel')
                or not re.fullmatch(r'[0-9a-f]{32}', owned.owner)
                or owned.name != 'haco-detached-' + owned.owner + '-' + owned.role
                or owned.path != '/workspace/detached-' + owned.owner + '/' + owned.role
                or not re.fullmatch(r'sha256:[0-9a-f]{64}', owned.image)
                or type(owned.core_seconds) is not int or owned.core_seconds not in (0, 300)
                or (owned.core_seconds and owned.role != 'complete')):
            raise ValueError()
        rows = json.loads(raw, object_pairs_hook=unique_object)
        if not isinstance(rows, list) or len(rows) != 1:
            raise ValueError()
        row = rows[0]
        config, host, state = row['Config'], row['HostConfig'], row['State']
        if (row['Id'] != owned.identity or row['Name'] != '/' + owned.name
                or row['Image'] != owned.image or type(row['RestartCount']) is not int or row['RestartCount'] != 0
                or config['Image'] != owned.image or config['User'] != '1000:1000'
                or config['Labels'] != {LABEL: owned.owner, ROLE_LABEL: owned.role}
                or host['NetworkMode'] != 'none' or host['ReadonlyRootfs'] is not True
                or host['Privileged'] is not False or host['AutoRemove'] is not False
                or host['RestartPolicy'] != {'Name': 'no', 'MaximumRetryCount': 0}
                or type(host['RestartPolicy']['MaximumRetryCount']) is not int
                or host['CapDrop'] != ['ALL']
                or host.get('CapAdd') not in (None, []) or host.get('Devices') not in (None, [])
                or host['SecurityOpt'] not in (['no-new-privileges'], ['no-new-privileges:true'])
                or state['Running'] is not running or state['Paused'] is not False
                or state['Restarting'] is not False or state['Dead'] is not False or state['OOMKilled'] is not False
                or state['Status'] != ('running' if running else 'exited')):
            raise ValueError()
        mounts = row['Mounts']
        wanted_mounts = [('/work', owned.path, True)]
        if owned.core_seconds:
            wanted_mounts += [('/src', CORE_SOURCE, False), ('/go', CORE_SDK, False)]
            if (config.get('WorkingDir') != '/src' or sorted(config.get('Env', [])) != sorted(CORE_ENV)
                    or type(host.get('Memory')) is not int or host['Memory'] != 2 * 1024**3
                    or type(host.get('PidsLimit')) is not int or host['PidsLimit'] != 256):
                raise ValueError()
        if len(mounts) != len(wanted_mounts):
            raise ValueError()
        for destination, source, writable in wanted_mounts:
            matching = [m for m in mounts if m.get('Destination') == destination]
            if (len(matching) != 1 or matching[0].get('Type') != 'bind'
                    or matching[0].get('Source') != source or matching[0].get('RW') is not writable):
                raise ValueError()
        started, code = state['StartedAt'], state['ExitCode']
        if (not isinstance(started, str) or not re.fullmatch(r'20[0-9]{2}-[0-9T:.-]+Z', started)
                or (owned.started and started != owned.started)
                or type(code) is not int or not 0 <= code <= 255):
            raise ValueError()
        return started, code
    except (KeyError, TypeError, ValueError, AttributeError, RecursionError):
        raise RuntimeError("detached container ownership or state was unconfirmed") from None


class DetachedFixture:
    def __init__(self, product, environment, project, runtime_ref, image, core_seconds=0):
        if (not os.path.isabs(product) or environment != 'packer-docker-verify'
                or not re.fullmatch(r'haco-packer-e2e-[0-9a-f]{16}', project)
                or runtime_ref != 'haco-' + environment
                or not re.fullmatch(r'sha256:[0-9a-f]{64}', image)
                or type(core_seconds) is not int or core_seconds not in (0, 300)):
            raise ValueError("invalid private Docker fixture input")
        self.product, self.environment, self.project, self.runtime_ref = product, environment, project, runtime_ref
        self.image, self.owner = image, secrets.token_hex(16)
        self.root = '/workspace/detached-' + self.owner
        self.core_seconds = core_seconds
        self.deadline = time.monotonic() + 120 + core_seconds
        self.callers_exited = {}
        self.core_receipt = {}
        self.phase = 'prepare'

    def invoke(self, *args, limit=65536, timeout=30):
        return run_product(self.product, 'exec', self.environment, '--', *args,
                           timeout=min(timeout, remaining(self.deadline)), limit=limit)

    def script(self, script, *args, **kwargs):
        return self.invoke('/bin/sh', '-ec', script, 'haco-detached-fixture', *args, **kwargs)

    def docker(self, *args, **kwargs):
        return self.invoke(DOCKER, '--host', SOCKET, *args, **kwargs)

    def inspect(self, owned, running):
        return inspect_owned(self.docker('container', 'inspect', owned.identity), owned, running)

    def read_file(self, path, uid, wanted):
        if self.invoke('python3', '-I', '-c', READ_FILE, path, str(uid), wanted, limit=128) != wanted:
            raise RuntimeError("detached artifact was not recovered exactly")

    def start(self, role):
        if role not in ('complete', 'cancel', 'sentinel'):
            raise ValueError('invalid detached role')
        name = 'haco-detached-' + self.owner + '-' + role
        path = self.root + '/' + role
        # A root-owned parent keeps the FIFO and receipt paths outside the
        # UID1000 output directory. Only this role's area is bound into Docker.
        self.script('test ! -e "$1"; install -d -m 0755 "$1"; install -d -m 0700 -o 1000 -g 1000 "$1/output"; mkfifo -m 0640 "$1/release"; chown 0:1000 "$1/release"', path)
        receipt = self.root + '/receipts/' + role + '.cid'
        seconds = self.core_seconds if role == 'complete' else 0
        extra = []
        if seconds:
            self.script('test -d "$1"; test ! -L "$1"; test -d "$2"; test ! -L "$2"; test -x "$2/bin/go"; install -d -m 0700 -o 1000 -g 1000 "$3/output/home" "$3/output/cache" "$3/output/tmp"', CORE_SOURCE, CORE_SDK, path)
            extra = ['--workdir', '/src', '--mount', 'type=bind,src=' + CORE_SOURCE + ',dst=/src,readonly',
                     '--mount', 'type=bind,src=' + CORE_SDK + ',dst=/go,readonly']
            for value in CORE_ENV:
                extra += ['--env', value]
        identity = self.docker('run', '--detach', '--pull', 'never', '--restart', 'no',
                               '--name', name, '--label', LABEL + '=' + self.owner,
                               '--label', ROLE_LABEL + '=' + role, '--cidfile', receipt,
                               '--network', 'none', '--read-only', '--cap-drop', 'ALL',
                               '--security-opt', 'no-new-privileges', '--user', '1000:1000',
                               '--memory', '2g' if seconds else '64m',
                               '--pids-limit', '256' if seconds else '16', '--cpus', '2' if seconds else '1',
                               '--mount', 'type=bind,src=' + path + ',dst=/work',
                               *extra, self.image, '/bin/sh', '-ec', WORKLOAD,
                               'haco-detached-workload', str(seconds), limit=128).strip()
        caller_exited = time.monotonic()
        if not ID.fullmatch(identity):
            raise RuntimeError("detached launch identity unavailable; retained for diagnosis")
        owned = OwnedContainer(identity, name, role, self.owner, self.image, path, core_seconds=seconds)
        started, _ = self.inspect(owned, True)
        owned = OwnedContainer(identity, name, role, self.owner, self.image, path, started, seconds)
        self.callers_exited[identity] = caller_exited
        # CID file is written before later validation, including a lost reply.
        self.read_file(receipt, 0, identity)
        ready_deadline = min(self.deadline, time.monotonic() + 15)
        while True:
            output = self.docker('logs', '--tail', '2', identity, limit=128)
            if output == 'DETACHED-READY\n':
                break
            if output:
                raise RuntimeError('detached workload readiness output changed')
            self.inspect(owned, True)
            time.sleep(min(.05, remaining(ready_deadline)))
        self.read_file(path + '/output/ready', 1000, 'ready\n')
        return owned

    def cancel_waiter(self, owned):
        self.inspect(owned, True)
        process = subprocess.Popen([self.product, 'exec', self.environment, '--', '/bin/sh', '-ec',
                                    WAIT_COMMAND, 'haco-detached-wait', owned.identity],
                                   stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0)
        try:
            identity = read_identity(process, min(self.deadline, time.monotonic() + 30))
            readiness = min(self.deadline, time.monotonic() + 15)
            while True:
                observed = run_product('incus', 'exec', self.runtime_ref, '--project', self.project, '--force-noninteractive',
                                       '--', 'python3', '-I', '-c', WAIT_OBSERVER, *identity, owned.identity,
                                       timeout=min(10, remaining(readiness)), limit=32)
                if observed == 'ready\n':
                    break
                if observed != 'present\n' or process.poll() is not None:
                    raise RuntimeError("exact Docker waiter did not become ready")
                time.sleep(min(.05, remaining(readiness)))
            deadline = min(self.deadline, time.monotonic() + 30)
            process.send_signal(signal.SIGINT)
            process.wait(timeout=remaining(deadline))
            if process.returncode != 130:
                raise RuntimeError("Docker wait caller did not preserve cancellation exit 130")
            while True:
                state = self.script(OBSERVE_COMMAND, *identity, timeout=remaining(deadline), limit=32)
                if state in ('absent\n', 'reused\n'):
                    break
                if state not in ('present\n', 'zombie\n'):
                    raise RuntimeError("Docker waiter termination or Environment identity unknown")
                time.sleep(min(.05, remaining(deadline)))
        finally:
            cleanup_process(process, sys.exc_info()[1])
        self.inspect(owned, True)

    def complete(self, owned):
        self.inspect(owned, True)
        self.script('printf "release\\n" > "$1/release"', owned.path)
        if owned.core_seconds:
            self.await_core_completion(owned)
        if self.docker('wait', owned.identity, limit=16) != '17\n':
            raise RuntimeError("detached workload exit code changed")
        if self.inspect(owned, False)[1] != 17:
            raise RuntimeError("detached workload state did not retain exit 17")
        error_file = self.root + '/receipts/' + owned.role + '.stderr'
        output = self.script('umask 077; set -C; /usr/local/bin/docker --host unix:///run/docker.sock logs --tail 3 "$1" 2> "$2"', owned.identity, error_file, limit=128)
        if output != 'DETACHED-READY\nDETACHED-DONE\n':
            raise RuntimeError("detached stdout changed")
        self.read_file(error_file, 0, 'DETACHED-STDERR\n')
        self.read_file(owned.path + '/output/artifact', 1000, 'uid=1000\ncompleted\n')

    def await_core_completion(self, owned):
        # Every probe is a separate ordinary CLI call; none waits for five
        # minutes or replaces the exact container with a newly discovered one.
        while True:
            raw = self.docker('container', 'inspect', owned.identity)
            rows = json.loads(raw, object_pairs_hook=unique_object)
            running = rows[0]['State']['Running']
            if type(running) is not bool:
                raise RuntimeError('detached core state unavailable')
            inspect_owned(raw, owned, running)
            if not running:
                break
            time.sleep(min(1, remaining(self.deadline)))
        after_caller_ms = int((time.monotonic() - self.callers_exited[owned.identity]) * 1000)
        if after_caller_ms < 300000:
            raise RuntimeError('detached core work ended before the caller-lifetime interval')
        raw = self.invoke('python3', '-I', '-c', CORE_RECEIPT, owned.path + '/output', limit=512)
        observed = json.loads(raw, object_pairs_hook=unique_object)
        if (set(observed) != {'elapsed_cs', 'rounds', 'core_passed', 'core_sha256'}
                or any(type(observed[k]) is not int for k in ('elapsed_cs', 'rounds', 'core_passed'))
                or not 30000 <= observed['elapsed_cs'] <= 42000
                or not 1 <= observed['rounds'] <= 999999 or not 1 <= observed['core_passed'] <= 999999
                or not isinstance(observed['core_sha256'], str) or not ID.fullmatch(observed['core_sha256'])):
            raise RuntimeError('detached core receipt unavailable')
        self.core_receipt = dict(observed, after_caller_ms=after_caller_ms)

    def stop(self, owned):
        self.inspect(owned, True)
        if self.docker('stop', '--timeout', '5', owned.identity, limit=128).strip() != owned.identity:
            raise RuntimeError("exact detached stop result was unconfirmed")
        code = self.inspect(owned, False)[1]
        if code not in (23, 137) or self.docker('wait', owned.identity, limit=16) != str(code) + '\n':
            raise RuntimeError("detached stop exit was unconfirmed")
        self.read_file(owned.path + '/output/ready', 1000, 'ready\n')
        return code

    def remove(self, owned):
        self.inspect(owned, False)
        if self.docker('rm', owned.identity, limit=128).strip() != owned.identity:
            raise RuntimeError("detached removal was unconfirmed")
        if self.docker('container', 'ls', '--all', '--quiet', '--no-trunc', '--filter', 'id=' + owned.identity, limit=128):
            raise RuntimeError("owned Docker container remains after removal")

    def verify(self):
        self.script('test ! -e "$1"; install -d -m 0755 "$1"; install -d -m 0700 "$1/receipts"', self.root)
        self.phase = 'launch_complete'
        completed = self.start('complete')
        self.phase = 'launch_cancel'
        canceled = self.start('cancel')
        self.phase = 'launch_sentinel'
        sentinel = self.start('sentinel')
        self.phase = 'waiter_cancel'
        self.cancel_waiter(canceled)
        self.inspect(sentinel, True)
        self.phase = 'recover_complete'
        self.complete(completed)
        self.phase = 'cancel_container'
        stopped_code = self.stop(canceled)
        self.inspect(sentinel, True)
        self.read_file(completed.path + '/output/artifact', 1000, 'uid=1000\ncompleted\n')
        self.phase = 'recover_sentinel'
        self.complete(sentinel)
        self.phase = 'cleanup'
        for owned in (completed, canceled, sentinel):
            self.remove(owned)
        # Failed or unknown state intentionally stays in the parent's owned Env;
        # no name-based fallback, prune, retry, forced rm or service restart.
        self.phase = 'complete'
        result = {'state': 'succeeded', 'phase': self.phase,
                'completed_exit_code': 17, 'waiter_cancel_exit_code': 130,
                'stopped_exit_code': stopped_code, 'artifacts_recovered': 2,
                'containers_removed': 3, 'workload_uid': 1000, 'ai_inferences': 0}
        if self.core_seconds:
            result['core_work'] = self.core_receipt
        return result


def main(args):
    fixture = None
    try:
        if (len(args) not in (5, 6) or (len(args) == 6 and args[5] != 'core-300')
                or os.geteuid() != 0):
            raise ValueError("private Packer fixture arguments and runner ownership required")
        fixture = DetachedFixture(*args[:5], core_seconds=300 if len(args) == 6 else 0)
        print(json.dumps(fixture.verify(), sort_keys=True))
        return 0
    except (Exception, KeyboardInterrupt):
        # Never expose native output, paths, private IDs or subprocess argv.
        print(json.dumps({'state': 'failed', 'phase': fixture.phase if fixture else 'prepare'}))
        return 1


if __name__ == '__main__':
    raise SystemExit(main(sys.argv[1:]))
