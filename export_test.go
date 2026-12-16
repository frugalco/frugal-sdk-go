package frugal

// Test-only seams.
//
// Go's export_test.go idiom replaces the sibling SDKs' public
// reset_*_for_tests / resetXForTests hooks: the identifiers below are visible
// to the frugal_test package (and to nothing else, since this file is only
// compiled during `go test`), which keeps them out of the shipped API. Later
// milestones add the public-API seams here.

import (
	"context"
	"math"
	"runtime"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// Module state resets, mirroring python's reset_*_for_tests helpers.
var (
	// ResetDebugForTests clears the debug callback, replay buffer, and once-keys.
	ResetDebugForTests = resetDebugForTests
	// ResetProviderWarningsForTests clears the bounded invalid-value warn state.
	ResetProviderWarningsForTests = resetProviderWarningsForTests
	// ResetConfigWarningStateForTests re-arms the one-shot disabled warning.
	ResetConfigWarningStateForTests = resetConfigWarningStateForTests
	// ResetCallerCachesForTests clears the caller caches and cap state.
	ResetCallerCachesForTests = resetCallerCachesForTests
	// ResetInstrumentsForTests drops the lazily built instrument singleton.
	ResetInstrumentsForTests = resetInstrumentsForTests
	// ResetAutoShutdownForTests uninstalls the signal handler and re-arms the
	// EnableAutoShutdown install guard.
	ResetAutoShutdownForTests = resetAutoShutdownForTests
	// ResetProcessConfigForTests drops the configuration loaded once per
	// process so the next entry-point call loads it again.
	ResetProcessConfigForTests = resetProcessConfigForTests
)

// Internal entry points the black-box tests need to drive.
var (
	// EmitLog emits a structural diagnostic.
	EmitLog = emitLog
	// EmitLogOnce emits a structural diagnostic at most once per key.
	EmitLogOnce = emitLogOnce
	// DebugBufferLen reports how many diagnostics are currently buffered.
	DebugBufferLen = debugBufferLenForTests
	// ParseHeaders exposes OTLP header-string parsing.
	ParseHeaders = parseHeaders
	// Truthy exposes the FRUGAL_DISABLED truthiness rule.
	Truthy = truthy
	// SafeCall runs a function so a panic inside it is recorded, not propagated.
	SafeCall = safeCall
	// ConsumeCapHitEvent reports the one-shot cardinality-cap crossing.
	ConsumeCapHitEvent = consumeCapHitEvent
	// ApplyCapForTests exposes the cardinality-cap decision directly.
	ApplyCapForTests = applyCapForTests
	// ApplyModelCap exposes the model-cap decision directly.
	ApplyModelCap = applyModelCap
	// ConsumeModelCapHitEvent reports the one-shot model-cap crossing.
	ConsumeModelCapHitEvent = consumeModelCapHitEvent
	// ResetModelCapForTests clears the model registry and re-arms its event.
	ResetModelCapForTests = resetModelCapForTests
	// FunctionName exposes the frugal.caller_function formatting rule.
	FunctionName = functionName
	// MainModulePath exposes the module path the binary was built from.
	MainModulePath = mainModulePath
	// DurationBuckets are the duration histogram's explicit bucket boundaries.
	DurationBuckets = durationBuckets
	// AgentTurnBuckets are the agent-turn histogram's explicit bucket boundaries.
	AgentTurnBuckets = agentTurnBuckets
	// OutputCapUtilizationBuckets are the cap-utilization view's boundaries.
	OutputCapUtilizationBuckets = outputCapUtilizationBuckets
	// TokenUsageBuckets are the token-usage view's boundaries.
	TokenUsageBuckets = tokenUsageBuckets
	// HistoryBucket maps a message count onto the frugal.history_bucket value.
	HistoryBucket = historyBucket
	// ProcessConfigForTests returns the configuration the entry points use,
	// loading it on first use.
	ProcessConfigForTests = processConfig
	// AttrsWith exposes the per-emission attribute copy, whose no-aliasing
	// guarantee is what keeps a chain of emissions from corrupting each other.
	AttrsWith = attrsWith
	// ErrorTypeName exposes the frugal.error.type derivation rule.
	ErrorTypeName = errorTypeName
	// PanicAsError exposes the recovered-panic-to-error adapter.
	PanicAsError = panicAsError
	// AutoShutdownInstalls reports how many times a signal handler was actually
	// installed, so the idempotency test can tell "returned early" from
	// "installed again".
	AutoShutdownInstalls = autoShutdownInstallsForTests
)

// SetSetupFailureHookForTests makes handle construction fail (or panic) so the
// setup-failure path can be exercised. Passing nil restores normal behavior.
//
// It is the Go analogue of the Python suite's monkeypatch of track.start_call:
// no environment can make the meter provider or the OTLP exporter fail to build,
// so without a seam the path is untestable.
func SetSetupFailureHookForTests(hook func() error) {
	setupFailureHook = hook
}

// SetBuildInstrumentsForTests replaces the instrument build step, so a build
// failure can be produced on demand. Passing nil restores the real build.
func SetBuildInstrumentsForTests(build func(*Config) (*InstrumentsForTests, error)) {
	if build == nil {
		buildInstrumentsFunc = buildInstruments
		return
	}
	buildInstrumentsFunc = build
}

// SetLoadConfigForTests replaces the parser the process-wide configuration
// getter calls on first use, so a test can count or intercept the load. Passing
// nil restores LoadConfig. ResetAllForTests also restores it.
func SetLoadConfigForTests(load func() *Config) {
	if load == nil {
		loadConfigFunc = LoadConfig
		return
	}
	loadConfigFunc = load
}

// CapHitMessage is the one-shot cardinality-cap diagnostic, asserted verbatim.
const CapHitMessage = capHitMessage

// ModelCapHitMessage is the one-shot model-cap diagnostic, asserted verbatim.
const ModelCapHitMessage = modelCapHitMessage

// ErrorTypeUnknown is the label used for a failure with no determinable type.
const ErrorTypeUnknown = errorTypeUnknown

// OTel seams. BuildFromReader is the important one: it builds the real provider
// and instruments on top of a caller-supplied reader, which is what lets tests
// substitute a ManualReader and read points back synchronously.
var (
	// BuildFromReader builds instruments over an arbitrary reader.
	BuildFromReader = buildFromReader
	// BuildExporter builds the configured exporter, already health-wrapped.
	BuildExporter = buildExporter
	// FrugalTemporality is the pinned per-instrument-kind export temporality.
	FrugalTemporality = frugalTemporality
	// ScanForOverflow lists the instruments carrying an OTel overflow point.
	ScanForOverflow = scanForOverflow
	// GetInstruments returns the lazily built instrument singleton.
	GetInstruments = getInstruments
	// SetInstrumentsForTests installs a pre-built instrument set as the singleton.
	SetInstrumentsForTests = setInstrumentsForTests
	// CurrentInstruments returns the singleton without building it.
	CurrentInstruments = currentInstruments
	// FlushMetrics forces an export without tearing the provider down.
	FlushMetrics = flushMetrics
	// ShutdownMetrics tears the provider down and drops the singleton.
	ShutdownMetrics = shutdownMetrics
)

// Internal bounds asserted by the tests.
const (
	// MaxDebugBuffer is the debug replay buffer cap.
	MaxDebugBuffer = maxDebugBuffer
	// MaxTrackedInvalid is the bounded warn-once cap on distinct invalid values.
	MaxTrackedInvalid = maxTrackedInvalid
	// MaxCustomProviders is the FRUGAL_CUSTOM_PROVIDERS cap.
	MaxCustomProviders = maxCustomProviders
	// MaxComponents is the FRUGAL_COMPONENTS cap.
	MaxComponents = maxComponents
	// MaxCustomLabels is the FRUGAL_CUSTOM_LABEL allowlist cap.
	MaxCustomLabels = maxCustomLabels
	// CallerCacheMaxSize is the insert-only bound on the caller caches.
	CallerCacheMaxSize = callerCacheMaxSize
	// SDKPackagePrefix is the function-name prefix that marks an SDK frame.
	SDKPackagePrefix = sdkPackagePrefix
	// ModulePath is this module's import path.
	ModulePath = modulePath
)

// OperationsOrdered is the accepted-operation vocabulary, in the order the
// coercion diagnostic lists it.
var OperationsOrdered = operationsOrdered

// ResolveCaller resolves the current call site, returning the repo-relative
// file and the formatted function name.
func ResolveCaller(config *Config) (file string, function string) {
	info := resolveCaller(config)
	return info.file, info.function
}

// ResolveCallerFunc returns a zero-argument resolver bound to config.
//
// The returned closure is defined INSIDE package frugal, so its own stack frame
// carries the SDK package prefix and is skipped by the walk. That is what lets a
// fixture package call the resolver and still be the attributed call site — a
// closure written in the test package would be attributed to the test instead.
//
// go:noinline is required, not cosmetic. If this function were inlined into the
// test package, the closure would be created there and the runtime would rename
// it after its new home ("…frugal-sdk-go_test.TestX.ResolveCallerFunc.func1"),
// losing the SDK prefix and turning the seam itself into the attributed call
// site.
//
//go:noinline
func ResolveCallerFunc(config *Config) func() (string, string) {
	return func() (string, string) {
		info := resolveCaller(config)
		return info.file, info.function
	}
}

// ResolveCallerFromPCs drives the walk over a synthetic frame set. Passing no
// program counters is the only reliable way to exercise the exhausted-walk
// branch, since a real goroutine always has at least its entry frame.
func ResolveCallerFromPCs(config *Config, pcs []uintptr) (file string, function string) {
	info := resolveCallerFromPCs(config, pcs)
	return info.file, info.function
}

// ModuleRelativeFile exposes the main-module fallback of the path
// relativization.
var ModuleRelativeFile = moduleRelativeFile

// OverrideBuildInfoForTests makes the SDK believe the binary was built from
// another main module and main package, so in-module fixtures count as
// third-party code. The returned function restores the real values. Both this
// function and the restore function reset the caller caches, which hold
// results computed under either set of values.
func OverrideBuildInfoForTests(modPath, mainPkgPath string) (restore func()) {
	readBuildInfo()
	realMod, realPkg := cachedMainModulePat, cachedMainPackagePat
	cachedMainModulePat, cachedMainPackagePat = modPath, mainPkgPath
	resetCallerCachesForTests()
	return func() {
		cachedMainModulePat, cachedMainPackagePat = realMod, realPkg
		resetCallerCachesForTests()
	}
}

// FrameIsExternalForTests reports whether the walk classifies a frame with this
// source file and function as external: outside the repo root, or vendored.
func FrameIsExternalForTests(config *Config, file, function string) bool {
	class, _ := computeFrame(config, runtime.Frame{File: file, Function: function})
	return class == frameExternal
}

// CachedExternalFramesForTests counts the frame-cache entries classified as
// outside the repo root, so a test can confirm a later walk really ran against
// cached external frames.
func CachedExternalFramesForTests() int {
	frameCacheMu.RLock()
	defer frameCacheMu.RUnlock()
	count := 0
	for _, cached := range frameCache {
		if cached.class == frameExternal {
			count++
		}
	}
	return count
}

// applyCapForTests exposes the cardinality-cap decision without a stack walk.
func applyCapForTests(file, function string, maxCallSites int) (string, string) {
	info := applyCap(file, function, maxCallSites)
	return info.file, info.function
}

// EmitForTests records one point on the named instrument. Counters take the
// value truncated to an integer.
func EmitForTests(built *instruments, metricName string, value float64, attrs []attribute.KeyValue) {
	ctx := context.Background()
	switch metricName {
	case MetricOperationDuration:
		built.operationDuration.Record(ctx, value, attrs)
	case MetricTokenUsage:
		built.tokenUsage.Record(ctx, value, attrs)
	case MetricCacheReadTokens:
		built.cacheReadTokens.Record(ctx, value, attrs)
	case MetricCacheWriteTokens:
		built.cacheWriteTokens.Record(ctx, value, attrs)
	case MetricReasoningTokens:
		built.reasoningTokens.Record(ctx, value, attrs)
	case MetricOutputCapUtilization:
		built.outputCapUtilization.Record(ctx, value, attrs)
	case MetricAgentTurns:
		built.agentTurns.Record(ctx, value, attrs)
	case MetricHistoryDepth:
		built.historyDepth.Record(ctx, value, attrs)
	case MetricFewShotCount:
		built.fewShotCount.Record(ctx, value, attrs)
	case MetricFewShotTokens:
		built.fewShotTokens.Record(ctx, value, attrs)
	case MetricNoiseRatio:
		built.noiseRatio.Record(ctx, value, attrs)
	case MetricStructuredOutputHint:
		built.structuredOutputHint.Add(ctx, int64(value), attrs)
	case MetricCachePrefixStable:
		built.cachePrefixStable.Add(ctx, int64(value), attrs)
	case MetricDuplicateRequests:
		built.duplicateRequests.Add(ctx, int64(value), attrs)
	case MetricCalls:
		built.calls.Add(ctx, int64(value), attrs)
	case MetricCacheWriteTokensByTTL:
		built.cacheWriteTokensByTTL.Add(ctx, int64(value), attrs)
	case MetricErrors:
		built.errors.Add(ctx, int64(value), attrs)
	case MetricInternalErrors:
		built.internalErrors.Add(ctx, int64(value), attrs)
	default:
		panic("EmitForTests: unknown metric " + metricName)
	}
}

// WrapExporterForHealth adds the export-failure and overflow diagnostics to an
// exporter, with no project or customer identity.
func WrapExporterForHealth(inner sdkmetric.Exporter) sdkmetric.Exporter {
	return wrapExporterForHealth(inner, exporterIdentity{})
}

// WrapExporterWithIdentityForTests is WrapExporterForHealth with the identity
// buildExporter would pass from a Config.
func WrapExporterWithIdentityForTests(inner sdkmetric.Exporter, projectID, customerID string) sdkmetric.Exporter {
	return wrapExporterForHealth(inner, exporterIdentity{projectID: projectID, customerID: customerID})
}

// OverflowMessage is the per-instrument overflow diagnostic, asserted verbatim.
var OverflowMessage = overflowMessage

// panickingCounter is a counter whose every Add panics.
type panickingCounter struct{}

// Add always panics.
func (panickingCounter) Add(context.Context, int64, []attribute.KeyValue) {
	panic("internal_errors counter exploded")
}

// PanickingInternalErrorsForTests returns a copy of built whose internal_errors
// counter panics on every Add, so the diagnostics' panic guards can be driven.
func PanickingInternalErrorsForTests(built *instruments) *instruments {
	clone := *built
	clone.internalErrors = panickingCounter{}
	return &clone
}

// ReaderForTests is the reader type BuildFromReader accepts, re-exported so the
// test package can name it without importing the SDK metric package under an
// alias.
type ReaderForTests = sdkmetric.Reader

// InstrumentsForTests is an exported alias for the unexported instrument set, so
// the black-box test package can hold and pass one around by name.
type InstrumentsForTests = instruments

// Probe seams.
var (
	// SetProbeClockForTests overrides the probe wall clock and sampling draw;
	// a nil function keeps the real one.
	SetProbeClockForTests = setProbeClockForTests
	// FormatSampleRate renders a rate as the frugal.sample_rate label value.
	FormatSampleRate = formatSampleRate
)

// ProbePatterns are the probe validation regexes, keyed by the name of the
// matching constant in the Node SDK's probe module.
var ProbePatterns = map[string]string{
	"NAME_RE":       probeNameRE.String(),
	"HYPOTHESIS_RE": probeHypothesis.String(),
	"LABEL_KEY_RE":  probeLabelKeyRE.String(),
}

// ProbeLimits are the probe validation limits, keyed by the name of the
// matching constant in the Node SDK's probe module.
var ProbeLimits = map[string]int{
	"MAX_LABEL_KEYS":        maxProbeLabelKeys,
	"MAX_VALUES_PER_LABEL":  maxProbeValuesPerLabel,
	"MAX_VALUE_LENGTH":      maxProbeValueLength,
	"MAX_KEYS_LIMIT":        maxProbeKeysLimit,
	"MAX_EXPIRY_DAYS_AHEAD": maxProbeExpiryDays,
}

// SetProbeFailureHookForTests runs hook just before a probe point is recorded,
// so a test can make emission panic. Passing nil removes it.
func SetProbeFailureHookForTests(hook func()) {
	probeFailureHook = hook
}

// ResolveCallerFromPCsMode drives the walk over a synthetic frame set in the
// capped (gen-AI) or uncapped (probe) mode.
func ResolveCallerFromPCsMode(config *Config, pcs []uintptr, capped bool) (file string, function string) {
	info := resolveCallerFromPCsMode(config, pcs, capped)
	return info.file, info.function
}

// ProbeKeySetSize reports how many hashed keys a repeat-ratio handle holds.
func ProbeKeySetSize(handle *RepeatRatioHandle) int {
	return handle.keys.size()
}

// Prompt analyzer seams. The analyzer's input is the internal promptInput, since
// CallInfo does not carry prompt content on this layer.

// PromptInput is the raw request content the analyzer is built from.
type PromptInput = promptInput

// AnalysisForTests is the exported view of the analyzer's output for one input.
type AnalysisForTests struct {
	// Present reports whether a payload exists (some prompt field was set).
	Present bool
	// Degraded reports that a field could not be encoded.
	Degraded bool

	SystemHash string
	UserHash   string
	ToolsHash  string
	SchemaHash string

	FewShotCount         *int
	FewShotTokens        *int
	NoiseRatio           *float64
	StructuredOutputHint bool

	Mode            string
	HistoryDepth    int
	HasHistoryDepth bool
}

// AnalyzeForTests builds the payload for in and runs the whole analysis.
func AnalyzeForTests(in PromptInput) AnalysisForTests {
	payload, degraded := buildPayload(in)
	result := analyzeRequest(payload)
	depth, hasDepth := historyDepth(payload)
	return AnalysisForTests{
		Present:              payload != nil,
		Degraded:             degraded,
		SystemHash:           result.systemHash,
		UserHash:             result.userHash,
		ToolsHash:            result.toolsHash,
		SchemaHash:           result.schemaHash,
		FewShotCount:         result.fewShotCount,
		FewShotTokens:        result.fewShotTokens,
		NoiseRatio:           result.noiseRatio,
		StructuredOutputHint: result.structuredOutputHint,
		Mode:                 structuredOutputMode(payload),
		HistoryDepth:         depth,
		HasHistoryDepth:      hasDepth,
	}
}

// RequestSignatureForTests builds the payload for in and returns its duplicate
// signature ("" when there is no messages list).
func RequestSignatureForTests(in PromptInput, model, callSiteID string) string {
	payload, _ := buildPayload(in)
	return requestSignature(payload, model, callSiteID)
}

// ShouldSampleForTests exposes the deterministic sampling decision.
var ShouldSampleForTests = shouldSample

// EstimateTokensForTests exposes the chars/4 token estimate.
var EstimateTokensForTests = estimateTokens

// BlockHashesForTests are one call site's four block hashes.
type BlockHashesForTests struct {
	System, User, Tools, Schema string
}

// BlockHashLRUForTests wraps the block-hash LRU for the black-box tests.
type BlockHashLRUForTests struct{ lru *blockHashLRU }

// NewBlockHashLRUForTests builds an LRU; a non-positive capacity means 500.
func NewBlockHashLRUForTests(capacity int) *BlockHashLRUForTests {
	return &BlockHashLRUForTests{lru: newBlockHashLRU(capacity)}
}

// SharedBlockHashLRUForTests returns the process-wide LRU, creating it with
// capacity on first use.
func SharedBlockHashLRUForTests(capacity int) *BlockHashLRUForTests {
	return &BlockHashLRUForTests{lru: getSharedBlockHashLRU(capacity)}
}

// Get returns the stored hashes for a call site.
func (l *BlockHashLRUForTests) Get(site string) (BlockHashesForTests, bool) {
	h, ok := l.lru.get(site)
	return BlockHashesForTests{System: h.system, User: h.user, Tools: h.tools, Schema: h.schema}, ok
}

// Set stores the hashes for a call site.
func (l *BlockHashLRUForTests) Set(site string, h BlockHashesForTests) {
	l.lru.set(site, blockHashes{system: h.System, user: h.User, tools: h.Tools, schema: h.Schema})
}

// Swap stores the hashes and returns the previous ones.
func (l *BlockHashLRUForTests) Swap(site string, h BlockHashesForTests) (BlockHashesForTests, bool) {
	prev, ok := l.lru.swap(site, blockHashes{system: h.System, user: h.User, tools: h.Tools, schema: h.Schema})
	return BlockHashesForTests{System: prev.system, User: prev.user, Tools: prev.tools, Schema: prev.schema}, ok
}

// Size is the number of tracked call sites.
func (l *BlockHashLRUForTests) Size() int { return l.lru.size() }

// Clear drops every entry.
func (l *BlockHashLRUForTests) Clear() { l.lru.clear() }

// Same reports whether two wrappers share one underlying LRU.
func (l *BlockHashLRUForTests) Same(other *BlockHashLRUForTests) bool { return l.lru == other.lru }

// BloomFilterForTests wraps the rotating duplicate filter for the black-box
// tests.
type BloomFilterForTests struct{ filter *rotatingBloomFilter }

// NewBloomFilterForTests builds a filter. Non-positive arguments fall back to
// the Default* values, exactly as for a hand-built zero Config.
func NewBloomFilterForTests(capacity int, fpRate float64, generations int, window time.Duration) *BloomFilterForTests {
	return &BloomFilterForTests{filter: newRotatingBloomFilter(bloomOptions{
		capacity: capacity, fpRate: fpRate, generations: generations, window: window,
	})}
}

// SharedDuplicateFilterForTests returns the process-wide filter for config, or
// nil when duplicate detection is off.
func SharedDuplicateFilterForTests(config *Config) *BloomFilterForTests {
	filter := getSharedDuplicateFilter(config)
	if filter == nil {
		return nil
	}
	return &BloomFilterForTests{filter: filter}
}

// SeenBeforeAt classifies and inserts a signature at atMs milliseconds after the
// filter's creation.
func (b *BloomFilterForTests) SeenBeforeAt(signature string, atMs int64) (string, error) {
	return b.filter.seenBeforeAt(signature, time.Duration(atMs)*time.Millisecond)
}

// SeenBefore classifies and inserts a signature on the real monotonic clock.
func (b *BloomFilterForTests) SeenBefore(signature string) (string, error) {
	return b.filter.seenBefore(signature)
}

// Clear drops all filter state.
func (b *BloomFilterForTests) Clear() { b.filter.clear() }

// Same reports whether two wrappers share one underlying filter.
func (b *BloomFilterForTests) Same(other *BloomFilterForTests) bool { return b.filter == other.filter }

// Params reports the resolved sizing: bits, hash positions, generations and the
// rotation interval.
func (b *BloomFilterForTests) Params() (bits uint64, hashes, generations int, rotate time.Duration) {
	return b.filter.m, b.filter.k, b.filter.generations, b.filter.rotate
}

// BloomParamsForTests exposes the Bloom sizing formula.
var BloomParamsForTests = bloomParams

// PreparedCallForTests is what a call keeps after StartAICall has prepared its
// prompt fields: the memory-bound view of the sampling split.
type PreparedCallForTests struct {
	HasPayload bool
	Sampled    bool
	// SnapshotKept reports whether the call context holds the full normalized
	// snapshot (the payload pointer is non-nil).
	SnapshotKept bool
	// RawInputKept reports whether the raw prompt input survived preparation.
	RawInputKept bool
	Signature    string
	Depth        int
	HasDepth     bool
	Mode         string
	ModeDeclared bool
}

// PrepareCallForTests runs the Start-time preparation of info's prompt fields
// for config at a fixed call site and returns what the call context retains.
func PrepareCallForTests(config *Config, info CallInfo) PreparedCallForTests {
	call := info.callContext()
	call = preparePrompt(config, nil, call, callerInfo{file: "site.go", function: "pkg.Site"})
	return PreparedCallForTests{
		HasPayload:   call.hasPayload,
		Sampled:      call.sampled,
		SnapshotKept: call.payload != nil,
		RawInputKept: call.hasPromptInput || call.prompt.Messages != nil || call.prompt.System != nil ||
			call.prompt.Tools != nil || call.prompt.ResponseFormat != nil || call.prompt.PreviousResponseID != "",
		Signature:    call.signature,
		Depth:        call.derivedDepth,
		HasDepth:     call.hasDerivedDepth,
		Mode:         call.structuredOutputMode,
		ModeDeclared: call.structuredOutputModeDeclared,
	}
}

// InstallUnallocatableDuplicateFilterForTests installs a shared duplicate filter
// whose lazy allocation fails, to drive the duplicate_detection stage.
func InstallUnallocatableDuplicateFilterForTests() {
	sharedDuplicateFilter.Store(&rotatingBloomFilter{m: 8, k: 1, generations: math.MaxInt, bytesPerGen: 1, rotate: time.Second, base: time.Now()})
}

// ResetPromptStateForTests drops the shared block-hash LRU and duplicate filter.
func ResetPromptStateForTests() {
	resetSharedBlockHashLRU()
	resetSharedDuplicateFilter()
}

// ResetAllForTests clears every module's mutable state. Tests call this before
// each case so warn-once, cache, and buffer behavior is deterministic.
func ResetAllForTests() {
	ResetPromptStateForTests()
	resetProbesForTests()
	resetDebugForTests()
	resetProviderWarningsForTests()
	resetConfigWarningStateForTests()
	resetCallerCachesForTests()
	resetModelCapForTests()
	resetInstrumentsForTests()
	resetAutoShutdownForTests()
	resetProcessConfigForTests()
	loadConfigFunc = LoadConfig
	setupFailureHook = nil
	buildInstrumentsFunc = buildInstruments
}

// VersionFromBuildInfo exposes the pure build-info version resolver.
var VersionFromBuildInfo = versionFromBuildInfo
