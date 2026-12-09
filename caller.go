// Stack walking to resolve the call site of an instrumented AI call.
//
// Algorithm: walk outward from the SDK entry frame and return the first frame
// that is neither SDK-internal nor block-listed. The file is reported relative
// to the repo root; a frame outside the repo root reports the <external>
// sentinel (keeping its function name), and a walk that finds nothing reports
// <unknown> for both.
//
// Go specifics that matter:
//
//   - Frames are expanded with runtime.CallersFrames rather than resolved one
//     program counter at a time. The single-counter lookup reports only the
//     physical frame, so an inlined call site would be attributed to whichever
//     function the compiler inlined it into; CallersFrames expands inlined calls
//     back into their own frames, with their own file, line, and symbol.
//   - SDK frames are recognized primarily by their FUNCTION NAME prefix rather
//     than by file path. This needs no frame-skip count, and the trailing dot in
//     the prefix is load-bearing: it matches the SDK's root package (where all
//     SDK code lives) while NOT matching subpackages such as
//     internal/callerfixture, whose symbols continue with a slash. That is what
//     lets in-module test fixtures stand in for customer code.
//   - A second rule catches what the first cannot. When the compiler inlines an
//     SDK function into customer code, any CLOSURE that function creates is
//     re-parented and renamed after the destination: a closure written in this
//     module can show up on the stack as "github.com/acme/app.Serve.Wrap.func1",
//     with no SDK prefix left to match. Such a frame still reports the SDK's own
//     source file, so frames whose file sits in the SDK's source directory are
//     skipped too — the file-path mechanism the sibling SDKs use as their only
//     rule, kept here as a backstop.
//   - runtime.Callers only sees the CURRENT goroutine's stack. If a customer
//     hands the SDK call to a fresh goroutine whose entire body is the SDK call,
//     there is no user frame to attribute to and the walk degenerates. When the
//     customer's own function spawns the goroutine and calls the SDK inside it,
//     attribution correctly lands on that function.
//
// Performance: both the per-frame classification and the path relativization are
// cached, so the walk and the string work happen once per unique call site and
// every later call from that site is a map lookup.

package frugal

import (
	"path"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
)

// modulePath is this module's import path, known at compile time. It is the
// single source of truth for recognizing SDK frames.
const modulePath = "github.com/frugalco/frugal-sdk-go"

// sdkPackagePrefix matches the fully-qualified symbol names of every function in
// the SDK's root package — "…/frugal-sdk-go.StartAICall",
// "…/frugal-sdk-go.(*AICall).End", "…/frugal-sdk-go.safeCall.func1".
//
// The trailing dot is deliberate and must not be removed: without it the prefix
// would also swallow subpackages such as
// "…/frugal-sdk-go/internal/callerfixture.DoCall".
const sdkPackagePrefix = modulePath + "."

// callerFrameBudget bounds a single stack walk. The SDK contributes only a
// handful of frames, so this is far more headroom than the walk ever needs; a
// stack deeper than this in which every visible frame is SDK-internal or
// block-listed degenerates to the <unknown> sentinel.
const callerFrameBudget = 32

// callerCacheMaxSize bounds the resolution and path caches. Even a very large
// codebase has well under 10k distinct instrumented call sites. The caches are
// insert-only: once full they stop growing rather than evicting, so a
// pathological process degrades to uncached walks instead of unbounded memory.
const callerCacheMaxSize = 10_000

// callerInfo is a resolved call site.
type callerInfo struct {
	file     string
	function string
}

// frameKey identifies one expanded stack frame for the classification cache.
//
// The program counter alone is not enough. runtime.CallersFrames expands inlined
// calls into several frames that SHARE the physical frame's PC, so a PC-only key
// would let an inlined SDK frame ("skip") and the customer frame it was inlined
// into (a real call site) collide — and, since the cache is insert-only,
// permanently mis-attribute that call site. Adding the function name separates
// them at the cost of one string hash.
type frameKey struct {
	pc       uintptr
	function string
	// uncapped separates the classification a probe walk caches (no call-site
	// cap applied) from the capped one the AI-call walk caches for the same
	// frame, so neither can serve the other's result.
	uncapped bool
}

