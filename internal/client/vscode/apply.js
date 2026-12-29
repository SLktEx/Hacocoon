// Executed only inside the Env by the matching VS Code Server's Node runtime.
// Input is data on stdin. Nothing from the guest is executed on the Host.
const fs = require('fs');
const cp = require('child_process');
const crypto = require('crypto');
const path = require('path');
const C = fs.constants;
const marker = '// Hacocoon managed keys: ';
const fingerprint = value => crypto.createHash('sha256').update(JSON.stringify(value)).digest('hex');

function directory(parent, name) {
  const child = `/proc/self/fd/${parent}/${name}`;
  try { fs.mkdirSync(child, {mode: 0o700}); } catch (e) { if (e.code !== 'EEXIST') throw e; }
  return fs.openSync(child, C.O_RDONLY | C.O_DIRECTORY | C.O_NOFOLLOW);
}
function readFile(parent, name) {
  let fd;
  try { fd = fs.openSync(`/proc/self/fd/${parent}/${name}`, C.O_RDONLY | C.O_NOFOLLOW | C.O_NONBLOCK); }
  catch (e) { if (e.code === 'ENOENT') return null; throw e; }
  try {
    const st = fs.fstatSync(fd);
    if (!st.isFile() || st.nlink !== 1 || st.size > 2 * 1024 * 1024) throw new Error('unsafe file');
    return fs.readFileSync(fd, 'utf8');
  } finally { fs.closeSync(fd); }
}
function personalSettings(old) {
  let body = old, ownership = {};
  if (body?.startsWith(marker)) {
    const newline = body.indexOf('\n');
    ownership = JSON.parse(body.slice(marker.length, newline)); body = body.slice(newline + 1);
    if (!ownership || typeof ownership !== 'object') throw new Error('invalid ownership');
  }
  const current = body?.trim() ? JSON.parse(body) : {};
  if (!current || typeof current !== 'object' || Array.isArray(current)) throw new Error('invalid settings');
  removeManagedKeys(current, ownership);
  return current;
}

function removeManagedKeys(current, ownership) {
  if (Array.isArray(ownership)) {
    // Legacy markers contain keys only.
    if (ownership.some(k => typeof k !== 'string')) throw new Error('invalid ownership');
    for (const k of ownership) delete current[k];
  } else {
    for (const [k, hash] of Object.entries(ownership)) {
      if (Object.hasOwn(current, k) && fingerprint(current[k]) === hash) delete current[k];
    }
  }
}

function mergeSettings(old, desired) {
  const current = personalSettings(old);
  const managed = Object.create(null);
  // defineProperty treats __proto__ as a setting name, never as a prototype.
  for (const [k, v] of Object.entries(desired)) {
    if (Object.hasOwn(current, k)) {
      if (!require('node:util').isDeepStrictEqual(current[k], v)) throw new Error('personal setting conflict');
      continue; // Equal personal settings are never adopted.
    }
    managed[k] = fingerprint(v);
    Object.defineProperty(current, k, {value: v, enumerable: true, configurable: true, writable: true});
  }
  if (!Object.keys(managed).length && !old?.startsWith(marker)) return old;
  const next = marker + JSON.stringify(managed) + '\n' + JSON.stringify(current, null, 2) + '\n';
  if (Buffer.byteLength(next) > 2 * 1024 * 1024) throw new Error('settings too large');
  return next;
}

function settings(home, desired) {
  const handles = [];
  try {
    let fd = fs.openSync(home, C.O_RDONLY | C.O_DIRECTORY | C.O_NOFOLLOW); handles.push(fd);
    for (const name of ['.vscode-server', 'data', 'Machine']) { fd = directory(fd, name); handles.push(fd); }
    const old = readFile(fd, 'settings.json');
    const next = mergeSettings(old, desired);
    if (next === old) return;
    const temp = `/proc/self/fd/${fd}/.haco-${crypto.randomBytes(16).toString('hex')}`;
    const file = fs.openSync(temp, C.O_WRONLY | C.O_CREAT | C.O_EXCL, 0o600);
    try {
      try {
        fs.writeFileSync(file, next);
        fs.fsyncSync(file);
      } finally {
        fs.closeSync(file);
      }
      if (readFile(fd, 'settings.json') !== old) throw new Error('settings changed');
      fs.renameSync(temp, `/proc/self/fd/${fd}/settings.json`);
    } catch (error) {
      fs.rmSync(temp, {force: true});
      throw error;
    }
    fs.fsyncSync(fd);
  } finally { for (const fd of handles.reverse()) fs.closeSync(fd); }
}

