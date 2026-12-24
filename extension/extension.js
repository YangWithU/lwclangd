'use strict';

const vscode = require('vscode');
const fs = require('fs');
const path = require('path');
const { execFile } = require('child_process');

const BUNDLED_BINARIES = {
  'win32-x64': 'bin/lwclangd-windows-amd64.exe',
  'linux-x64': 'bin/lwclangd-linux-amd64',
};

const BUILD_INPUTS = ['compile_commands.json', 'GNUmakefile', 'makefile', 'Makefile'];
const RESTART_DEBOUNCE_MS = 300;

let activeController;

function config() {
  return vscode.workspace.getConfiguration('lwclangd');
}

function primaryWorkspaceRoot() {
  const folders = vscode.workspace.workspaceFolders || [];
  for (let i = 0; i < folders.length; i += 1) {
    if (folders[i].uri.scheme === 'file') {
      return folders[i].uri.fsPath;
    }
  }
  return '';
}

function resolveServerBinary(context) {
  const configured = String(config().get('path', '') || '').trim();
  if (configured) {
    const root = primaryWorkspaceRoot();
    const resolved = path.isAbsolute(configured) || !root ? configured : path.join(root, configured);
    return { path: resolved, bundled: false };
  }
  const key = `${process.platform}-${process.arch}`;
  const relative = BUNDLED_BINARIES[key];
  if (!relative) {
    throw new Error(
      `lwclangd: no bundled binary for platform "${process.platform}" / architecture "${process.arch}". ` +
        'Install a lwclangd binary yourself and set "lwclangd.path" to its location.'
    );
  }
  return { path: context.asAbsolutePath(relative), bundled: true };
}

function checkServerBinary(binaryPath) {
  let stat;
  try {
    stat = fs.statSync(binaryPath);
  } catch (err) {
    throw new Error(`lwclangd binary not found: ${binaryPath}`);
  }
  if (!stat.isFile()) {
    throw new Error(`lwclangd binary path is not a file: ${binaryPath}`);
  }
  if (process.platform !== 'win32') {
    try {
      fs.accessSync(binaryPath, fs.constants.X_OK);
    } catch (err) {
      throw new Error(`lwclangd binary is not executable: ${binaryPath}`);
    }
  }
}

function explicitConfigPath() {
  const raw = String(config().get('configPath', '') || '').trim();
  if (!raw) {
    return '';
  }
  if (path.isAbsolute(raw)) {
    return raw;
  }
  const root = primaryWorkspaceRoot();
  return root ? path.join(root, raw) : path.resolve(raw);
}

function defaultConfigPath() {
  const root = primaryWorkspaceRoot();
  return root ? path.join(root, '.lwclangd.toml') : '';
}

function effectiveConfigPath() {
  return explicitConfigPath() || defaultConfigPath();
}

