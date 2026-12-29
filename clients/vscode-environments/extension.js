'use strict';

const { execFile } = require('node:child_process');
const { homedir } = require('node:os');
const { win32 } = require('node:path');
const execute = require('node:util').promisify(execFile);

// Pin the local installation for the entire selection. Preserve desktop PATH,
// HOME and WSL interop for editor discovery, never use a workspace cwd or shell.
function launcher(vscode, platform = process.platform, env = process.env, run = execute) {
  const cli = '/usr/local/bin/haco';
  let file = cli;
  let prefix = [];
  if (platform === 'win32') {
    const distro = vscode.workspace.getConfiguration('hacocoon.environments')
      .inspect('wslDistribution')?.globalValue ?? 'Hacocoon';
    if (typeof distro !== 'string' || !/^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/.test(distro) ||
        !/^[A-Za-z]:\\[^\r\n]+$/.test(env.SystemRoot)) throw new Error('Invalid Windows installation');
    file = win32.join(env.SystemRoot, 'System32', 'wsl.exe');
    prefix = ['--distribution', distro, '--cd', '~', '--exec', cli];
  } else if (platform !== 'linux') throw new Error('Unsupported platform');
  return async (...args) => {
    const { stdout } = await run(file, [...prefix, ...args], {
      cwd: homedir(), shell: false, windowsHide: true, maxBuffer: 8 * 1024 * 1024,
      timeout: args[0] === 'open' ? 900000 : 60000
    });
    if (args[0] !== 'open') return JSON.parse(stdout);
  };
}

function selection({ name, workspace, access_mode, runtime_ref, created_at }) {
  const id = workspace.id;
  if (typeof name !== 'string' || !/^[a-z0-9][a-z0-9-]{0,56}$/.test(name) ||
      !['ro', 'rw'].includes(access_mode) ||
      ![id, runtime_ref, created_at].every(s => typeof s === 'string' && s && !/[\p{Cc}\p{Cf}]/u.test(s))) {
    throw new Error('Invalid Environment identity');
  }
  return Buffer.from(JSON.stringify({ name, runtime_ref, created_at, workspace: { id }, access_mode })).toString('base64url');
}

async function choices(haco) {
  const list = await haco('env', 'list', '--json') ?? [];
  const items = list.map(env => ({
    label: env.name, detail: 'Workspace: ' + env.workspace.id.replaceAll('$(', String.raw`\$(`), token: selection(env)
  }));
  // Status is advisory. Bound simultaneous WSL launches and ignore stale observations.
  const queue = items.entries();
  async function inspect() {
    for (const [index, item] of queue) {
      let state = 'unknown';
      try {
        const status = await haco('env', 'status', '--json', item.label);
        if (selection(status.environment) !== item.token) {
          item.stale = true;
          state = 'changed';
        } else if (['running', 'stopped'].includes(status.state)) {
          state = status.state;
        }
      } catch { /* The controller still verifies identity on open. */ }
      item.description = state + (list[index].access_mode === 'ro' ? ' · read-only' : ' · read-write');
    }
  }
  await Promise.all(Array.from({ length: Math.min(4, list.length) }, inspect));
  return items;
}

function command(vscode, localUI, createLauncher = launcher) {
  const { window, workspace } = vscode;
  const progress = (title, task) => window.withProgress({ location: vscode.ProgressLocation.Notification, title }, task);
  let busy = false;
  return async () => {
    if (busy) return;
    if (!localUI || vscode.env.uiKind !== vscode.UIKind.Desktop || !workspace.isTrusted) {
      void window.showWarningMessage('Open Hacocoon from a trusted desktop VS Code window.');
      return;
    }
    busy = true;
    let failure = 'Cannot list Hacocoon Environments. Check the installation and WSL distribution, then run haco env list --json.';
    try {
      const haco = createLauncher(vscode);
      const items = await progress('Hacocoon: Loading Environments', () => choices(haco));
      if (!items.length) {
        void window.showInformationMessage('No Hacocoon Environments. Create an Environment first.');
        return;
      }
      const picked = await window.showQuickPick(items, {
        title: 'Hacocoon: Open Environment', matchOnDescription: true, matchOnDetail: true
      });
      if (!picked || !workspace.isTrusted) return;
      if (picked.stale) {
        void window.showWarningMessage('This Environment changed. Open the list again to select its replacement.');
        return;
      }
      failure = 'Cannot open ' + picked.label + '. Refresh the selection and check haco doctor and haco approve --list.';
      await progress('Hacocoon: Opening ' + picked.label, () => haco('open', '--selection=' + picked.token));
    } catch (error) {
      // Only recognize fixed CLI diagnostics. Never display captured SSH output.
      const diagnostic = typeof error?.stderr === 'string' ? error.stderr : '';
      if (diagnostic.includes('editor launched but configuration was not confirmed')) {
        failure = 'VS Code started. Remote settings or extensions could not be confirmed. Check Remote-SSH, personal settings conflicts and Marketplace access, then reopen.';
      } else if (diagnostic.includes('extension resolution failed before launch')) {
        failure = 'Check Marketplace access and extension version policy, then reopen the Environment.';
      } else if (diagnostic.includes('cannot verify all Workspace mounts')) {
        failure = 'Check all repository mounts and conflicts in /root/.haco-vscode, then reopen the Environment.';
      }
      void window.showErrorMessage(failure);
    } finally {
      busy = false;
    }
  };
}

function activate(context) {
  const vscode = require('vscode');
  context.subscriptions.push(vscode.commands.registerCommand('hacocoon.openEnvironment',
    command(vscode, context.extension.extensionKind === vscode.ExtensionKind.UI)));
}

module.exports = { activate, command, launcher };
