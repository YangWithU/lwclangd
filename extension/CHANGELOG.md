# Changelog

## 0.3.0

- VSIX now includes the `vscode-languageclient` runtime dependency (previously the extension failed to activate with `Cannot find module`).
- The language client is recreated when `lwclangd.path` or `lwclangd.configPath` changes, and restarted when `.lwclangd.toml`, `compile_commands.json`, or a root Makefile changes.
- English status bar with `starting` / `indexing N/M` / `ready (N files)` / `error` / `stopped` states, refreshed from `lwclangd/status`.
- New commands: Show Output, Restart Server, Diagnose, Open Settings, Open Config File, Create Config File, Show Actions.
- Startup failures are shown as notifications with actions and are written to the `lwclangd` output channel.
- The extension activates on C/C++ workspace files, so indexing can start when a folder is opened.
- `Create Config File` and the new `lwclangd init` command generate a commented starter config from a workspace scan (`--print` previews, `--force` overwrites).
- The server uses LSP `workspaceFolders` / `rootUri` (fallback `rootPath` / cwd) to determine workspace roots.
- Phase 3 language features: recursive Makefile parsing with per-directory flags, bundled Linux/glibc/x86_64 sysroot with platform predefined macros, recursive macro expansion (`Expands to:`) in hover, concise default hover with `[hover] debug` detailed mode, and uniform indexing of protobuf-c generated `*.pb-c.h` headers.

## 0.2.0

- Initial release: VS Code client for the lwclangd language server.
- Bundled binaries for windows-amd64 and linux-amd64 (single multi-platform VSIX).
- Definition / implementation / declaration / type definition, hover, document & workspace symbols, document highlights, progress and status.
