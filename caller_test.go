package frugal_test

import (
	"runtime"
	"strings"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
	"github.com/frugalco/frugal-sdk-go/internal/callerfixture"
)

// The exact strings the fixture package must resolve to. The Frugal platform
// joins call sites on these two attributes, so they are a wire contract, not an
// implementation detail: frugal.caller_file is repo-relative and
// frugal.caller_function is the runtime symbol minus the module path.
const (
	fixtureFile     = "internal/callerfixture/fixture.go"
	fixtureFunction = "internal/callerfixture.DoCall"
	deeperFile      = "internal/callerfixture/deeper/deeper.go"
	deeperFunction  = "internal/callerfixture/deeper.DoCall"
	viaDeeperFunc   = "internal/callerfixture.ViaDeeper"

	viaLibraryFunc      = "internal/callerfixture.ViaLibraryCallback"
	viaLibraryAgainFunc = "internal/callerfixture.ViaLibraryCallbackAgain"
	viaHookFunc         = "internal/callerfixture.ViaHookBetweenLibraries"
	hookClosurePrefix   = "internal/callerfixture/deeper.HookBetweenLibraries.func"
	// The fixtures' library frames come from sync.OnceValues. Its closures may be
	// inlined into the fixture and renamed after it
	// ("internal/callerfixture.ViaLibraryCallback.OnceValues[...].func1…"), but
	// the frame's file stays in the sync package, so it is still external and
	// its name still carries this marker.
	libraryFrameMarker = "OnceValues["
)

// callerConfig returns a configuration rooted at the real repo, which is what
// makes the fixture package resolve to a repo-relative path.
func callerConfig(t *testing.T) *frugal.Config {
	t.Helper()
	resetState(t)
	return &frugal.Config{ProjectID: "test-project", RepoRoot: repoRoot(t)}
}

func TestCallerAttributionFromFixturePackage(t *testing.T) {
	config := callerConfig(t)

	file, function := callerfixture.DoCall(frugal.ResolveCallerFunc(config))

	if file != fixtureFile {
		t.Errorf("file = %q, want %q", file, fixtureFile)
	}
	if function != fixtureFunction {
		t.Errorf("function = %q, want %q", function, fixtureFunction)
	}
}

// TestCallerSkipPrefixRequiresTrailingDot locks the single character that keeps
// the SDK-frame skip from swallowing the module's own subpackages. Without the
// trailing dot the prefix would also match
// "github.com/frugalco/frugal-sdk-go/internal/callerfixture.DoCall", the fixture
// frame would be skipped, and attribution would fall through to this test
// function — which is exactly what the assertions below detect.
func TestCallerSkipPrefixRequiresTrailingDot(t *testing.T) {
	config := callerConfig(t)

	if !strings.HasSuffix(frugal.SDKPackagePrefix, ".") {
		t.Fatalf("SDKPackagePrefix = %q, want a trailing dot", frugal.SDKPackagePrefix)
	}
	if got, want := frugal.SDKPackagePrefix, frugal.ModulePath+"."; got != want {
		t.Errorf("SDKPackagePrefix = %q, want %q", got, want)
	}

	subpackageSymbol := frugal.ModulePath + "/internal/callerfixture.DoCall"
	if strings.HasPrefix(subpackageSymbol, frugal.SDKPackagePrefix) {
		t.Errorf("prefix %q must not match subpackage symbol %q",
			frugal.SDKPackagePrefix, subpackageSymbol)
	}

	file, function := callerfixture.DoCall(frugal.ResolveCallerFunc(config))
	if file != fixtureFile || function != fixtureFunction {
		t.Errorf("fixture frame was skipped: got (%q, %q), want (%q, %q)",
			file, function, fixtureFile, fixtureFunction)
	}
}