// cachedFrame is a frame's cached classification: either "this frame is skipped"
// or the call site it resolved to.
//
// The stored callerInfo is post-cap, mirroring the sibling SDKs: a site that was
// registered under the cardinality cap stays registered, and one that overflowed
// stays overflowed, which is what makes the cap first-come-first-served.
type cachedFrame struct {
	skip bool
	info callerInfo
}

// pathResult is a cached relativization of one absolute source path.
type pathResult struct {
	rel      string
	inRepo   bool
	computed bool
}

var (
	frameCacheMu sync.RWMutex
	frameCache   = make(map[frameKey]cachedFrame)

	pathCacheMu sync.RWMutex
	pathCache   = make(map[string]pathResult)
)

// Cardinality-cap state, first-come-first-served across the process.
var (
	capMu          sync.Mutex
	seenCallSites  = make(map[callerInfo]struct{})
	seenFiles      = make(map[string]struct{})
	capHitNotified bool
	capHitPending  bool
)

// mainModulePathOnce guards the one-time read of the build info.
var (
	mainModulePathOnce  sync.Once
	cachedMainModulePat string
)

// sdkSourceDirOnce guards the one-time lookup of this file's own directory.
var (
	sdkSourceDirOnce  sync.Once
	cachedSDKSourceir string
)

// sdkSourceDir returns the directory holding the SDK's own source files, as the
// compiler recorded it — an absolute path normally, and the module-relative
// "github.com/frugalco/frugal-sdk-go" under -trimpath. Either way it is the same
// form the frames being classified carry, because both come from this build.
func sdkSourceDir() string {
	sdkSourceDirOnce.Do(func() {
		if _, file, _, ok := runtime.Caller(0); ok {
			cachedSDKSourceir = path.Dir(file)
		}
	})
	return cachedSDKSourceir
}

// isSDKSourceFile reports whether a frame's source file belongs to the SDK
// itself.
//
// The SDK's own _test.go files are deliberately excluded. They sit in the same
// directory as the shipped code but are not part of it, and treating them as SDK
// internals would make it impossible for a test to stand in for customer code.
func isSDKSourceFile(file string) bool {
	if file == "" || strings.HasSuffix(file, "_test.go") {
		return false
	}
	dir := sdkSourceDir()
	return dir != "" && path.Dir(file) == dir
}

// mainModulePath returns the import path of the module that built this binary,
// or "" when the build info is unavailable.
//
// It serves two purposes: stripping the module prefix off reported function
// names, and relativizing source paths in -trimpath builds, where the compiler
// records files as "<modulePath>/pkg/foo.go" instead of an absolute path.
func mainModulePath() string {
	mainModulePathOnce.Do(func() {
		info, ok := debug.ReadBuildInfo()
		if !ok {
			return
		}
		cachedMainModulePat = info.Main.Path
	})
	return cachedMainModulePat
}

// resolveCaller walks the current goroutine's stack and returns the call site
// the metrics should be attributed to. It never fails: an unresolvable stack
// yields the <unknown> sentinels.
func resolveCaller(config *Config) callerInfo {
	var pcs [callerFrameBudget]uintptr
	// Skip runtime.Callers itself and resolveCaller; everything above is
	// classified by the SDK-package prefix rule rather than by a frame count.
	n := runtime.Callers(2, pcs[:])
	return resolveCallerFromPCs(config, pcs[:n])
}

// resolveCallerUncapped is resolveCaller without the call-site cardinality cap:
// the site is neither registered against FRUGAL_MAX_CALL_SITES nor degraded to
// the overflow sentinel. Probes use it so they stay off the gen-AI call-site
// budget, like the Node SDK's maxCallSites of 0.
func resolveCallerUncapped(config *Config) callerInfo {
	var pcs [callerFrameBudget]uintptr
	n := runtime.Callers(2, pcs[:])
	return resolveCallerFromPCsMode(config, pcs[:n], false)
}

