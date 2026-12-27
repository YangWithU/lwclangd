# lwclangd Shared Notes for Agents

This file holds stable project facts, documentation rules, and working
conventions shared across agents and sessions. **Hard limit: no more than 900
lines.** Keep it short; phase scope and detailed decisions belong in the
linked documents below.

## 1. Project

lwclangd is a lightweight language server for embedded/system C/C++: pure Go,
`CGO_ENABLED=0`, low memory, project-level `.lwclangd.toml`, no
`compile_commands.json` required, standard LSP for navigation, hover,
references, rename, call hierarchy, semantic tokens, completion and signature
help.

- Hosts: Windows + Linux; deliverables: prebuilt binaries + VS Code VSIX.
- Current version: v0.3.0 (Phase 3 released).
- Current plan: `docs/PHASE4_PLAN.md` (aligned 2026-12-27, not started).
- Decision index: `docs/adr/README.md`.
- Technical map / historical decision baseline: `docs/IMPLEMENTATION_MAP.md`.
- Test strategy: `docs/TEST_STRATEGY.md`.

## 2. Documentation System

All project docs are Chinese prose; code, paths, commands and config keys stay
in English.

Document types and authority:

1. **ADR (`docs/adr/NNNN-slug.md`)** — one decision per short file: what we do,
   what we do not do, why, tradeoffs. Accepted ADRs are immutable; a changed
   decision needs a new ADR that supersedes the old one. Index:
   `docs/adr/README.md`; template: `docs/adr/TEMPLATE.md`.
2. **Phase plan (`docs/PHASE{N}_PLAN.md`)** — per-phase goals, non-goals,
   priorities, milestones, acceptance and status. Current phase plan is the
   plan of record during that phase.
3. **Design docs (`docs/*_DESIGN.md`)** — implementation details: algorithms,
   data structures, interfaces, edge cases.
4. **Journal (`docs/JOURNAL.md`)** — timeline only: date, phase, ADR links,
   milestones and status changes. Do not copy full decision text there; entries
   before 2026-12-27 are legacy full logs.

Authority order on conflict: latest accepted ADR > current phase plan > design
doc > code.

Write an ADR when a choice affects external behavior, config/CLI/schema,
external dependencies, performance/memory targets, long-lived architecture, or
explicit "not doing" scope. Do not write an ADR for a routine bug fix, small
refactor, or local implementation detail.

Planning workflow:

1. Align requirements and non-goals with the user.
2. Record significant tradeoffs as ADRs.
3. Write/update the phase plan (`docs/PHASE{N}_PLAN.md`).
4. Write design docs for complex features; then implement and verify.
5. Update phase status and append a short Journal timeline entry.

Mid-phase decision changes: write a new ADR first, mark the old ADR as
superseded if applicable, link it from the phase plan, then change code.

Code-doc sync: before changing code, check the relevant ADR/phase plan/design
doc; after changing code, update whichever document the change affects. Do not
put code line numbers in docs; reference symbols, file names, or commits.

## 3. Hard Constraints

Detailed reasons live in ADRs; these are the invariant constraints:

- Implementation: Go, default `CGO_ENABLED=0`; pure-Go path must not require
  external tools or subprocesses (ADR-0001).
- No diagnostics, formatting or refactoring; no external compiler calls
  (ADR-0002).
- Do not require `compile_commands.json`; it is an optional import only
  (ADR-0003).
- Index lives on disk in SQLite; memory is bounded; no full symbol table in
  memory; local variables are not written to the global index (ADR-0004).
- No full C++ front end; templates, overload resolution, multiple inheritance
  and virtual dispatch are out of scope; unknown/candidates with reasons is a
  first-class result (ADR-0005).
- Unknown is never guessed: return `unknown`/candidates with a reason.
- Host targets: Windows + Linux.

## 4. Early-Stage Principles

The project is in early development; when trading off options:

- Root-cause first: fix the real cause instead of a local workaround; do not
  keep a flawed design alive for appearance.
- No backward compatibility: do not add compatibility layers for older
  releases, old on-disk formats, old configs or old APIs; caches and index
  databases may be discarded and rebuilt.
- Structural refactors are allowed: refactors that remove the cause are fine,
  as long as the same change updates the ADRs, design docs and tests.

## 5. Repository Layout

- `cmd/lwclangd/` — CLI entry point.
- `internal/` — implementation packages (`app`, `lsp`, `analysis`, `workspace`,
  `indexer`, `index/sqlite`, `extract`, `parse`, `config`, `sysroot`, ...).
- `extension/` — VS Code extension.
- `sysroot/` — embedded Linux/glibc/x86_64 sysroot assets.
- `testdata/corpus/` — small checked-in acceptance corpus (`synth-ac`).
- `docs/` — ADR, phase plans, design docs, test strategy, Journal.
- `research/` — upstream research notes and plan; third-party clones were moved
  from `research/repos/` to `repos/reference/` at repo root.
- `repos/reference/`, `repos/benchmark/` — local third-party clones only
  (gitignored except `repos/README.md`); never clone elsewhere, never commit
  generated corpora.
- `scripts/`, `sysroot/`, `testdata/` — support assets; generated benchmark
  output stays outside version control.

## 6. Collaboration Conventions

- Parallel agents use separate git worktrees; never use `git stash` across
  agents' uncommitted work; rebase before pushing.
- Task dispatch must state absolute paths, file ownership, verification
  commands and prohibitions.
- Verification gate: `CGO_ENABLED=0 go test ./...`, `go vet ./...`,
  `GOOS=windows go build ./...`, `gofmt -l` empty; add `-race` for concurrency.
- Delete temporary scripts and intermediates after use; never treat
  unreproducible `/tmp` paths as deliverables.
- Do not commit generated 30k-file corpora, third-party clones, index databases,
  profiling output or benchmark results.
