//go:build linux

package incus

// An explicit custom developer prerequisite, added only to a new context. The
// shipped default recipe and the earlier shipped-Base acceptance stay unchanged.
const gitHandoverProvision = `
# This custom developer Base explicitly includes local Git tooling.
apt-get update
apt-get install -y --no-install-recommends git
git --version >/dev/null
rm -rf /var/lib/apt/lists/*
`

// Only public executables and their shared libraries from the custom Base enter
// this offline image: no home, Git configuration, SSH keys or host credentials.
const gitHandoverImageArchive = `
import os, stat, subprocess, sys, tarfile
paths = {'/bin/sh', '/usr/bin/git'}
expected_owner = int(sys.argv[2])
environment = {'PATH': '/usr/bin:/bin', 'LC_ALL': 'C'}
for executable in tuple(paths):
    value = subprocess.check_output(['ldd', executable], env=environment, text=True, timeout=10)
    if len(value) > 16384 or 'not found' in value:
        raise SystemExit('public Git dependency unavailable')
    for item in value.split():
        if item.startswith('/'):
            if not item.startswith(('/lib/', '/lib64/', '/usr/lib/')):
                raise SystemExit('unexpected public library location')
            paths.add(item)
if len(paths) > 128:
    raise SystemExit('too many public Git dependencies')
total = 0
with tarfile.open(sys.argv[1], 'x', dereference=True) as archive:
    for path in sorted(paths):
        info = os.stat(path)
        total += info.st_size
        if not stat.S_ISREG(info.st_mode) or info.st_uid != expected_owner or info.st_size < 1 or total > 128 * 1024 * 1024:
            raise SystemExit('public Git runtime is unavailable or oversized')
        archive.add(path, arcname=path.lstrip('/'), recursive=False)
`

const gitHandoverActor = `
set -efu
root=$1
expected_uid=$2
phase=$3
actual_uid=
actual_gid=
while IFS=: read -r key value; do
    if test "$key" = Uid; then
        set -- $value
        test "$1" = "$expected_uid" && test "$2" = "$expected_uid"
        actual_uid=$2
    fi
    if test "$key" = Gid; then
        set -- $value
        test "$1" = "$expected_uid" && test "$2" = "$expected_uid"
        actual_gid=$2
    fi
done < /proc/self/status
test "$actual_uid" = "$expected_uid"
test "$actual_gid" = "$expected_uid"
test ! -e /run/docker.sock
test ! -e /var/lib/incus/unix.socket
test ! -e /run/hacocoon/control.sock
test ! -e /var/lib/packer-fixture.sock
cd "$root/repo"
git_local() {
    git --no-pager -c credential.helper= -c core.hooksPath=/dev/null \
        -c commit.gpgsign=false -c user.name=HacocoonFixture \
        -c user.email=fixture@example.invalid "$@"
}
write_tool() {
    printf 'printf %s\n' "$1" > calc.sh
    printf 'test "$(/bin/sh calc.sh)" = %s\n' "$1" > test.sh
}
check_tool() {
    test "$(/bin/sh calc.sh)" = "$1"
    /bin/sh -eu test.sh
}
case "$phase" in
    a0)
        test ! -e .git
        git_local init --quiet --initial-branch=handover --object-format=sha1 --template=
        write_tool one
        git_local add calc.sh test.sh
        git_local commit --quiet -m initial
        write_tool two
        printf 'A\n' > notes.txt
        printf 'shared-cache\n' > "$root/cache/sentinel"
        printf 'private-home\n' > "$root/home/sentinel"
        check_tool two
        ;;
    b0)
        test "$(git_local branch --show-current)" = handover
        test "$(git_local status --porcelain=v1)" = ' M calc.sh
 M test.sh
?? notes.txt'
        test "$(git_local remote)" = ''
        test "$(git_local show HEAD:calc.sh)" = "printf one"
        test "$(git_local hash-object calc.sh)" != "$(git_local rev-parse HEAD:calc.sh)"
        test "$(while IFS= read -r line; do printf '%s\n' "$line"; done < notes.txt)" = A
        check_tool two
        write_tool three
        printf 'B\n' >> notes.txt
        check_tool three
        ;;
    a1)
        check_tool three
        write_tool four
        printf 'A\n' >> notes.txt
        check_tool four
        ;;
    b1)
        check_tool four
        printf 'B\n' >> notes.txt
        ;;
    resumed)
        check_tool four
        test "$(git_local branch --show-current)" = handover
        printf 'continued\n' >> notes.txt
        check_tool four
        ;;
    *) exit 91 ;;
esac
test "$(git_local remote)" = ''
printf 'ACTOR_OK\n'
`