func TestCallerAttributionThroughDeeperPackage(t *testing.T) {
	config := callerConfig(t)

	file, function := callerfixture.ViaDeeper(frugal.ResolveCallerFunc(config))

	if file != deeperFile {
		t.Errorf("file = %q, want %q", file, deeperFile)
	}
	if function != deeperFunction {
		t.Errorf("function = %q, want %q", function, deeperFunction)
	}
}

// TestCallerBlockListSkipsFrameAndWalksDeeper blocks the innermost user package
// and expects attribution to land on the next frame out rather than degrading to
// a sentinel.
func TestCallerBlockListSkipsFrameAndWalksDeeper(t *testing.T) {
	config := callerConfig(t)
	config.PathBlockList = []string{"internal/callerfixture/deeper"}

	file, function := callerfixture.ViaDeeper(frugal.ResolveCallerFunc(config))

	if file != fixtureFile {
		t.Errorf("file = %q, want %q", file, fixtureFile)
	}
	if function != viaDeeperFunc {
		t.Errorf("function = %q, want %q", function, viaDeeperFunc)
	}
}

// TestCallerBlockListMatchesWholeSegments blocks a string prefix of the deeper
// package that is not a path prefix: "deep" must not block "deeper".
func TestCallerBlockListMatchesWholeSegments(t *testing.T) {
	config := callerConfig(t)
	config.PathBlockList = []string{"internal/callerfixture/deep"}

	file, function := callerfixture.ViaDeeper(frugal.ResolveCallerFunc(config))

	if file != deeperFile || function != deeperFunction {
		t.Errorf("got (%q, %q), want (%q, %q)", file, function, deeperFile, deeperFunction)
	}
}

// foreignModule makes the fixtures third-party code for one test: the SDK is
// told the binary's main module is another one, so neither the module-path
// strip nor the main-module fallback claims the fixture frames.
func foreignModule(t *testing.T) {
	t.Helper()
	t.Cleanup(frugal.OverrideBuildInfoForTests(foreignModulePath, foreignModulePath))
}

const foreignModulePath = "example.com/not-this-module"

// TestCallerRepoRootMatchesWholeSegments uses a repo root that is a string
// prefix of the real one but not a path prefix, so frames fall outside it.
func TestCallerRepoRootMatchesWholeSegments(t *testing.T) {
	config := callerConfig(t)
	foreignModule(t)
	config.RepoRoot = config.RepoRoot[:len(config.RepoRoot)-1]

	file, _ := callerfixture.DoCall(frugal.ResolveCallerFunc(config))

	if file != frugal.CallerFileExternal {
		t.Errorf("file = %q, want %q", file, frugal.CallerFileExternal)
	}
}

// TestCallerOutsideRepoRootIsExternal points the repo root somewhere else and
// makes the fixtures third-party code, so every frame is outside the repo. The
// file degrades to the sentinel but the function name is deliberately kept — it
// is still useful attribution.
func TestCallerOutsideRepoRootIsExternal(t *testing.T) {
	config := callerConfig(t)
	foreignModule(t)
	config.RepoRoot = t.TempDir()

	file, function := callerfixture.DoCall(frugal.ResolveCallerFunc(config))

	if file != frugal.CallerFileExternal {
		t.Errorf("file = %q, want %q", file, frugal.CallerFileExternal)
	}
	if want := frugal.ModulePath + "/" + fixtureFunction; function != want {
		t.Errorf("function = %q, want %q (external frames keep their function)", function, want)
	}
}

// TestCallerMainModuleFrameOutsideRepoRootIsModuleRelative is the Docker
// multi-stage case: the binary was compiled in one directory and runs with a
// repo root that matches none of its paths. The main module's own frames are
// still the customer's code, so they report a module-relative file instead of
// <external> — through a library callback as well as directly.
func TestCallerMainModuleFrameOutsideRepoRootIsModuleRelative(t *testing.T) {
	config := callerConfig(t)
	config.RepoRoot = t.TempDir()

	file, function := callerfixture.DoCall(frugal.ResolveCallerFunc(config))
	if file != fixtureFile || function != fixtureFunction {
		t.Errorf("direct call = (%q, %q), want (%q, %q)", file, function, fixtureFile, fixtureFunction)
	}

	file, function = callerfixture.ViaLibraryCallback(frugal.ResolveCallerFunc(config))
	if file != fixtureFile || function != viaLibraryFunc {
		t.Errorf("library callback = (%q, %q), want (%q, %q)", file, function, fixtureFile, viaLibraryFunc)
	}
}

