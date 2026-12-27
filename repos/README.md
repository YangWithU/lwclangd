# Local third-party repositories

This directory is for local third-party clones only. Everything under it is
ignored by git except this README. Do not commit cloned repositories, generated
benchmark corpora, or index databases.

## Layout

- `repos/reference/` — upstream projects cloned for research (formerly
  `research/repos/`). Keep each clone shallow and record the exact commit in
  `research/notes/` or the relevant design doc.
- `repos/benchmark/` — public repositories used as performance/memory benchmark
  bases (for example a pinned Linux kernel sparse checkout). Record the exact
  tag/commit and selected paths here or in `docs/PHASE4_PLAN.md`.

## Rules

- Do not clone repositories into other project directories or into `/tmp`;
  put them under `repos/`.
- Do not commit generated 30k-file benchmark corpora. The generator script
  creates them on demand; keep generated output outside version control.
- Remove temporary benchmark outputs after use; keep only pinned clones that
  are actively needed.