function apply(input) {
  const plan = JSON.parse(input);
  if (!plan.settings || typeof plan.settings !== 'object' || Array.isArray(plan.settings) || !Array.isArray(plan.install)) throw new Error('invalid plan');
  const home = require('os').homedir();
  // Serialize Hacocoon applications with an OS-owned advisory lock in the caller.
  settings(home, plan.settings);
  const server = path.dirname(process.execPath);
  const cli = path.join(server, 'out', 'server-main.js');
  function run(args) {
    const r = cp.spawnSync(process.execPath, [cli, '--server-data-dir', path.join(home, '.vscode-server'), ...args], {
      encoding: 'utf8', timeout: 120000, maxBuffer: 2 * 1024 * 1024,
      stdio: ['ignore', 'pipe', 'pipe']
    });
    if (r.error || r.status !== 0) throw new Error('extension CLI failed');
    return r.stdout;
  }
  const installed = () => new Set(run(['--list-extensions', '--show-versions']).split(/\r?\n/).map(s => s.trim().toLowerCase()));
  const before = plan.install.length ? installed() : new Set();
  for (const e of plan.install) {
    if (!/^[a-z0-9][a-z0-9-]*\.[a-z0-9][a-z0-9-]*$/.test(e.id) || !/^\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.+-]+)?$/.test(e.version)) throw new Error('invalid extension');
    if (before.has(`${e.id}@${e.version}`.toLowerCase())) continue;
    const args = ['--install-extension', `${e.id}@${e.version}`, '--do-not-include-pack-dependencies', '--do-not-sync'];
    if (e.preRelease) args.push('--pre-release');
    run(args);
  }
  if (plan.install.length) {
    const actual = installed();
    if (plan.install.some(e => !actual.has(`${e.id}@${e.version}`.toLowerCase()))) throw new Error('extension version mismatch');
  }
  process.stdout.write('haco-vscode-applied\n');
}

function lockedApply(input) {
  if (process.argv[1] === 'locked') return apply(input);
  const home = fs.openSync(require('os').homedir(), C.O_RDONLY | C.O_DIRECTORY | C.O_NOFOLLOW);
  let dir, lock;
  try {
    dir = directory(home, '.vscode-server');
    lock = fs.openSync(`/proc/self/fd/${dir}/.haco-apply.lock`, C.O_RDWR | C.O_CREAT | C.O_NOFOLLOW | C.O_NONBLOCK, 0o600);
    const st = fs.fstatSync(lock);
    if (!st.isFile() || st.nlink !== 1) throw new Error('unsafe lock');
    const r = cp.spawnSync('/usr/bin/flock', ['-x', '-w', '120', '/proc/self/fd/3', process.execPath, '-e', process._eval, 'locked'], {
      input, encoding: 'utf8', timeout: 14 * 60 * 1000, maxBuffer: 8192,
      stdio: ['pipe', 'pipe', 'pipe', lock]
    });
    if (r.error || r.status !== 0 || r.stdout !== 'haco-vscode-applied\n') throw new Error('application failed');
    process.stdout.write(r.stdout);
  } finally {
    if (lock !== undefined) fs.closeSync(lock);
    if (dir !== undefined) fs.closeSync(dir);
    fs.closeSync(home);
  }
}

let input = '';
process.stdin.setEncoding('utf8');
process.stdin.on('data', chunk => { input += chunk; if (Buffer.byteLength(input) > 2 * 1024 * 1024) process.exit(1); });
process.stdin.on('end', () => {
  try { lockedApply(input); } catch (_) { process.stderr.write('VS Code configuration or extension installation failed inside the Env\n'); process.exitCode = 1; }
});
