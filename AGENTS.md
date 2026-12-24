# lwclangd Shared Notes for Agents

This file holds project facts and working conventions shared across agents and
sessions. **Hard limit: no more than 900 lines.**
Every decision (what to build, what not to build, technical choices, priority
tradeoffs) MUST be recorded in [`docs/JOURNAL.md`](docs/JOURNAL.md). A decision
that exists only in chat is not recorded.

## Project Goal

A lightweight language server for embedded/system C/C++: pure Go,
`CGO_ENABLED=0`, low memory, project-level `.lwclangd.toml`, no
`compile_commands.json` required, standard LSP for navigation, hover,
references, rename, call hierarchy, semantic tokens, completion and signature
help.

- Host targets: Windows + Linux; deliverables: prebuilt binaries + VS Code VSIX.
- Semantic baseline: the D-decision table in `docs/IMPLEMENTATION_MAP.md`
  (single source of truth).
- Design docs: `docs/*_DESIGN.md`; Phase 3 plan is `docs/PHASE3_PLAN.md`;
  implementation map and test strategy are `docs/IMPLEMENTATION_MAP.md` and
  `docs/TEST_STRATEGY.md`.
- Current version: v0.3.0 (Phase 3 released).

## Hard Constraints (change the decision table first)

- Implementation language: Go; default `CGO_ENABLED=0`; the pure-Go path must
  not introduce external tools or subprocesses.
- Technical decisions must list options, pros/cons and the reason for the
  choice; major tradeoffs align with the user before coding.
- Unknown is a first-class result: when a type cannot be derived, return
  `unknown`/candidates with a reason; never guess.
- Do not require `compile_commands.json`; configuration improves accuracy but is
  never an admission gate.
- No full C++ front end; template instantiation, overload resolution, multiple
  inheritance and virtual dispatch are out of scope for Phases 1/2.
- No diagnostics (diagnostics are explicitly cut; no external compiler calls).
- Local variables are not written to the global index; no full symbol table
  resident in memory.
- Parallel agents use separate git worktrees; never use `git stash` across
  agents' uncommitted work; rebase before pushing.

## The User's Real Repository Shape (source of Phase 3 requirements)

- A large root Makefile plus a shared `.mk` file defining default flags (such as
  `-O2`). The root Makefile **compiles nothing**; it only recurses into
  subdirectory Makefiles.
- Subdirectory Makefiles compile `.c`/`.h` into `.o`, pass `-I` to library
  directories and link `.so` or ELF executables.
- The product is a Linux AC controller (network appliance). Much code comes from
  OpenWrt, hostapd, freeradius, openldap and winbindd.
- Processes talk over protobuf + unixsocket; 95% of processes use libuv for the
  async event loop. Typical flow: process A does auth stage 1 → RPC to process B
  → B builds a RADIUS reply.
- Development hosts are Windows; builds and runtime are Linux. **The product
  cannot compile or run on Windows**, so target semantics default to Linux (do
  not infer semantics from the host OS).
- The build machine produces many protobuf-c generated `*.pb-c.h` files (message
  struct definitions) heavily used by business code; these files must be
  indexable and searchable too.

## Phase 3 Aligned Scope (2026-12-24; may be refined later)

Priority A: make practical embedded/system C scenarios solid (performance
profiling is deferred to its own phase).

1. Macro expansion: recursive expansion, function-like macro argument
   substitution; hover shows `Expands to:` similar to clangd. Algorithm:
   hide-set plus resource caps (JOURNAL P3-003). Deliver object/function-like
   macros and `#`/`##`; variadic support is deferred. Do not implement a full
   preprocessor.
2. Makefile: recurse into subdirectories, inherit shared `.mk` variables,
   flags scoped per directory; pure static parsing, do not execute make.
   Exact per-file flags remain an optional external `compile_commands.json`
   path; do not add a built-in capture-make command. Undefined external make
   variables evaluate to Unknown (both branches) where statically unresolvable.
   Semantic flags are only `-D`/`-I`/`-isystem`/`-std=`; `-O2`/`-fPIC` and other
   non-semantic flags are intentionally not extracted.
3. Bundle Linux/glibc system headers and Linux UAPI headers (`linux/`, `asm/`,
   `asm-generic/`) as the sysroot, plus platform predefined macros; default
   target is Linux/glibc/x86_64 (configurable). On a Windows host, activate
   `__linux__` and similar branches using target semantics. Phase 3 supports
   only this one target profile: do not add per-root targets yet. STM32CubeF4
   and libopencm3 are macro/navigation smoke tests without ARM branch
   assertions.
4. Concise hover: by default only a concise signature/type, and `Expands to:`
   for macros; no paths or evidence metadata. Definition locations are reached
   via Ctrl+click; Debug Mode reveals the detailed evidence block and is
   controlled by `.lwclangd.toml` `[hover] debug` (default false).
5. Normal indexing, symbol lookup and type inference for protobuf-c generated
   headers (`*.pb-c.h`). Treat them as ordinary C headers (no filename
   special-case); configure their directory via `[[root]]` library/headers_only
   or `includes`, and keep `protobuf-c/protobuf-c.h` reachable.
6. Corpus: STM32CubeF4 + libopencm3 + hostapd/libuv (extended) + a synthetic
   "industry-shaped" project. STM32CubeF4 v1.29.0 has no `Projects/*` Makefiles;
   use it for CMSIS/HAL macros, conditions and navigation only. Makefile coverage
   comes from libopencm3, hostapd and the synthetic project. The synthetic
   acceptance queries exclude deferred variadic macros. Public-corpus analysis
   may be delegated to a subagent and reported back to the decision center.
7. Explicitly not doing: diagnostics, deeper C++ template instantiation or
   overload work, performance-specific optimization, formatting/refactoring.

## Collaboration Conventions

- Decision recording: append one entry to `docs/JOURNAL.md` per tradeoff (ID,
  date, decision, reason, status).
- Task dispatch: design doc first; coding tasks must state absolute paths, file
  ownership, verification commands and prohibitions.
- Verification gate: `CGO_ENABLED=0 go test ./...`, `go vet ./...`,
  `GOOS=windows go build ./...`, `gofmt -l` empty; add `-race` for concurrency.
- Do not put line numbers in docs; reference symbols or commits instead.
- Delete temporary scripts and intermediates after use; never treat
  unreproducible `/tmp` paths as deliverables.