// resolveCallerFromPCs is the walk proper, split out from resolveCaller so tests
// can drive it with a synthetic frame set (including an empty one, which is the
// only reliable way to exercise the exhausted-walk branch).
func resolveCallerFromPCs(config *Config, pcs []uintptr) callerInfo {
	return resolveCallerFromPCsMode(config, pcs, true)
}

// resolveCallerFromPCsMode is the walk; capped selects whether a resolved site
// goes through the call-site cardinality cap.
func resolveCallerFromPCsMode(config *Config, pcs []uintptr, capped bool) callerInfo {
	unknown := callerInfo{file: CallerFileUnknown, function: CallerFileUnknown}
	if len(pcs) == 0 {
		return unknown
	}
	frames := runtime.CallersFrames(pcs)
	for {
		frame, more := frames.Next()
		if frame.Function != "" || frame.File != "" {
			if info, ok := classifyFrame(config, frame, capped); ok {
				return info
			}
		}
		if !more {
			return unknown
		}
	}
}

// classifyFrame decides whether a frame is the call site. It returns ok=false
// when the frame must be skipped and the walk should continue outward.
func classifyFrame(config *Config, frame runtime.Frame, capped bool) (callerInfo, bool) {
	key := frameKey{pc: frame.PC, function: frame.Function, uncapped: !capped}

	frameCacheMu.RLock()
	cached, hit := frameCache[key]
	frameCacheMu.RUnlock()
	if hit {
		return cached.info, !cached.skip
	}

	info, ok := computeFrame(config, frame, capped)
	putFrame(key, cachedFrame{skip: !ok, info: info})
	return info, ok
}

// computeFrame does the uncached classification work for one frame.
func computeFrame(config *Config, frame runtime.Frame, capped bool) (callerInfo, bool) {
	if strings.HasPrefix(frame.Function, sdkPackagePrefix) || isSDKSourceFile(frame.File) {
		return callerInfo{}, false
	}
	rel, inRepo := relativizeFile(config, frame.File)
	if inRepo && isBlocked(rel, config.PathBlockList) {
		return callerInfo{}, false
	}
	file := CallerFileExternal
	if inRepo {
		file = rel
	}
	maxCallSites := config.MaxCallSites
	if !capped {
		maxCallSites = 0
	}
	return applyCap(file, functionName(frame.Function), maxCallSites), true
}

// putFrame stores a classification, respecting the insert-only cache bound.
func putFrame(key frameKey, value cachedFrame) {
	frameCacheMu.Lock()
	defer frameCacheMu.Unlock()
	if len(frameCache) >= callerCacheMaxSize {
		return
	}
	frameCache[key] = value
}

// functionName formats a runtime symbol name for the frugal.caller_function
// attribute: the symbol verbatim, minus the building module's import path.
//
// A customer function "github.com/acme/app/handlers.Serve" in module
// "github.com/acme/app" is reported as "handlers.Serve" — stable across
// machines, unique within the project, and readable. Symbols from outside the
// main module (including package main's own "main.main") pass through unchanged.
func functionName(symbol string) string {
	if symbol == "" {
		return CallerFileUnknown
	}
	if prefix := mainModulePath(); prefix != "" {
		if trimmed, ok := strings.CutPrefix(symbol, prefix+"/"); ok {
			return trimmed
		}
	}
	return symbol
}

// relativizeFile turns a frame's source path into a repo-relative path, caching
// the result per distinct path.
//
// The repo root and the build layout are fixed for the lifetime of a process, so
// the path alone is a sufficient cache key (the test reset hook clears the cache
// between cases, which is the only time they change).
func relativizeFile(config *Config, file string) (string, bool) {
	if file == "" {
		return "", false
	}

	pathCacheMu.RLock()
	cached, hit := pathCache[file]
	pathCacheMu.RUnlock()
	if hit && cached.computed {
		return cached.rel, cached.inRepo
	}

	rel, inRepo := computeRelativeFile(config, file)

	pathCacheMu.Lock()
	if len(pathCache) < callerCacheMaxSize {
		pathCache[file] = pathResult{rel: rel, inRepo: inRepo, computed: true}
	}
	pathCacheMu.Unlock()

	return rel, inRepo
}

