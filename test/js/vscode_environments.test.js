'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { command, launcher } = require('../../clients/vscode-environments/extension');

const env = {
  name: 'dev', runtime_ref: 'incus:one', created_at: '2026-01-01T00:00:00.123456789Z',
  workspace: { id: 'work' }, access_mode: 'ro'
};

function fixture(list = [env], stderr) {
  const calls = [], messages = [];
  const show = message => messages.push(message);
  const vscode = {
    env: { uiKind: 1 }, UIKind: { Desktop: 1 }, workspace: { isTrusted: true },
    ProgressLocation: { Notification: 1 },
    window: {
      withProgress: (_, task) => task(), showQuickPick: items => items[0],
      showWarningMessage: show, showErrorMessage: show, showInformationMessage: show
    }
  };
  const run = command(vscode, true, () => async (...args) => {
    calls.push(args);
    if (args[1] === 'list') return list;
    if (args[1] === 'status') return { environment: env, state: 'stopped' };
    if (args[0] === 'open') throw Object.assign(new Error('secret'), {stderr});
  });
  return { vscode, run, calls, messages };
}

test('opens only a pinned Quick Pick identity once, preserving full timestamp and recovering from failure', async () => {
  const { vscode, run, calls, messages } = fixture();
  let item;
  vscode.window.showQuickPick = items => (item = items[0]);
  await Promise.all([run('attacker'), run()]);
  assert.equal(item.description, 'stopped · read-only');
  assert.equal(item.detail, 'Workspace: work');
  assert.deepEqual(calls, [
    ['env', 'list', '--json'], ['env', 'status', '--json', 'dev'],
    ['open', '--selection=' + Buffer.from(JSON.stringify(env)).toString('base64url')]
  ]);
  assert.doesNotMatch(messages.join(), /secret/);
  await run();
  assert.equal(messages.length, 2);
});

test('empty list, untrusted window, option injection and cancellation never launch', async () => {
  for (const list of [[], null, [{ ...env, name: '--new' }], [env]]) {
    const { vscode, run, calls } = fixture(list);
    vscode.workspace.isTrusted = false;
    await run();
    assert.equal(calls.length, 0);
    vscode.workspace.isTrusted = true;
    vscode.window.showQuickPick = () => undefined;
    await run();
    assert.equal(calls.some(args => args[0] === 'open'), false);
    if (list?.[0] !== env) assert.equal(calls.length, 1);
  }
});

test('a same-name replacement between list and status cannot become the selection', async () => {
  const { run, calls, messages } = fixture([{ ...env, runtime_ref: 'incus:old' }]);
  await run();
  assert.match(messages[0], /changed/);
  assert.equal(calls.length, 2);
});

test('Windows and Linux use fixed local executables and ignore workspace settings', async () => {
  const vscode = { workspace: { getConfiguration: () => ({ inspect: () => ({ workspaceValue: 'evil' }) }) } };
  const capture = async (file, args, options) => {
    assert.equal(options.shell, false);
    return { stdout: JSON.stringify([file, ...args]) };
  };
  const windows = launcher(vscode, 'win32', { SystemRoot: 'C:\\Windows' }, capture);
  assert.deepEqual(await windows('env', 'list', '--json'), [
    'C:\\Windows\\System32\\wsl.exe', '--distribution', 'Hacocoon', '--cd', '~', '--exec',
    '/usr/local/bin/haco', 'env', 'list', '--json'
  ]);
  assert.deepEqual(await launcher(vscode, 'linux', {}, capture)('env', 'list', '--json'),
    ['/usr/local/bin/haco', 'env', 'list', '--json']);
});

test('reports the failure stage without publishing raw CLI output', async () => {
  for (const [detail, hint] of [
    ['editor launched but configuration was not confirmed', /VS Code started/],
    ['cannot verify all Workspace mounts', /repository mounts/],
    ['extension resolution failed before launch', /version policy/]
  ]) {
    const { run, messages } = fixture([env], detail + ' secret');
    await run();
    assert.match(messages[0], hint);
    assert.doesNotMatch(messages[0], /secret/);
  }
});
