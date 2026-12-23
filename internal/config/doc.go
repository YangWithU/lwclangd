// Package config parses and validates .lwclangd.toml and optional
// compile_commands.json imports. It is pure: it performs no filesystem I/O,
// starts no goroutines, and holds no mutable package state. Callers pass file
// bytes and a base directory; all resolved paths are returned to the caller.
package config
