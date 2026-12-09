// Package deeper is the second hop of the caller-attribution test fixtures. It
// exists so the tests have a call stack that genuinely spans two packages and
// two files, which is what makes the block-list "skip this frame and keep
// walking" behavior observable.
//
// It deliberately imports nothing — least of all the SDK — so that resolving a
// call site here exercises the same code path a customer's own package would.
package deeper

// Resolver resolves the current call site, returning the repo-relative file and
// the function name the SDK would attribute a call at this point to.
type Resolver func() (file string, function string)

// DoCall resolves from this file, so a stack that passes through it is
// attributed to internal/callerfixture/deeper/deeper.go.
func DoCall(resolve Resolver) (file string, function string) {
	return resolve()
}
