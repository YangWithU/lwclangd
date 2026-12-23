// Package macroexpand implements token-level C macro expansion.
//
// Expansion follows C11 6.10.3.4 using the hide-set algorithm: every token
// carries the set of macro names that must not be expanded again. The hide set
// is the correctness mechanism that terminates self-reference and mutual
// recursion; resource caps only protect against pathological input and are
// reported through Result.
//
// The package supports object-like macros, function-like macros with ordinary
// parameters, # stringization and ## token pasting (including placemarkers).
// Variadic macros are rejected explicitly. It is not a complete preprocessor:
// it performs no file lookup, condition evaluation or include handling.
//
// The package is pure. It performs no I/O, starts no processes and keeps no
// package-level mutable state. Callers supply visible definitions through a
// Resolver.
package macroexpand
