// Package deeper is the second hop of the caller-attribution test fixtures. It
// exists so the tests have a call stack that genuinely spans two packages and
// two files, which is what makes the block-list "skip this frame and keep
// walking" behavior observable.
//
// It deliberately imports only the standard library — never the SDK — so that resolving a
// call site here exercises the same code path a customer's own package would.
package deeper

import "sync"

// Resolver resolves the current call site, returning the repo-relative file and
// the function name the SDK would attribute a call at this point to.
type Resolver func() (file string, function string)

// DoCall resolves from this file, so a stack that passes through it is
// attributed to internal/callerfixture/deeper/deeper.go.
func DoCall(resolve Resolver) (file string, function string) {
	return resolve()
}

// HookBetweenLibraries puts an in-repo hook between two runs of
// standard-library frames: the outer sync.OnceValues calls hook (this
// package's closure), and hook hands the resolver to an inner sync.OnceValues.
//
// go:noinline keeps the closure named after this package; inlined into its
// caller it would be renamed after the caller's package and escape a block
// list on this one.
//
//go:noinline
func HookBetweenLibraries(resolve Resolver) (file string, function string) {
	hook := func() (string, string) {
		return sync.OnceValues(resolve)()
	}
	return sync.OnceValues(hook)()
}