// computeRelativeFile applies the two relativization strategies in order.
//
//  1. Strip the configured repo root. config.RepoRoot is already absolute and
//     symlink-resolved, matching the paths the compiler recorded.
//  2. Strip the main module's import path. Binaries built with -trimpath record
//     source files as "<modulePath>/pkg/foo.go" rather than as absolute paths,
//     and that form must relativize identically to an untrimmed build — the
//     platform joins call sites on frugal.caller_file, so the value has to be
//     byte-identical across CI builds.
//
// Neither strategy matching means the frame belongs to a dependency or the
// standard library: not in the repo.
func computeRelativeFile(config *Config, file string) (string, bool) {
	if rel, ok := stripPathPrefix(config.RepoRoot, file); ok {
		return rel, true
	}
	if rel, ok := stripPathPrefix(mainModulePath(), file); ok {
		return rel, true
	}
	return "", false
}

// stripPathPrefix removes a directory prefix from a slash-separated path.
func stripPathPrefix(prefix, path string) (string, bool) {
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" || path == "" {
		return "", false
	}
	if path == prefix {
		return "", true
	}
	return strings.CutPrefix(path, prefix+"/")
}

// isBlocked reports whether a repo-relative path sits under a block-list entry.
// Entries are repo-relative prefixes, already trimmed of surrounding slashes by
// the configuration layer.
func isBlocked(rel string, blockList []string) bool {
	for _, entry := range blockList {
		if entry == "" {
			continue
		}
		if rel == entry || strings.HasPrefix(rel, entry+"/") {
			return true
		}
	}
	return false
}

// applyCap enforces the call-site cardinality cap, first-come-first-served.
//
// Below the cap a site is registered and reported as-is. At the cap an unseen
// site degrades to a sentinel: partially (the file survives, the function
// becomes <overflow>) when that file already has a registered site, and fully
// otherwise. This keeps label cardinality bounded while preserving as much
// attribution as the already-registered sites allow.
//
// A non-positive maxCallSites disables the cap entirely.
func applyCap(file, function string, maxCallSites int) callerInfo {
	site := callerInfo{file: file, function: function}
	if maxCallSites <= 0 {
		return site
	}

	capMu.Lock()
	defer capMu.Unlock()

	if _, seen := seenCallSites[site]; seen {
		return site
	}
	if len(seenCallSites) < maxCallSites {
		seenCallSites[site] = struct{}{}
		seenFiles[file] = struct{}{}
		return site
	}
	if !capHitNotified {
		capHitNotified = true
		capHitPending = true
	}
	if _, seen := seenFiles[file]; seen {
		return callerInfo{file: file, function: CallerOverflow}
	}
	return callerInfo{file: CallerOverflow, function: CallerOverflow}
}

// consumeCapHitEvent reports the cap crossing exactly once per process.
//
// The emission layer calls it after each resolution; on true it emits one
// frugal.gen_ai.internal_errors{stage=cardinality_cap_hit} point and one
// warn-once diagnostic. Keeping the emission out of caller.go is what keeps the
// stack walk free of any dependency on the instrument layer.
func consumeCapHitEvent() bool {
	capMu.Lock()
	defer capMu.Unlock()
	if !capHitPending {
		return false
	}
	capHitPending = false
	return true
}

// resetCallerCachesForTests clears every cache and the cardinality-cap state.
func resetCallerCachesForTests() {
	frameCacheMu.Lock()
	clear(frameCache)
	frameCacheMu.Unlock()

	pathCacheMu.Lock()
	clear(pathCache)
	pathCacheMu.Unlock()

	capMu.Lock()
	clear(seenCallSites)
	clear(seenFiles)
	capHitNotified = false
	capHitPending = false
	capMu.Unlock()
}
