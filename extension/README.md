# lwclangd for VS Code

VS Code client for [lwclangd](https://github.com/YangWithU/lwclangd), a lightweight, pure-Go (`CGO_ENABLED=0`) C/C++ language server aimed at embedded projects. It requires no `compile_commands.json` and no C/C++ toolchain on the client machine; the release VSIX bundles prebuilt binaries for both supported platforms, so a single package works everywhere.

## Features

- Go to definition, implementation, declaration, and type definition
- Hover information with symbol and local variable type details
- Document symbols and workspace-wide symbol search
- Document highlight (occurrences of the symbol under the cursor)
- References, rename, call hierarchy
- Semantic tokens, completion, signature help
- Indexing progress notifications and server status
- Recursive Makefile parsing with per-directory compile flags
- Bundled Linux/glibc/x86_64 sysroot and platform predefined macros (Linux headers work on Windows hosts)
- Recursive macro expansion in hover (`Expands to:`), with concise default hover and `[hover] debug` detailed mode
- protobuf-c generated `*.pb-c.h` headers indexed like ordinary C headers

## Quick start

1. Install the VSIX with **Extensions: Install from VSIX**.
2. Open a folder containing C/C++ files.
3. Open a C/C++ file. The status bar shows `lwclangd: indexing N/M` and then
   `lwclangd: ready (N files)`.

The extension activates as soon as a C/C++ workspace is opened, so indexing can
start without opening a file first. A workspace `.lwclangd.toml` is optional:
lwclangd discovers `compile_commands.json` and `GNUmakefile`/`makefile`/`Makefile`
automatically.

## Status bar

The status bar item is always visible while the extension is active:

| Text | Meaning |
| --- | --- |
| `lwclangd: starting` | Server process is starting |
| `lwclangd: indexing 3/14` | Workspace indexing is in progress |
| `lwclangd: ready (14 files)` | Index is ready |
| `lwclangd: error` | Server failed to start; check the output channel |
| `lwclangd: stopped` | Server is not running |

Click it to open the action menu, or use the command palette:

- `lwclangd: Show Output`
- `lwclangd: Restart Server`
- `lwclangd: Diagnose`
- `lwclangd: Open Config File`
- `lwclangd: Create Config File`
- `lwclangd: Open Settings`

## Configuration

lwclangd works without a config file. Auto-discovery is always active; a
`.lwclangd.toml` at the workspace root only supplies overrides. Build inputs
(`compile_commands.json`, `GNUmakefile`/`makefile`/`Makefile`) are imported
automatically and are not copied into the config file.

The extension watches the effective config file, `compile_commands.json`, and
the Makefile names above. Changing any of them, or changing `lwclangd.path` /
`lwclangd.configPath`, restarts the language server automatically.

`lwclangd: Create Config File` runs `lwclangd init`. It scans the workspace and
writes a commented starter config with a detection summary. It does not copy
detected include/define flags, because those stay automatic. To generate the
same file from a terminal, run:

```sh
lwclangd init            # writes .lwclangd.toml (refuses to overwrite)
lwclangd init --print    # print the generated content only
lwclangd init --force    # overwrite an existing file
```

### Extension settings

| Setting | Description |
| --- | --- |
| `lwclangd.path` | Path to the lwclangd binary. Empty uses the bundled binary. Relative paths resolve against the first workspace folder. |
| `lwclangd.configPath` | Optional explicit path to a `.lwclangd.toml` config file. Empty auto-discovers `.lwclangd.toml` at the workspace root. |
| `lwclangd.trace.server` | LSP trace level between VS Code and the server: `off` (default), `messages`, `verbose`. Trace output appears in the `lwclangd` output channel. |

## Workspace roots

The server uses the LSP `workspaceFolders` array from `initialize`, falling back
to `rootUri`, then the deprecated `rootPath`, then the process working directory.
All reported workspace folders are indexed, so a VS Code multi-root workspace
does not depend on which folder was used to launch the server. The first folder
is still the directory used for `.lwclangd.toml` and build-file discovery
(`compile_commands.json`, Makefile); additional folders are indexed using that
configuration.

## Requirements

- VS Code 1.85 or newer
- No CGO, no compiler, no extra toolchain: the server binaries ship inside the extension

Supported platforms (bundled binaries): Windows x64 (`windows-amd64`) and Linux x64 (`linux-amd64`).

## Troubleshooting

- Select `lwclangd` in the **Output** panel to see server logs and start failures.
- Run `lwclangd: Diagnose` for the resolved binary, config source, workspace
  folders, watched inputs, and current server status.
- If the extension does not activate at all, check the **Extension Host** log
  (or Developer Tools console); activation-time errors do not appear in the
  Output panel.
