# lwclangd for VS Code

VS Code client for [lwclangd](https://github.com/YangWithU/lwclangd), a lightweight, pure-Go (`CGO_ENABLED=0`) C/C++ language server aimed at embedded projects. It requires no `compile_commands.json` and no C/C++ toolchain on the client machine; the release VSIX bundles prebuilt binaries for both supported platforms, so a single package works everywhere.

## Features

- Go to definition, implementation, declaration, and type definition
- Hover information with symbol and local variable type details
- Document symbols and workspace-wide symbol search
- Document highlight (occurrences of the symbol under the cursor)
- Indexing progress notifications and server status

## Requirements

- VS Code 1.85 or newer
- No CGO, no compiler, no extra toolchain: the server binaries ship inside the extension

Supported platforms (bundled binaries): Windows x64 (`windows-amd64`) and Linux x64 (`linux-amd64`).

## Extension settings

| Setting | Description |
| --- | --- |
| `lwclangd.path` | Path to the lwclangd binary. Empty uses the bundled binary. Set this to a custom build's location if you run on another platform or want a different version. |
| `lwclangd.configPath` | Optional explicit path to a `.lwclangd.toml` config file, passed to the server as `--config`. A workspace `.lwclangd.toml` is entirely optional — the server works with defaults without one. |
| `lwclangd.trace.server` | LSP trace level between VS Code and the server: `off` (default), `messages`, `verbose`. |
