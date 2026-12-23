'use strict';

const vscode = require('vscode');
const { LanguageClient, TransportKind } = require('vscode-languageclient/node');

const BUNDLED_BINARIES = {
  'win32-x64': 'bin/lwclangd-windows-amd64.exe',
  'linux-x64': 'bin/lwclangd-linux-amd64',
};

function resolveServerPath(context) {
  const config = vscode.workspace.getConfiguration('lwclangd');
  const configured = config.get('path', '');
  if (configured) {
    return { path: configured, bundled: false };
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

function activate(context) {
  let resolved;
  try {
    resolved = resolveServerPath(context);
  } catch (err) {
    vscode.window.showErrorMessage(err.message);
    return;
  }

  const args = ['serve', '--stdio'];
  const configPath = vscode.workspace.getConfiguration('lwclangd').get('configPath', '');
  if (configPath) {
    args.push('--config', configPath);
  }

  const serverOptions = {
    command: resolved.path,
    args,
    transport: TransportKind.stdio,
  };

  const clientOptions = {
    documentSelector: [
      { scheme: 'file', language: 'c' },
      { scheme: 'file', language: 'cpp' },
    ],
    synchronize: {
      configurationSection: 'lwclangd',
      fileEvents: vscode.workspace.createFileSystemWatcher('**/.lwclangd.toml'),
    },
    outputChannelName: 'lwclangd',
  };

  const client = new LanguageClient('lwclangd', 'lwclangd', serverOptions, clientOptions);

  client.start().catch((err) => {
    vscode.window.showErrorMessage(
      `lwclangd: failed to start the language server (${err.message}). ` +
        'Check "lwclangd.path" or reinstall the extension so the bundled binary exists.'
    );
  });

  context.subscriptions.push(client);
}

function deactivate() {
  // The LanguageClient registered in context.subscriptions is stopped by VS Code.
}

module.exports = { activate, deactivate };