class LwClangdController {
  constructor(context, output, languageClientModule) {
    this.context = context;
    this.output = output;
    this.LanguageClient = languageClientModule.LanguageClient;
    this.TransportKind = languageClientModule.TransportKind;
    this.State = languageClientModule.State;

    this.languageClient = null;
    this.stateSubscription = null;
    this.clientGeneration = 0;
    this.statusBar = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 100);
    this.statusBar.command = 'lwclangd.showActions';
    this.statusTimer = null;
    this.restartTimer = null;
    this.restartInProgress = false;
    this.pendingRestartReason = null;
    this.disposed = false;
    this.lastStatus = null;
    this.watchers = [];
    this.commandDisposables = [];
    this.configSubscription = null;
    this.foldersSubscription = null;
  }

  log(message) {
    this.output.appendLine(`[client] ${message}`);
  }

  async start() {
    this.output.appendLine(`[client] extension ${this.context.extension.packageJSON.version} activated`);
    this.registerCommands();
    this.rebuildWatchers();
    this.configSubscription = vscode.workspace.onDidChangeConfiguration((event) => {
      if (
        event.affectsConfiguration('lwclangd.path') ||
        event.affectsConfiguration('lwclangd.configPath')
      ) {
        this.rebuildWatchers();
        this.scheduleRestart('lwclangd settings changed');
      }
    });
    this.foldersSubscription = vscode.workspace.onDidChangeWorkspaceFolders(() => {
      this.rebuildWatchers();
      this.scheduleRestart('workspace folders changed');
    });
    this.statusBar.show();
    this.setStatus('$(sync~spin) lwclangd: starting');
    await this.restartClient('activation');
  }

  registerCommands() {
    const handlers = {
      'lwclangd.showOutput': () => this.output.show(true),
      'lwclangd.restart': () => this.restartClient('user requested'),
      'lwclangd.diagnose': () => this.diagnose(),
      'lwclangd.openSettings': () => this.openSettings(),
      'lwclangd.openConfig': () => this.openConfig(),
      'lwclangd.createConfig': () => this.createConfig(),
      'lwclangd.showActions': () => this.showActions(),
    };
    for (const [id, handler] of Object.entries(handlers)) {
      this.commandDisposables.push(vscode.commands.registerCommand(id, handler));
    }
  }

  setStatus(text) {
    this.statusBar.text = text;
    this.statusBar.tooltip = this.statusTooltip();
  }

  statusTooltip() {
    const configured = explicitConfigPath();
    const defaultConfig = defaultConfigPath();
    let configLine = 'Config: auto';
    if (configured) {
      configLine = `Config: ${configured}`;
    } else if (defaultConfig && fs.existsSync(defaultConfig)) {
      configLine = `Config: ${defaultConfig}`;
    } else if (defaultConfig) {
      configLine = `Config: auto (no file at ${defaultConfig})`;
    }
    return ['lwclangd language server', 'Click for actions', configLine].join('\n');
  }

  rebuildWatchers() {
    this.disposeWatchers();
    const files = new Set();
    const explicit = explicitConfigPath();
    if (explicit) {
      files.add(explicit);
    } else {
      const defaultConfig = defaultConfigPath();
      if (defaultConfig) {
        files.add(defaultConfig);
      }
    }
    const root = primaryWorkspaceRoot();
    if (root) {
      for (const name of BUILD_INPUTS) {
        files.add(path.join(root, name));
      }
    }
    for (const file of files) {
      const watcher = vscode.workspace.createFileSystemWatcher(
        new vscode.RelativePattern(vscode.Uri.file(path.dirname(file)), path.basename(file))
      );
      const onChange = () => this.scheduleRestart(`config input changed: ${file}`);
      this.watchers.push(watcher, watcher.onDidCreate(onChange), watcher.onDidChange(onChange), watcher.onDidDelete(onChange));
    }
    this.log(`watching: ${files.size === 0 ? '(nothing)' : Array.from(files).join(', ')}`);
  }

  disposeWatchers() {
    for (const watcher of this.watchers) {
      try {
        watcher.dispose();
      } catch (err) {
        // Ignore disposal errors during shutdown.
      }
    }
    this.watchers = [];
  }

  scheduleRestart(reason) {
    if (this.disposed) {
      return;
    }
    if (this.restartInProgress) {
      this.pendingRestartReason = reason;
      return;
    }
    if (this.restartTimer) {
      clearTimeout(this.restartTimer);
    }
    this.restartTimer = setTimeout(() => {
      this.restartTimer = null;
      void this.restartClient(reason);
    }, RESTART_DEBOUNCE_MS);
  }

  async restartClient(reason) {
    if (this.disposed) {
      return;
    }
    if (this.restartInProgress) {
      this.pendingRestartReason = reason;
      return;
    }
    this.restartInProgress = true;
    let nextReason = reason;
    try {
      while (nextReason && !this.disposed) {
        this.pendingRestartReason = null;
        this.log(`starting/restarting server: ${nextReason}`);
        this.setStatus('$(sync~spin) lwclangd: starting');
        await this.stopClient();
        if (this.disposed) {
          break;
        }
        try {
          await this.startClient();
        } catch (err) {
          this.reportStartFailure(err);
        }
        nextReason = this.pendingRestartReason;
      }
    } finally {
      this.restartInProgress = false;
    }
  }

  async startClient() {
    const root = primaryWorkspaceRoot();
    const resolved = resolveServerBinary(this.context);
    checkServerBinary(resolved.path);
    const args = ['serve'];
    const configuredConfig = explicitConfigPath();
    if (configuredConfig) {
      args.push('--config', configuredConfig);
    }
    const serverOptions = {
      command: resolved.path,
      args,
      transport: this.TransportKind.stdio,
    };
    if (root) {
      serverOptions.options = { cwd: root };
    }
    const clientOptions = {
      documentSelector: [
        { scheme: 'file', language: 'c' },
        { scheme: 'file', language: 'cpp' },
      ],
      outputChannel: this.output,
    };

    const generation = ++this.clientGeneration;
    const client = new this.LanguageClient('lwclangd', 'lwclangd', serverOptions, clientOptions);
    this.languageClient = client;
    this.stateSubscription = client.onDidChangeState((event) => {
      if (this.disposed || generation !== this.clientGeneration || this.languageClient !== client) {
        return;
      }
      this.onClientState(event.newState);
    });
    this.log(
      `launching ${resolved.bundled ? 'bundled' : 'custom'} binary ${resolved.path} ${args.join(' ')} ` +
        `cwd=${root || '(default)'}`
    );
    try {
      await client.start();
    } catch (err) {
      if (this.stateSubscription) {
        this.stateSubscription.dispose();
        this.stateSubscription = null;
      }
      try {
        await client.dispose();
      } catch (disposeErr) {
        // Ignore cleanup errors after a failed start.
      }
      if (this.languageClient === client) {
        this.languageClient = null;
      }
      throw err;
    }
    if (this.disposed || generation !== this.clientGeneration || this.languageClient !== client) {
      return;
    }
    this.log('language server started');
    this.scheduleStatusPoll(generation, 50);
  }

  onClientState(newState) {
    if (newState === this.State.Running) {
      this.scheduleStatusPoll(this.clientGeneration, 50);
      return;
    }
    this.stopStatusPolling();
    if (newState === this.State.Starting) {
      this.setStatus('$(sync~spin) lwclangd: starting');
      return;
    }
    this.setStatus('lwclangd: stopped');
  }

  async stopClient() {
    this.stopStatusPolling();
    if (this.stateSubscription) {
      this.stateSubscription.dispose();
      this.stateSubscription = null;
    }
    const client = this.languageClient;
    this.languageClient = null;
    this.clientGeneration += 1;
    this.lastStatus = null;
    if (!client) {
      return;
    }
    try {
      await client.stop(2000);
    } catch (err) {
      this.log(`error stopping client: ${err.message}`);
    }
    try {
      await client.dispose();
    } catch (err) {
      this.log(`error disposing client: ${err.message}`);
    }
  }

  scheduleStatusPoll(generation, delayMs) {
    this.stopStatusPolling();
    if (this.disposed || generation !== this.clientGeneration) {
      return;
    }
    this.statusTimer = setTimeout(() => {
      this.statusTimer = null;
      void this.pollStatus(generation);
    }, delayMs);
  }

  stopStatusPolling() {
    if (this.statusTimer) {
      clearTimeout(this.statusTimer);
      this.statusTimer = null;
    }
  }

  async pollStatus(generation) {
    const client = this.languageClient;
    if (this.disposed || generation !== this.clientGeneration || !client || client.state !== this.State.Running) {
      return;
    }
    let status;
    try {
      status = await client.sendRequest('lwclangd/status', null);
    } catch (err) {
      if (!this.disposed && generation === this.clientGeneration) {
        this.log(`status request failed: ${err.message}`);
        this.scheduleStatusPoll(generation, 5000);
      }
      return;
    }
    if (this.disposed || generation !== this.clientGeneration || this.languageClient !== client) {
      return;
    }
    this.applyStatus(status);
    this.scheduleStatusPoll(generation, status && status.indexing ? 1000 : 3000);
  }

  applyStatus(status) {
    this.lastStatus = status;
    if (!status) {
      this.setStatus('$(sync~spin) lwclangd: starting');
      return;
    }
    if (status.indexing) {
      this.setStatus(`$(sync~spin) lwclangd: indexing ${status.indexedFiles}/${status.totalFiles}`);
      return;
    }
    if (status.ready) {
      this.setStatus(`$(check) lwclangd: ready (${status.indexedFiles} files)`);
      return;
    }
    this.setStatus('$(sync~spin) lwclangd: starting');
  }

  reportStartFailure(err) {
    const message = err && err.message ? err.message : String(err);
    this.log(`failed to start language server: ${message}`);
    if (err && err.stack) {
      this.output.appendLine(err.stack);
    }
    this.setStatus('$(error) lwclangd: error');
    this.output.show(true);
    void vscode.window
      .showErrorMessage(`lwclangd: failed to start the language server: ${message}`, 'Show Output', 'Open Settings', 'Restart Server')
      .then((choice) => {
        if (choice === 'Show Output') {
          this.output.show(true);
          return;
        }
        if (choice === 'Open Settings') {
          void this.openSettings();
          return;
        }
        if (choice === 'Restart Server') {
          void this.restartClient('user requested');
        }
      });
  }

  async runServerCLI(cliArgs, cwd) {
    const binary = resolveServerBinary(this.context);
    checkServerBinary(binary.path);
    return await new Promise((resolve, reject) => {
      execFile(
        binary.path,
        cliArgs,
        {
          cwd: cwd || undefined,
          timeout: 30000,
          windowsHide: true,
          encoding: 'utf8',
          maxBuffer: 1024 * 1024,
        },
        (error, stdout, stderr) => {
          if (error) {
            const detail = stderr && stderr.trim() ? `: ${stderr.trim()}` : '';
            reject(new Error(`${error.message}${detail}`));
            return;
          }
          resolve({ stdout, stderr });
        }
      );
    });
  }

  async openConfig() {
    const target = effectiveConfigPath();
    if (!target) {
      void vscode.window.showWarningMessage('lwclangd: no workspace folder or config path is available.');
      return;
    }
    if (!fs.existsSync(target)) {
      const choice = await vscode.window.showInformationMessage(
        `lwclangd: no config file exists at ${target}.`,
        'Create Config File'
      );
      if (choice === 'Create Config File') {
        await this.createConfig();
      }
      return;
    }
    const document = await vscode.workspace.openTextDocument(vscode.Uri.file(target));
    await vscode.window.showTextDocument(document);
  }

  async createConfig() {
    const target = effectiveConfigPath();
    if (!target) {
      void vscode.window.showWarningMessage('lwclangd: no workspace folder or config path is available.');
      return;
    }
    if (fs.existsSync(target)) {
      await this.openConfig();
      return;
    }
    const root = primaryWorkspaceRoot() || path.dirname(target);
    const cliArgs = ['init'];
    if (explicitConfigPath()) {
      cliArgs.push('--config', target);
    }
    try {
      const result = await this.runServerCLI(cliArgs, root);
      if (result.stdout && result.stdout.trim()) {
        this.log(result.stdout.trim());
      }
      if (result.stderr && result.stderr.trim()) {
        this.output.append(result.stderr.trim());
      }
    } catch (err) {
      this.log(`lwclangd init failed: ${err.message}`);
      this.output.show(true);
      void vscode.window.showErrorMessage(`lwclangd: failed to create config file: ${err.message}`, 'Show Output');
      return;
    }
    if (fs.existsSync(target)) {
      const document = await vscode.workspace.openTextDocument(vscode.Uri.file(target));
      await vscode.window.showTextDocument(document);
    }
    this.scheduleRestart('config file created');
  }

  async diagnose() {
    this.output.show(true);
    const lines = [];
    lines.push('=== lwclangd diagnostics ===');
    lines.push(`extension: ${this.context.extension.id} ${this.context.extension.packageJSON.version}`);
    lines.push(`client state: ${this.languageClient ? this.languageClient.state : 'stopped'}`);
    lines.push(`workspace folders: ${(vscode.workspace.workspaceFolders || []).map((folder) => folder.uri.toString()).join(', ') || '(none)'}`);
    const configured = explicitConfigPath();
    const defaultConfig = defaultConfigPath();
    const effectiveConfig = configured || defaultConfig;
    const configSource = configured ? 'lwclangd.configPath' : defaultConfig ? 'auto' : 'none';
    lines.push(
      `config source: ${configSource} (${effectiveConfig || 'no path'}; exists=${effectiveConfig ? fs.existsSync(effectiveConfig) : false})`
    );
    try {
      const binary = resolveServerBinary(this.context);
      const exists = fs.existsSync(binary.path);
      lines.push(
        `binary: ${binary.path} (${binary.bundled ? 'bundled' : 'custom'}, exists=${exists})`
      );
      try {
        const version = await this.runServerCLI(['version'], primaryWorkspaceRoot() || undefined);
        lines.push(`binary version: ${version.stdout.trim()}`);
      } catch (err) {
        lines.push(`binary version: unavailable (${err.message})`);
      }
    } catch (err) {
      lines.push(`binary: unavailable (${err.message})`);
    }
    lines.push(`watched inputs: ${this.watchedInputs().join(', ') || '(none)'}`);
    if (this.languageClient && this.languageClient.state === this.State.Running) {
      try {
        const status = await this.languageClient.sendRequest('lwclangd/status', null);
        lines.push(`server status: ${JSON.stringify(status)}`);
      } catch (err) {
        lines.push(`server status: unavailable (${err.message})`);
      }
    } else {
      lines.push('server status: not running');
    }
    this.output.appendLine(lines.join('\n'));
  }

  watchedInputs() {
    const files = new Set();
    const explicit = explicitConfigPath();
    if (explicit) {
      files.add(explicit);
    } else {
      const defaultConfig = defaultConfigPath();
      if (defaultConfig) {
        files.add(defaultConfig);
      }
    }
    const root = primaryWorkspaceRoot();
    if (root) {
      for (const name of BUILD_INPUTS) {
        files.add(path.join(root, name));
      }
    }
    return Array.from(files);
  }

  async openSettings() {
    await vscode.commands.executeCommand('workbench.action.openSettings', `@ext:${this.context.extension.id}`);
  }

  async showActions() {
    const items = [
      { label: 'Show Output', description: 'Open the lwclangd output channel', command: 'lwclangd.showOutput' },
      { label: 'Restart Server', description: 'Restart the lwclangd language server', command: 'lwclangd.restart' },
      { label: 'Diagnose', description: 'Print lwclangd client and server diagnostics', command: 'lwclangd.diagnose' },
      { label: 'Open Config File', description: 'Open the effective lwclangd config file', command: 'lwclangd.openConfig' },
      { label: 'Create Config File', description: 'Create a lwclangd config file', command: 'lwclangd.createConfig' },
      { label: 'Open Settings', description: 'Open lwclangd extension settings', command: 'lwclangd.openSettings' },
    ];
    const picked = await vscode.window.showQuickPick(items, { placeHolder: 'lwclangd actions' });
    if (picked) {
      await vscode.commands.executeCommand(picked.command);
    }
  }

  async dispose() {
    if (this.disposed) {
      return;
    }
    this.disposed = true;
    if (this.restartTimer) {
      clearTimeout(this.restartTimer);
      this.restartTimer = null;
    }
    this.stopStatusPolling();
    this.disposeWatchers();
    if (this.configSubscription) {
      this.configSubscription.dispose();
      this.configSubscription = null;
    }
    if (this.foldersSubscription) {
      this.foldersSubscription.dispose();
      this.foldersSubscription = null;
    }
    for (const disposable of this.commandDisposables) {
      try {
        disposable.dispose();
      } catch (err) {
        // Ignore disposal errors during shutdown.
      }
    }
    this.commandDisposables = [];
    await this.stopClient();
    try {
      this.statusBar.dispose();
    } catch (err) {
      // Ignore disposal errors during shutdown.
    }
    try {
      this.output.dispose();
    } catch (err) {
      // Ignore disposal errors during shutdown.
    }
  }
}

function activate(context) {
  const output = vscode.window.createOutputChannel('lwclangd');
  let languageClientModule;
  try {
    languageClientModule = require('vscode-languageclient/node');
  } catch (err) {
    output.appendLine(`[client] failed to load vscode-languageclient: ${err.message}`);
    output.show(true);
    context.subscriptions.push(output);
    context.subscriptions.push(
      vscode.commands.registerCommand('lwclangd.showOutput', () => output.show(true))
    );
    void vscode.window
      .showErrorMessage(
        `lwclangd: failed to load the extension's runtime dependency (${err.message}). Reinstall the extension.`,
        'Show Output'
      )
      .then((choice) => {
        if (choice === 'Show Output') {
          output.show(true);
        }
      });
    return;
  }
  const controller = new LwClangdController(context, output, languageClientModule);
  activeController = controller;
  context.subscriptions.push(controller);
  void controller.start();
}

async function deactivate() {
  if (!activeController) {
    return;
  }
  const controller = activeController;
  activeController = undefined;
  await controller.dispose();
}

module.exports = { activate, deactivate };
