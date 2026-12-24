# synth-ac fixture

Synthetic "industry-shaped" AC controller project used by the Phase 3 corpus
acceptance work. It mirrors the real product layout closely enough to exercise
recursive Makefiles, shared `.mk` flags, cross-directory includes, Linux
network/system headers, libuv callbacks, protobuf-c generated headers, and
two-stage RPC/RADIUS code without depending on any external library.

## Layout

- Root `Makefile`: recursion only (`SUBDIRS`), no compilation.
- `common.mk`: shared `CC`/`CFLAGS`/`CPPFLAGS`, semantic include roots
  (`INCLUDES` and `-isystem` `SYS_INCLUDES`), and inclusion of the config files.
- `config/linux.mk`: Linux target defines (`__linux__`, `__GLIBC__`,
  `AC_ENABLE_RPC`, `AC_ENABLE_RADIUS`).
- `config/vendor.mk`: `AC_VENDOR_PROFILE` is intentionally unset so static
  Makefile analysis must keep both the `AC_VENDOR_NETWORK` and
  `AC_VENDOR_DEFAULT` branches as Unknown.
- `src/{main,auth,rpc,radius,ac}/Makefile`: per-directory Makefiles with
  `ROOT := ../..`, shared `common.mk`, per-directory `-D` flags, and
  non-semantic `-O2`/`-g`/`-fPIC` flags kept for build-shape realism. Only
  `-D`, `-I`, `-isystem` and `-std=` are semantic flags.
- `include/`: project headers (`ac_log.h`, `ac_types.h`, `auth_result.h`) with
  object-like/function-like macros, `#`/`##`, and conditional platform paths.
- `proto/auth.pb-c.h`: fake protobuf-c generated header with message structs,
  enums, `AUTH__...__INIT` macros, descriptors, and pack/unpack declarations.
- `third_party/protobuf-c/protobuf-c.h` and
  `third_party/libuv/include/uv.h`: minimal fake runtime headers. They are
  ordinary C headers for indexing; no real protobuf-c/libuv implementation is
  included.
- `src/`: libuv event loop and timer, unixsocket (`uv_pipe_*`), two-stage RPC
  client/server with length-prefixed frames, RADIUS packet/attribute codec with
  function-pointer table, session dispatch, auth policy, and logging.
- `tests/queries.json`: 50 acceptance queries covering definition/
  implementation/declaration (16), typeDefinition (8), hover (7), macro
  expansion hover (9), include resolution (8), and negative/guard cases (2).

## Using the fixture

The fixture is under `testdata/`, so the Go tool ignores it during module
builds. Tests copy it to a temporary directory before indexing so the checked-in
fixture stays read-only. A typical `.lwclangd.toml` for the fixture is:

```toml
[[root]]
name = "workspace"
path = "."
kind = "workspace"
includes = [".", "include", "src", "proto", "third_party", "third_party/libuv/include"]
```

The Makefile flags are not required for the Go fixture test; they are the
subject of the Makefile acceptance assertions. `src/auth/auth_policy.c` includes
`<linux/if_ether.h>` and `src/radius/radius_packet.c` includes `<arpa/inet.h>`
as designed; resolving those depends on the bundled Linux/glibc sysroot and is
not asserted on hosts before sysroot integration.

`tests/queries.json` is an array of 50 objects. Each entry carries:

- `id`, `file` (repo-relative to the fixture), `anchor` and `occurrence`
  (1-based occurrence of the anchor text in the file);
- `offset` (0-based UTF-8 byte offset to the target token), plus `line`
  (1-based) and `column` (1-based byte column) for human inspection;
- `method` (LSP-style query kind), `tier`, and `expected` (path/symbol/kind,
  hover contains/signature, macro expansion, include target, or negative
  acceptance criteria).

Anchors use no variadic macros; variadic macro support is deferred.

## Non-goals

- No real libuv/protobuf-c runtime, no network I/O, no real RADIUS
  cryptography/authentication.
- No C++ sources, no diagnostics, and no compiler invocation.
- Tests and CI must not run `make` or a C compiler; parsing is static.
- The fixture is not expected to compile or run as a real product.