// TestModuleRelativeFile pins how a main-module symbol maps to a file relative
// to the module root, and that a symbol and file that disagree never join.
func TestModuleRelativeFile(t *testing.T) {
	const mod = "github.com/acme/platform/services/housekeeper"
	cases := []struct {
		name, file, function, mainPkg string
		want                          string
		ok                            bool
	}{
		{"subpackage method",
			"/src/platform/services/housekeeper/pkg/workflows/issue_explanations/openai.go",
			mod + "/pkg/workflows/issue_explanations.(*openAIClient).generateExplanation", mod,
			"pkg/workflows/issue_explanations/openai.go", true},
		{"closure", "/build/pkg/jobs/run.go", mod + "/pkg/jobs.Run.func1", mod, "pkg/jobs/run.go", true},
		{"generic type argument with a path",
			"/build/pkg/cache/cache.go", mod + "/pkg/cache.Get[github.com/acme/other/types.Key]", mod,
			"pkg/cache/cache.go", true},
		{"module root package", "/build/client.go", mod + ".NewClient", mod, "client.go", true},
		{"package main at the module root", "/build/main.go", "main.main", mod, "main.go", true},
		{"package main under cmd", "/build/cmd/server/main.go", "main.run", mod + "/cmd/server", "cmd/server/main.go", true},
		{"dependency symbol", "/go/pkg/mod/github.com/acme/lib@v1.0.0/do.go", "github.com/acme/lib.Do", mod, "", false},
		{"module path is only a string prefix", "/build/x.go", mod + "x/pkg.Do", mod, "", false},
		{"file in another directory than its package", "/build/other/openai.go",
			mod + "/pkg/workflows/issue_explanations.Explain", mod, "", false},
		{"main package outside the module", "/build/main.go", "main.main", "example.com/elsewhere", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := frugal.ModuleRelativeFile(tc.file, tc.function, mod, tc.mainPkg)
			if got != tc.want || ok != tc.ok {
				t.Errorf("ModuleRelativeFile = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestCallerVendoredFrameIsExternal pins that a dependency vendored under the
// repo root is passed over like any out-of-repo frame, so a library hook in a
// -mod=vendor build is attributed to the customer's code, not the library.
func TestCallerVendoredFrameIsExternal(t *testing.T) {
	config := callerConfig(t)
	root := config.RepoRoot

	if !frugal.FrameIsExternalForTests(config, root+"/vendor/github.com/acme/lib/client.go", "github.com/acme/lib.(*Client).Do") {
		t.Error("vendored frame classified as in-repo, want external")
	}
	if !frugal.FrameIsExternalForTests(config, root+"/svc/vendor/github.com/acme/lib/client.go", "github.com/acme/lib.(*Client).Do") {
		t.Error("frame vendored by a nested module classified as in-repo, want external")
	}
	if frugal.FrameIsExternalForTests(config, root+"/vendorish/app.go", "github.com/acme/app/vendorish.Run") {
		t.Error("in-repo frame under vendorish/ classified as external")
	}
}

// TestCallerExhaustedWalkIsUnknown drives the walk with no frames at all. A live
// goroutine always has at least its entry frame, so this synthetic path is the
// only reliable way to reach the degenerate branch — the same branch a
// goroutine whose entire body is the SDK call would hit.
func TestCallerExhaustedWalkIsUnknown(t *testing.T) {
	config := callerConfig(t)

	file, function := frugal.ResolveCallerFromPCs(config, nil)

	if file != frugal.CallerFileUnknown || function != frugal.CallerFileUnknown {
		t.Errorf("got (%q, %q), want (%q, %q)",
			file, function, frugal.CallerFileUnknown, frugal.CallerFileUnknown)
	}
}

// TestCallerGoroutineAttribution documents the goroutine-truncation caveat from
// the other side: runtime.Callers sees only the current goroutine's stack, so
// attribution lands on the function that IS the goroutine body, never on
// whatever spawned it.
func TestCallerGoroutineAttribution(t *testing.T) {
	config := callerConfig(t)
	resolve := frugal.ResolveCallerFunc(config)

	done := make(chan [2]string, 1)
	go goroutineBody(resolve, done)
	got := <-done

	if got[0] != "caller_test.go" {
		t.Errorf("file = %q, want %q", got[0], "caller_test.go")
	}
	if !strings.HasSuffix(got[1], ".goroutineBody") {
		t.Errorf("function = %q, want the goroutine's own body", got[1])
	}
}

func goroutineBody(resolve func() (string, string), out chan<- [2]string) {
	file, function := resolve()
	out <- [2]string{file, function}
}

// TestCallerClosureFunctionName covers Go's answer to the Node SDK's
// <anonymous> sentinel: closures always have a generated name, so there is no
// nameless-function case to sentinel.
func TestCallerClosureFunctionName(t *testing.T) {
	config := callerConfig(t)

	file, function := callerfixture.DoCallInClosure(frugal.ResolveCallerFunc(config))

	if file != fixtureFile {
		t.Errorf("file = %q, want %q", file, fixtureFile)
	}
	const prefix = "internal/callerfixture.DoCallInClosure.func"
	if !strings.HasPrefix(function, prefix) {
		t.Errorf("function = %q, want prefix %q", function, prefix)
	}
	if function == "" {
		t.Error("closure resolved to an empty function name")
	}
}

// TestCallerCacheReturnsIdenticalInfo exercises the per-frame cache: the second
// resolution from the same site must produce the same value without re-walking.
func TestCallerCacheReturnsIdenticalInfo(t *testing.T) {
	config := callerConfig(t)

	firstFile, firstFunc := callerfixture.DoCall(frugal.ResolveCallerFunc(config))
	secondFile, secondFunc := callerfixture.DoCall(frugal.ResolveCallerFunc(config))

	if firstFile != secondFile || firstFunc != secondFunc {
		t.Errorf("cached resolution drifted: (%q, %q) then (%q, %q)",
			firstFile, firstFunc, secondFile, secondFunc)
	}
	if firstFile != fixtureFile || firstFunc != fixtureFunction {
		t.Errorf("got (%q, %q), want (%q, %q)",
			firstFile, firstFunc, fixtureFile, fixtureFunction)
	}
}

// TestCallerFunctionNameStripsModulePath covers the caller_function format
// contract directly.
func TestCallerFunctionNameStripsModulePath(t *testing.T) {
	resetState(t)

	cases := []struct {
		name   string
		symbol string
		want   string
	}{
		{
			name:   "module package is stripped",
			symbol: frugal.ModulePath + "/internal/callerfixture.DoCall",
			want:   "internal/callerfixture.DoCall",
		},
		{
			name:   "package main passes through",
			symbol: "main.main",
			want:   "main.main",
		},
		{
			name:   "third-party symbols pass through",
			symbol: "github.com/other/lib/pkg.Do",
			want:   "github.com/other/lib/pkg.Do",
		},
		{
			name:   "empty symbol degrades to the unknown sentinel",
			symbol: "",
			want:   frugal.CallerFileUnknown,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := frugal.FunctionName(testCase.symbol); got != testCase.want {
				t.Errorf("FunctionName(%q) = %q, want %q", testCase.symbol, got, testCase.want)
			}
		})
	}
}

// TestCallerCapFirstComeFirstServed walks the whole cardinality-cap matrix:
// registration below the cap, partial overflow when the file is already known,
// full overflow when it is not, and the already-registered fast path.
func TestCallerCapFirstComeFirstServed(t *testing.T) {
	resetState(t)
	const maxCallSites = 2

	if file, function := frugal.ApplyCapForTests("a.go", "First", maxCallSites); file != "a.go" || function != "First" {
		t.Fatalf("first site = (%q, %q), want (a.go, First)", file, function)
	}
	if file, function := frugal.ApplyCapForTests("a.go", "Second", maxCallSites); file != "a.go" || function != "Second" {
		t.Fatalf("second site = (%q, %q), want (a.go, Second)", file, function)
	}

	// At cap, same file: the file survives, the function overflows.
	file, function := frugal.ApplyCapForTests("a.go", "Third", maxCallSites)
	if file != "a.go" || function != frugal.CallerOverflow {
		t.Errorf("partial overflow = (%q, %q), want (a.go, %q)", file, function, frugal.CallerOverflow)
	}

	// At cap, unseen file: both overflow.
	file, function = frugal.ApplyCapForTests("b.go", "Fourth", maxCallSites)
	if file != frugal.CallerOverflow || function != frugal.CallerOverflow {
		t.Errorf("full overflow = (%q, %q), want (%q, %q)",
			file, function, frugal.CallerOverflow, frugal.CallerOverflow)
	}

	// An already-registered site keeps reporting itself.
	file, function = frugal.ApplyCapForTests("a.go", "First", maxCallSites)
	if file != "a.go" || function != "First" {
		t.Errorf("registered site = (%q, %q), want (a.go, First)", file, function)
	}
}

// TestCallerCapDisabled covers the unlimited setting.
func TestCallerCapDisabled(t *testing.T) {
	resetState(t)

	for _, maxCallSites := range []int{0, -1} {
		for index := range 50 {
			file, function := frugal.ApplyCapForTests("a.go", string(rune('A'+index%26))+"Fn", maxCallSites)
			if file == frugal.CallerOverflow || function == frugal.CallerOverflow {
				t.Fatalf("max=%d overflowed at index %d", maxCallSites, index)
			}
		}
	}
	if frugal.ConsumeCapHitEvent() {
		t.Error("a disabled cap must never arm the cap-hit event")
	}
}

// TestCallerCapHitEventFiresExactlyOnce locks the one-shot contract the
// instrument layer relies on to emit a single internal_errors point.
func TestCallerCapHitEventFiresExactlyOnce(t *testing.T) {
	resetState(t)

	if frugal.ConsumeCapHitEvent() {
		t.Fatal("cap-hit event armed before any cap crossing")
	}
	frugal.ApplyCapForTests("a.go", "First", 1)
	if frugal.ConsumeCapHitEvent() {
		t.Fatal("cap-hit event armed while still below the cap")
	}

	frugal.ApplyCapForTests("a.go", "Second", 1)
	frugal.ApplyCapForTests("b.go", "Third", 1)

	if !frugal.ConsumeCapHitEvent() {
		t.Fatal("cap-hit event did not fire after the cap was crossed")
	}
	if frugal.ConsumeCapHitEvent() {
		t.Error("cap-hit event fired more than once")
	}
}

// TestCallerCapAppliesThroughTheWalk proves the cap is wired into resolution,
// not just reachable in isolation.
func TestCallerCapAppliesThroughTheWalk(t *testing.T) {
	config := callerConfig(t)
	config.MaxCallSites = 1

	file, function := callerfixture.DoCall(frugal.ResolveCallerFunc(config))
	if file != fixtureFile || function != fixtureFunction {
		t.Fatalf("first site = (%q, %q), want (%q, %q)", file, function, fixtureFile, fixtureFunction)
	}

	file, function = callerfixture.ViaDeeper(frugal.ResolveCallerFunc(config))
	if file != frugal.CallerOverflow || function != frugal.CallerOverflow {
		t.Errorf("second site = (%q, %q), want both %q", file, function, frugal.CallerOverflow)
	}
	if !frugal.ConsumeCapHitEvent() {
		t.Error("cap-hit event did not fire from the resolution path")
	}
}

// TestCallerConcurrentResolution hammers the caches and the cap state from many
// goroutines; it exists for the race detector.
func TestCallerConcurrentResolution(t *testing.T) {
	config := callerConfig(t)

	const goroutines = 16
	done := make(chan struct{}, goroutines)
	for range goroutines {
		go func() {
			defer func() { done <- struct{}{} }()
			for range 50 {
				file, function := callerfixture.DoCall(frugal.ResolveCallerFunc(config))
				if file != fixtureFile || function != fixtureFunction {
					t.Errorf("got (%q, %q), want (%q, %q)", file, function, fixtureFile, fixtureFunction)
					return
				}
			}
		}()
	}
	for range goroutines {
		<-done
	}
}

// TestCallerFrameCacheSeparatesCappedFromUncapped pins that a frame classified
// in one mode never leaks its cap decision into the other, in either order.
func TestCallerFrameCacheSeparatesCappedFromUncapped(t *testing.T) {
	for _, uncappedFirst := range []bool{true, false} {
		name := "capped first"
		if uncappedFirst {
			name = "uncapped first"
		}
		t.Run(name, func(t *testing.T) {
			config := callerConfig(t)
			config.MaxCallSites = 1
			// The fixture site takes the one slot, so the budget is full.
			callerfixture.DoCall(frugal.ResolveCallerFunc(config))

			var pcs [8]uintptr
			n := runtime.Callers(1, pcs[:])
			walk := pcs[:n]

			resolve := func(capped bool) (string, string) {
				return frugal.ResolveCallerFromPCsMode(config, walk, capped)
			}
			check := func(capped bool) {
				file, function := resolve(capped)
				overflow := file == frugal.CallerOverflow || function == frugal.CallerOverflow
				if capped && !overflow {
					t.Errorf("capped walk = %q/%q, want <overflow>", file, function)
				}
				if !capped && (overflow || file == frugal.Unknown || function == frugal.Unknown ||
					!strings.Contains(function, "TestCallerFrameCacheSeparatesCappedFromUncapped")) {
					t.Errorf("uncapped walk = %q/%q, want the real site", file, function)
				}
			}
			check(!uncappedFirst)
			check(uncappedFirst)
			check(!uncappedFirst)
		})
	}
}

// TestCallerWalksPastExternalFramesToRepoCode is the library-hook shape: the
// SDK call is made from a callback a library invokes, so library frames sit
// between the SDK and the customer's code. The walk passes them and attributes
// the call to the customer function further out.
func TestCallerWalksPastExternalFramesToRepoCode(t *testing.T) {
	config := callerConfig(t)

	file, function := callerfixture.ViaLibraryCallback(frugal.ResolveCallerFunc(config))

	if file != fixtureFile || function != viaLibraryFunc {
		t.Errorf("got (%q, %q), want (%q, %q)", file, function, fixtureFile, viaLibraryFunc)
	}
}

// TestCallerInRepoHookBeforeLibraryFramesWins pins that the walk still stops at
// the FIRST in-repo frame: an unblocked in-repo hook between library frames is
// the call site, even though more in-repo code sits further out.
func TestCallerInRepoHookBeforeLibraryFramesWins(t *testing.T) {
	config := callerConfig(t)

	file, function := callerfixture.ViaHookBetweenLibraries(frugal.ResolveCallerFunc(config))

	if file != deeperFile || !strings.HasPrefix(function, hookClosurePrefix) {
		t.Errorf("got (%q, %q), want (%q, %s*)", file, function, deeperFile, hookClosurePrefix)
	}
}

// TestCallerOnlyExternalFramesReportsFirstExternal puts every frame outside the
// repo (the fixtures become third-party code). The walk finds no in-repo site
// and falls back to the FIRST external frame it passed — the library frame
// nearest the SDK — not to the function further out.
func TestCallerOnlyExternalFramesReportsFirstExternal(t *testing.T) {
	config := callerConfig(t)
	foreignModule(t)
	config.RepoRoot = t.TempDir()

	file, function := callerfixture.ViaLibraryCallback(frugal.ResolveCallerFunc(config))

	if file != frugal.CallerFileExternal {
		t.Errorf("file = %q, want %q", file, frugal.CallerFileExternal)
	}
	if function == viaLibraryFunc || !strings.Contains(function, libraryFrameMarker) {
		t.Errorf("function = %q, want the first external frame (a %s frame)", function, libraryFrameMarker)
	}
}

// TestCallerBlockedHookBetweenExternalFrames blocks the in-repo hook that sits
// between two runs of library frames. The walk skips the hook, passes both
// library runs, and lands on the customer function.
func TestCallerBlockedHookBetweenExternalFrames(t *testing.T) {
	config := callerConfig(t)
	config.PathBlockList = []string{"internal/callerfixture/deeper"}

	file, function := callerfixture.ViaHookBetweenLibraries(frugal.ResolveCallerFunc(config))

	if file != fixtureFile || function != viaHookFunc {
		t.Errorf("got (%q, %q), want (%q, %q)", file, function, fixtureFile, viaHookFunc)
	}
}

// TestCallerCachedExternalFrameDoesNotEndWalk covers the frame cache's external
// state: a repeat call from one site resolves the same way, and a second site
// whose walk passes the same, already-cached library frames still walks on to
// its own customer function.
func TestCallerCachedExternalFrameDoesNotEndWalk(t *testing.T) {
	config := callerConfig(t)

	firstFile, firstFunc := callerfixture.ViaLibraryCallback(frugal.ResolveCallerFunc(config))
	if frugal.CachedExternalFramesForTests() == 0 {
		t.Fatal("the first walk cached no external frames; the test premise does not hold")
	}
	secondFile, secondFunc := callerfixture.ViaLibraryCallback(frugal.ResolveCallerFunc(config))
	if firstFile != secondFile || firstFunc != secondFunc {
		t.Errorf("cached resolution drifted: (%q, %q) then (%q, %q)",
			firstFile, firstFunc, secondFile, secondFunc)
	}
	if secondFile != fixtureFile || secondFunc != viaLibraryFunc {
		t.Errorf("repeat call = (%q, %q), want (%q, %q)", secondFile, secondFunc, fixtureFile, viaLibraryFunc)
	}

	file, function := callerfixture.ViaLibraryCallbackAgain(frugal.ResolveCallerFunc(config))
	if file != fixtureFile || function != viaLibraryAgainFunc {
		t.Errorf("second site = (%q, %q), want (%q, %q)", file, function, fixtureFile, viaLibraryAgainFunc)
	}
}

// TestCallerCapCountsOnlyTheChosenSite gives the cap a single slot. The library
// frames the walk passes must not take it: the customer function registers,
// keeps resolving to itself, and only a genuinely new site overflows.
func TestCallerCapCountsOnlyTheChosenSite(t *testing.T) {
	config := callerConfig(t)
	config.MaxCallSites = 1

	for range 2 {
		file, function := callerfixture.ViaLibraryCallback(frugal.ResolveCallerFunc(config))
		if file != fixtureFile || function != viaLibraryFunc {
			t.Fatalf("site = (%q, %q), want (%q, %q)", file, function, fixtureFile, viaLibraryFunc)
		}
	}
	if frugal.ConsumeCapHitEvent() {
		t.Fatal("cap-hit event fired with a single site registered")
	}

	file, function := callerfixture.DoCall(frugal.ResolveCallerFunc(config))
	if file != fixtureFile || function != frugal.CallerOverflow {
		t.Errorf("new site = (%q, %q), want (%q, %q)", file, function, fixtureFile, frugal.CallerOverflow)
	}
	if !frugal.ConsumeCapHitEvent() {
		t.Error("cap-hit event did not fire when a second site crossed the cap")
	}
}
