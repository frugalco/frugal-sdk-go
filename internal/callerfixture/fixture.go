// Package callerfixture provides realistic multi-package call stacks for the
// caller-attribution tests.
//
// The tests cannot simply call the resolver from a test function and assert on
// the result: an inline closure written in the test file would itself be the
// nearest call site, so the interesting shapes — a second package, a nested
// closure, a block-listed frame with real code behind it — would never appear on
// the stack. Driving resolution through this package produces those stacks for
// real.
//
// The resolver is passed in as a plain function value and this package imports
// nothing from the SDK, for two reasons. It keeps the fixture compilable by a
// normal `go build ./...` (the SDK's resolution seam only exists during `go
// test`), and it means the frames observed here are exactly the frames a
// customer package would produce.
//
// One contract the tests depend on: the passed-in resolver must be a closure
// created INSIDE the SDK's root package, so that its own frame is skipped by the
// SDK package-prefix rule and attribution lands on this package.
package callerfixture

import (
	"sync"

	"github.com/frugalco/frugal-sdk-go/internal/callerfixture/deeper"
)

// Resolver resolves the current call site, returning the repo-relative file and
// the function name the SDK would attribute a call at this point to.
type Resolver func() (file string, function string)

// DoCall resolves directly, so the nearest non-SDK frame is
// internal/callerfixture.DoCall in internal/callerfixture/fixture.go.
func DoCall(resolve Resolver) (file string, function string) {
	return resolve()
}

// DoCallInClosure resolves from inside an anonymous function, so the nearest
// non-SDK frame carries the runtime's generated closure name
// (internal/callerfixture.DoCallInClosure.funcN). Go symbols are never nameless,
// which is why this SDK has no <anonymous> sentinel.
//
// go:noinline pins the reported name. Inlining this function into its caller
// would move the closure with it and the runtime would rename it after its new
// home — a real effect worth knowing about, but not one this test should be
// asserting on by accident.
//
//go:noinline
func DoCallInClosure(resolve Resolver) (file string, function string) {
	inner := func() (string, string) {
		return resolve()
	}
	return inner()
}

// ViaDeeper resolves one package further in, so the nearest non-SDK frame is in
// the deeper subpackage and THIS function is the next frame out. Block-listing
// the deeper package is what makes the walk fall through to here.
func ViaDeeper(resolve Resolver) (file string, function string) {
	return deeper.DoCall(deeper.Resolver(resolve))
}

// ViaLibraryCallback hands the resolver straight to a standard-library hook, so
// the frames between the SDK and this function all sit outside the repo root —
// the shape of an SDK call made from inside a callback a library invokes (an
// http.RoundTripper, middleware). The walk must pass those frames and attribute
// the call to this function.
func ViaLibraryCallback(resolve Resolver) (file string, function string) {
	return sync.OnceValues(resolve)()
}

// ViaLibraryCallbackAgain is ViaLibraryCallback from a second call site. Both
// walks pass the same standard-library frames, so this one runs against frame
// classifications the first walk already cached.
func ViaLibraryCallbackAgain(resolve Resolver) (file string, function string) {
	return sync.OnceValues(resolve)()
}

// ViaHookBetweenLibraries resolves from an in-repo hook in the deeper package
// that sits between two runs of standard-library frames. Block-listing the
// deeper package leaves this function as the only eligible in-repo frame.
func ViaHookBetweenLibraries(resolve Resolver) (file string, function string) {
	return deeper.HookBetweenLibraries(deeper.Resolver(resolve))
}