// The management-side reader never follows workspace links or exposes contents.
// Its fixed files must still be single-link UID/GID 1000 files. Parent openat
// traversal rejects symlinked components and unexpected owners. Measurements run
// after sequential actors finish; concurrent directory renames are not covered.
const gitHandoverFiles = `
import hashlib, json, os, stat, sys
root, uid, gid, root_uid = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4])
files = ('repo/.git/HEAD', 'repo/.git/config', 'repo/.git/index',
         'repo/calc.sh', 'repo/test.sh', 'repo/notes.txt',
         'home/sentinel', 'cache/sentinel')
result = {}
descriptor = os.open(root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
try:
    info = os.fstat(descriptor)
    if info.st_uid != root_uid or info.st_mode & 0o022:
        raise SystemExit('workspace root ownership changed')
    for name in files:
        current = os.dup(descriptor)
        try:
            parts = name.split('/')
            for part in parts[:-1]:
                opened = os.open(part, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=current)
                os.close(current)
                current = opened
                info = os.fstat(current)
                if info.st_uid != uid or info.st_gid != gid or info.st_mode & 0o022:
                    raise SystemExit('workspace directory owner changed')
            opened = os.open(parts[-1], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=current)
            with os.fdopen(opened, 'rb') as source:
                before = os.fstat(source.fileno())
                if (not stat.S_ISREG(before.st_mode) or before.st_nlink != 1
                        or before.st_uid != uid or before.st_gid != gid
                        or before.st_mode & 0o022 or not 0 < before.st_size <= 65536):
                    raise SystemExit('workspace file owner or bound changed')
                value = source.read(65537)
                after = os.fstat(source.fileno())
                if (len(value) != before.st_size
                        or (before.st_dev, before.st_ino, before.st_size, before.st_uid, before.st_gid, before.st_mode, before.st_nlink, before.st_mtime_ns, before.st_ctime_ns)
                        != (after.st_dev, after.st_ino, after.st_size, after.st_uid, after.st_gid, after.st_mode, after.st_nlink, after.st_mtime_ns, after.st_ctime_ns)):
                    raise SystemExit('workspace file changed while observing')
                result[name] = hashlib.sha256(value).hexdigest()
        finally:
            os.close(current)
finally:
    os.close(descriptor)
print(json.dumps(result, sort_keys=True))
`

// This fixed read-only projection checks the full Docker identity before any
// lifecycle mutation. Capture is private and read-bounded; raw inspect data and
// exception text never enter the test transcript.
const gitHandoverInspect = `
import json, re, subprocess, sys, tempfile
identity, name, owner, image, path, running = sys.argv[1:]
if (not re.fullmatch('[0-9a-f]{64}', identity)
        or not re.fullmatch('[0-9a-f]{32}', owner)
        or name != 'haco-git-' + owner or path != '/workspace/git-' + owner
        or not re.fullmatch('sha256:[0-9a-f]{64}', image) or running not in ('0', '1')):
    raise SystemExit('invalid fixed container identity')
def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError()
        result[key] = value
    return result
with tempfile.TemporaryFile() as output:
    result = subprocess.run(['/usr/local/bin/docker', '--host', 'unix:///run/docker.sock',
                             'container', 'inspect', identity], stdout=output,
                            stderr=subprocess.DEVNULL, timeout=10)
    output.seek(0)
    raw = output.read(65537)
if result.returncode or len(raw) > 65536:
    raise SystemExit('container inspection unavailable')
rows = json.loads(raw, object_pairs_hook=unique)
if not isinstance(rows, list) or len(rows) != 1:
    raise SystemExit('container inspection ambiguous')
row = rows[0]
config, host, state = row['Config'], row['HostConfig'], row['State']
expected_env = {
    'PATH=/usr/bin:/bin', 'HOME=/work/home', 'XDG_CONFIG_HOME=/work/home',
    'XDG_CACHE_HOME=/work/cache', 'TMPDIR=/work/tmp', 'LC_ALL=C',
    'GIT_CONFIG_NOSYSTEM=1', 'GIT_CONFIG_SYSTEM=/dev/null', 'GIT_CONFIG_GLOBAL=/dev/null',
    'GIT_TERMINAL_PROMPT=0', 'GIT_OPTIONAL_LOCKS=0',
    'GIT_AUTHOR_DATE=2000-01-01T00:00:00Z', 'GIT_COMMITTER_DATE=2000-01-01T00:00:00Z',
}
if (row['Id'] != identity or row['Name'] != '/' + name or row['Image'] != image
        or type(row['RestartCount']) is not int or row['RestartCount'] != 0
        or config['Image'] != image or config['User'] != '1000:1000'
        or config['WorkingDir'] != '/work/repo' or config['OpenStdin'] is not True
        or config['Labels'] != {'org.hacocoon.git-handover': owner}
        or len(config['Env']) != len(expected_env) or set(config['Env']) != expected_env
        or host['NetworkMode'] != 'none' or host['ReadonlyRootfs'] is not True
        or host['Privileged'] is not False or host['AutoRemove'] is not False
        or host['RestartPolicy'] != {'Name': 'no', 'MaximumRetryCount': 0}
        or type(host['RestartPolicy']['MaximumRetryCount']) is not int
        or host['CapDrop'] != ['ALL'] or host.get('CapAdd') not in (None, [])
        or host.get('Devices') not in (None, [])
        or host['SecurityOpt'] not in (['no-new-privileges'], ['no-new-privileges:true'])
        or state['Running'] is not (running == '1') or state['Paused'] is not False
        or state['Restarting'] is not False or state['Dead'] is not False
        or state['OOMKilled'] is not False
        or state['Status'] != ('running' if running == '1' else 'exited')):
    raise SystemExit('container identity or safety boundary changed')
mounts = row['Mounts']
if (len(mounts) != 1 or mounts[0]['Type'] != 'bind' or mounts[0]['Source'] != path
        or mounts[0]['Destination'] != '/work' or mounts[0]['RW'] is not True):
    raise SystemExit('container workspace mount changed')
created, started = row['Created'], state['StartedAt']
if any(not isinstance(value, str) or not re.fullmatch(r'20[0-9]{2}-[0-9T:.-]+Z', value)
       for value in (created, started)):
    raise SystemExit('container lifetime identity unavailable')
print(json.dumps({'created': created, 'started': started}, sort_keys=True))
`
