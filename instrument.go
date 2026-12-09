// Metric emission for one instrumented AI call.
//
// This file owns the attribute vocabulary and the emission order. track.go is
// the public skin over it; everything here is unexported.
//
// Two invariants matter more than anything else in this file:
//
//   - Every attribute set is assembled through the single baseAttrs chokepoint,
//     so provider and operation normalization can never be skipped and the
//     dual-emitted gen_ai.system / gen_ai.provider.name pair can never drift.
//   - "Not reported" and "reported as zero" are different. A usage field the
//     caller never set emits NOTHING; a field explicitly set to 0 emits a 0
//     point. Collapsing the two would turn "we don't know" into "it was free",
//     which is the one lie a cost-attribution SDK must not tell.

package frugal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

// capHitMessage is the one-shot diagnostic emitted when the call-site
// cardinality cap is first crossed. It is shared byte-for-byte with the Node and
// Python SDKs so all three surface an identical warning.
const capHitMessage = "call-site cardinality cap hit; further distinct " +
	"(file, function) call sites are attributed to an overflow bucket. " +
	"Raise FRUGAL_MAX_CALL_SITES if this is unexpected."

// modelCapHitMessage is the one-shot diagnostic emitted when the model
// cardinality cap is first crossed, shared byte-for-byte with the Node SDK.
const modelCapHitMessage = "model cardinality cap hit; further distinct " +
	"models are attributed to an overflow bucket. " +
	"Raise FRUGAL_MAX_MODELS if this is unexpected."

// errorTypeUnknown labels a failure whose type cannot be determined — a nil
// error passed to Fail, or a panic raised with an untyped nil. It matches the
// Node SDK's sentinel for the same situation.
const errorTypeUnknown = "UnknownError"

// callContext is the normalized, immutable description of one call, captured
// when the handle is created.
type callContext struct {
	system    string
	operation string
	// requestModel is the gen_ai.request.model value. It holds the caller's
	// value until startCall applies the model cap to it, once per call.
	requestModel         string
	maxTokens            int
	structuredOutputMode string
	// customLabel is the frugal.custom_label value; "" omits the label. It
	// holds the caller's raw value until startCall resolves it.
	customLabel string
	// batched is the caller-declared frugal.batched value.
	batched bool
	// messageCount is CallInfo.MessageCount; zero or less means not reported.
	messageCount int
	// structuredOutputModeDeclared records whether the caller set
	// CallInfo.StructuredOutputMode: the declared mode wins over a derived one,
	// and it adds the label on the calls point (hasPayload is the other way).
	structuredOutputModeDeclared bool

	// prompt is the raw prompt input from CallInfo. It lives only until startCall
	// has derived the fields below from it and then zeroes it, so the emitter
	// never keeps a caller's request alive.
	prompt         promptInput
	hasPromptInput bool

	// hasPayload records that a prompt field was supplied, so the call gets the
	// derived structured_output_mode label. When the mode was not declared,
	// structuredOutputMode holds the derived one.
	hasPayload bool
	// derivedDepth is len(Messages) when Messages is an array; valid only when
	// hasDerivedDepth.
	derivedDepth    int
	hasDerivedDepth bool
	// signature is the bounded duplicate-request signature ("" when detection is
	// off or there is no messages list). It is the only request-derived value an
	// unsampled call keeps.
	signature string
	// payload is the full normalized snapshot. It is kept only for a sampled call
	// and is nil otherwise, so an unsampled call retains no request text.
	payload *requestPayload
	sampled bool
}

// usageData is the token accounting reported for a call.
//
// Each numeric field carries a companion "has" flag rather than being a pointer:
// the functional-option API (see UsageOption) marks a field set by applying an
// option, which preserves the set-versus-unset distinction without making every
// caller deal with pointers. responseModel needs no flag — an empty model name
// and an unset one are the same thing, and both omit the attribute.
type usageData struct {
	responseModel string

	inputTokens      int64
	outputTokens     int64
	cacheReadTokens  int64
	cacheWriteTokens int64
	reasoningTokens  int64
	agentTurns       int64

	hasInputTokens      bool
	hasOutputTokens     bool
	hasCacheReadTokens  bool
	hasCacheWriteTokens bool
	hasReasoningTokens  bool
	hasAgentTurns       bool

	// cacheWriteByTTL is the reported cache-write split, indexed like
	// CacheTTLs; hasCacheWriteByTTL marks each bucket reported. Arrays, not a
	// map, so the struct keeps value semantics when End copies it.
	cacheWriteByTTL    [len(CacheTTLs)]int64
	hasCacheWriteByTTL [len(CacheTTLs)]bool

	// finishReason and serviceTier are already vocabulary-coerced by their
	// options; "" means not reported and omits the label.
	finishReason string
	serviceTier  string
}

// applyUsageOptions applies opts in order, so the last option to touch a field
// wins. Nil options are ignored; a UsageOption cannot be constructed outside
// this package (its parameter type is unexported), so no option can panic.
func applyUsageOptions(data *usageData, opts []UsageOption) {
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		opt(data)
	}
}

// reportsBilledUsage reports whether data carries any billed field: input,
// output, cache-read, cache-write (total or a TTL bucket) or reasoning tokens.
// The response model, finish reason, service tier and agent turns are not
// billed usage.
func (data *usageData) reportsBilledUsage() bool {
	if data.hasInputTokens || data.hasOutputTokens || data.hasCacheReadTokens ||
		data.hasCacheWriteTokens || data.hasReasoningTokens {
		return true
	}
	for _, reported := range data.hasCacheWriteByTTL {
		if reported {
			return true
		}
	}
	return false
}

// callEmitter records the metrics for a single call. It is created by startCall
// and finalized exactly once, by either success or failure.
type callEmitter struct {
	config      *Config
	call        callContext
	caller      callerInfo
	instruments *instruments
	start       time.Time

	mu        sync.Mutex
	finalized bool
}

// startCall resolves the call site, reports a first cardinality-cap crossing,
// and starts the duration clock.
//
// Instruments are built before the stack is walked so that a build failure
// surfaces as a setup failure rather than as a call that silently records
// nothing. The caller walk must happen here, at handle-creation time: by the
// time End or Fail runs, the customer's calling frame may be long gone.
func startCall(config *Config, call callContext) (*callEmitter, error) {
	built, err := getInstruments(config)
	if err != nil {
		return nil, err
	}
	caller := resolveCaller(config)
	// Resolved once, here, so an off-allowlist value warns once per call path
	// rather than once per emitted point, and so the cap-hit point below can
	// carry it.
	call.customLabel = resolveCustomLabel(config, call.customLabel)
	// Before the model cap, so the signature sees the model the caller asked for.
	call = preparePrompt(config, built, call, caller)
	// Capped once, here, so every point of the call carries the same value and
	// the registry is consulted once per call rather than once per point.
	call.requestModel = applyModelCap(call.requestModel, config.MaxModels)
	noteModelCapHit(config, built, call.customLabel)
	// caller.go only ARMS the cap-hit event; consuming it here keeps the stack
	// walk free of any dependency on the instrument layer. It reports true
	// exactly once per process.
	if consumeCapHitEvent() {
		emitLogOnce("cardinality_cap", LevelWarn, capHitMessage, nil)
		recordCapHit(config, built, call.customLabel)
	}
	return &callEmitter{
		config:      config,
		call:        call,
		caller:      caller,
		instruments: built,
		start:       time.Now(),
	}, nil
}

// setupFailureHook, when non-nil, is consulted before the real startCall runs.
// A non-nil return fails handle construction; the hook may also panic.
//
// It exists only for the test suite, and only because the setup-failure path is
// otherwise unreachable: no environment makes the OTLP exporter or the meter
// provider fail to build. It is the Go analogue of the Python suite's
// monkeypatch of track.start_call. Production never assigns it.
var setupFailureHook func() error

// beginCall is startCall plus the test seam.
func beginCall(config *Config, call callContext) (*callEmitter, error) {
	if hook := setupFailureHook; hook != nil {
		if err := hook(); err != nil {
			return nil, err
		}
	}
	return startCall(config, call)
}

// claimFinalize flips the shared finalize guard, reporting whether this caller
// won the race. Success and failure share one guard, which is what makes End
// and Fail mutually exclusive and each idempotent — first finalize wins.
func (e *callEmitter) claimFinalize() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finalized {
		return false
	}
	e.finalized = true
	return true
}

// isFinalized reports whether the call has already been finalized.
func (e *callEmitter) isFinalized() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.finalized
}

// success records a completed call: duration, the call counter, and one point
// per usage field the caller actually reported.
func (e *callEmitter) success(usage usageData) {
	if !e.claimFinalize() {
		return
	}
	elapsed := time.Since(e.start).Seconds()
	ctx := context.Background()

	base := baseAttrs(e.config, e.call, e.caller)
	// The response model is part of the base set for every point of a
	// successful call, not just the token ones, so a query can compare
	// requested versus served model on any of them.
	if usage.responseModel != "" {
		responseModel := applyModelCap(usage.responseModel, e.config.MaxModels)
		// The cap can be crossed for the FIRST time by a response model (every
		// request model already registered), after startCall drained the event,
		// so drain again here or the transition would go unreported. The event
		// is one-shot per process, so this cannot double-emit.
		noteModelCapHit(e.config, e.instruments, e.call.customLabel)
		base = append(base, attribute.String(AttrGenAIResponseModel, responseModel))
	}

	e.instruments.operationDuration.Record(ctx, elapsed, attrsWith(base))
	callAttrs, bucket := e.recordCallShape(ctx, base, base)
	e.instruments.calls.Add(ctx, 1, e.withCallSignals(callAttrs, usage))

	// token.usage carries history_bucket, so spend can be sliced by history
	// size directly, but deliberately NOT structured_output_mode: it is the
	// highest-volume histogram, and that cross-tab already lives on the cheap
	// calls counter. Same choice as the Node and Python SDKs.
	e.recordUsage(ctx, base, bucket, usage)
	// Turns describe an agent run, so they are meaningful only on invoke_agent.
	// A zero or negative count is not a turn count at all and is dropped rather
	// than recorded as a misleading bucket entry.
	if usage.hasAgentTurns && usage.agentTurns > 0 &&
		NormalizeOperation(e.call.operation) == OpInvokeAgent {
		e.instruments.agentTurns.Record(ctx, float64(usage.agentTurns), attrsWith(base))
	}

	e.recordCapUtilization(ctx, usage, base)
	// The duplicate count runs on both paths; the analyzer runs last and only on
	// success.
	e.recordDuplicate(ctx, base)
	e.maybeAnalyze(ctx, base)
}

// recordUsage records one point per token field the caller reported: input and
// output tokens, cache reads and writes, and reasoning tokens. base is the
// call's attribute set (carrying frugal.error.type on the error path), and
// bucket is the call's history bucket, "" when none applies.
func (e *callEmitter) recordUsage(ctx context.Context, base []attribute.KeyValue, bucket string, usage usageData) {
	// token.usage carries history_bucket, so spend can be sliced by history
	// size directly, but deliberately NOT structured_output_mode: it is the
	// highest-volume histogram, and that cross-tab already lives on the cheap
	// calls counter. Same choice as the Node and Python SDKs.
	tokenBase := base
	if bucket != "" {
		tokenBase = attrsWith(base, attribute.String(AttrFrugalHistoryBucket, bucket))
	}
	if usage.hasInputTokens {
		e.instruments.tokenUsage.Record(ctx, float64(usage.inputTokens),
			attrsWith(tokenBase, attribute.String(AttrGenAITokenType, TokenInput)))
	}
	if usage.hasOutputTokens {
		e.instruments.tokenUsage.Record(ctx, float64(usage.outputTokens),
			attrsWith(tokenBase, attribute.String(AttrGenAITokenType, TokenOutput)))
	}
	if usage.hasCacheReadTokens {
		e.instruments.cacheReadTokens.Record(ctx, float64(usage.cacheReadTokens), attrsWith(base))
	}
	if usage.hasCacheWriteTokens {
		e.instruments.cacheWriteTokens.Record(ctx, float64(usage.cacheWriteTokens), attrsWith(base))
	}
	// Same attributes as the cache_write_tokens histogram, plus the TTL.
	for _, increment := range cacheWriteTTLIncrements(usage) {
		e.instruments.cacheWriteTokensByTTL.Add(ctx, increment.tokens,
			attrsWith(base, attribute.String(AttrFrugalCacheTTL, increment.ttl)))
	}
	if usage.hasReasoningTokens {
		e.instruments.reasoningTokens.Record(ctx, float64(usage.reasoningTokens), attrsWith(base))
	}
}

// failure records a failed call: duration, the call counter (failed calls are
// still calls), and the error counter labeled by error type.
//
// Token, cache and reasoning points are emitted only when withUsage is true,
// which Fail sets when its own options report at least one billed field. Usage
// set through SetUsage alone is not emitted: it is whatever the caller happened
// to observe before giving up, not an accounting of what the provider billed.
// When Fail does report billed usage, usage is that report merged over the
// earlier SetUsage reports, and all of it is emitted. A response model in that
// usage is stamped on every point of the call, as on success. Agent turns,
// output-cap utilization and the finish-reason and service-tier labels are
// never recorded on the error path.
// The ordering is errors, calls, then the usage points.
func (e *callEmitter) failure(err error, usage usageData, withUsage bool) {
	if !e.claimFinalize() {
		return
	}
	elapsed := time.Since(e.start).Seconds()
	ctx := context.Background()

	shapeBase := baseAttrs(e.config, e.call, e.caller)
	if withUsage && usage.responseModel != "" {
		responseModel := applyModelCap(usage.responseModel, e.config.MaxModels)
		noteModelCapHit(e.config, e.instruments, e.call.customLabel)
		shapeBase = append(shapeBase, attribute.String(AttrGenAIResponseModel, responseModel))
	}
	base := attrsWith(shapeBase, attribute.String(AttrFrugalErrorType, errorTypeName(err)))

	e.instruments.operationDuration.Record(ctx, elapsed, attrsWith(base))
	// errors first, as in the Node SDK: the error counter must not depend on
	// the labeled calls path that follows it.
	e.instruments.errors.Add(ctx, 1, attrsWith(base))
	callAttrs, bucket := e.recordCallShape(ctx, shapeBase, base)
	e.instruments.calls.Add(ctx, 1, callAttrs)

	if withUsage {
		e.recordUsage(ctx, base, bucket, usage)
	}
	e.recordDuplicate(ctx, shapeBase)
}

// recordCallShape records frugal.gen_ai.history_depth and returns the
// attributes for the frugal.gen_ai.calls point together with the history
// bucket ("" when none applies).
//
// shapeBase is the call's attributes WITHOUT frugal.error.type: history_depth
// is documented without it, so success and failure points stay additive.
// callBase is what the calls point extends, error type included on failure.
//
// Both labels follow the same precedence, declaration first:
//
//   - history: CallInfo.MessageCount when positive, else the length of
//     CallInfo.Messages when that is an array (zero included, bucket "0").
//     Neither means "not reported".
//   - structured_output_mode: CallInfo.StructuredOutputMode when set, else the
//     mode derived from the prompt fields when any was supplied. A call with
//     neither reads as absent, not as a manufactured "none".
//
// Label derivation must never cost the call its core metrics: a failure here
// warns once, records internal_errors{stage=call_shape} and falls back to the
// unlabeled attributes.
func (e *callEmitter) recordCallShape(ctx context.Context, shapeBase, callBase []attribute.KeyValue) (callAttrs []attribute.KeyValue, bucket string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			reportCallShapeFailure(e.config, e.instruments, e.call.customLabel, fmt.Sprintf("%T", recovered))
			callAttrs, bucket = attrsWith(callBase), ""
		}
	}()
	depth, hasDepth := 0, false
	if e.call.messageCount > 0 {
		depth, hasDepth = e.call.messageCount, true
	} else if e.call.hasDerivedDepth {
		depth, hasDepth = e.call.derivedDepth, true
	}
	var extra []attribute.KeyValue
	if hasDepth {
		e.instruments.historyDepth.Record(ctx, float64(depth), attrsWith(shapeBase))
		bucket = historyBucket(depth)
		extra = append(extra, attribute.String(AttrFrugalHistoryBucket, bucket))
	}
	if e.call.structuredOutputModeDeclared || e.call.hasPayload {
		extra = append(extra, attribute.String(AttrFrugalStructuredOutputMode, e.call.structuredOutputMode))
	}
	return attrsWith(callBase, extra...), bucket
}

// withCallSignals adds frugal.finish_reason and frugal.service_tier to the
// attributes of a successful call's frugal.gen_ai.calls point. Both ride the
// calls counter only, the same cardinality rule as structured_output_mode, and
// each is omitted when nothing was reported.
//
// A batched call (CallInfo.Batched) that reported no tier carries batch: a
// batch-API submission runs on the provider's batch tier by definition. An
// explicit WithServiceTier wins.
func (e *callEmitter) withCallSignals(callAttrs []attribute.KeyValue, usage usageData) []attribute.KeyValue {
	serviceTier := usage.serviceTier
	if serviceTier == "" && e.call.batched {
		serviceTier = ServiceTierBatch
	}
	if usage.finishReason == "" && serviceTier == "" {
		return callAttrs
	}
	var extra []attribute.KeyValue
	if usage.finishReason != "" {
		extra = append(extra, attribute.String(AttrFrugalFinishReason, usage.finishReason))
	}
	if serviceTier != "" {
		extra = append(extra, attribute.String(AttrFrugalServiceTier, serviceTier))
	}
	return attrsWith(callAttrs, extra...)
}

// historyBucket maps a message count onto the frugal.history_bucket
// vocabulary (HistoryBuckets). Edges are inclusive.
func historyBucket(messages int) string {
	switch {
	case messages <= 0:
		return "0"
	case messages <= 2:
		return "1-2"
	case messages <= 5:
		return "3-5"
	case messages <= 10:
		return "6-10"
	case messages <= 20:
		return "11-20"
	case messages <= 50:
		return "21-50"
	default:
		return "51+"
	}
}

// recordCapUtilization records how much of the requested output budget the
// response actually used.
//
// It needs both halves of the ratio: a declared CallInfo.MaxTokens above zero
// and output tokens the caller actually reported. The ratio is clamped at 1 on
// the upper end only — a provider that overruns the cap is reported as fully
// saturated rather than as an outlier — and carries the resolved
// structured-output mode, which is the strongest predictor of cap pressure.
//
// An invoke_agent call spans several model responses, each with its own cap, so
// its ratio is the per-response mean, outputTokens / (MaxTokens * turns), and an
// agent call without a valid positive turn count records no point at all. Every
// other operation ignores turns and is unscaled.
func (e *callEmitter) recordCapUtilization(ctx context.Context, usage usageData, base []attribute.KeyValue) {
	if e.call.maxTokens <= 0 || !usage.hasOutputTokens {
		return
	}
	budget := float64(e.call.maxTokens)
	if NormalizeOperation(e.call.operation) == OpInvokeAgent {
		if !usage.hasAgentTurns || usage.agentTurns <= 0 {
			return
		}
		budget *= float64(usage.agentTurns)
	}
	ratio := float64(usage.outputTokens) / budget
	if ratio > 1 {
		ratio = 1
	}
	e.instruments.outputCapUtilization.Record(ctx, ratio,
		attrsWith(base, attribute.String(AttrFrugalStructuredOutputMode, e.call.structuredOutputMode)))
}

// baseAttrs assembles the attributes carried by every point of a call.
//
// This is the single chokepoint for call attributes: normalization of the
// provider and the operation happens here and nowhere else, so an unnormalized
// value cannot reach the wire, and gen_ai.system / gen_ai.provider.name are
// always dual-emitted as a matched pair.
func baseAttrs(config *Config, call callContext, caller callerInfo) []attribute.KeyValue {
	provider := NormalizeProvider(call.system, config.CustomProviders)

	attrs := make([]attribute.KeyValue, 0, 12)
	attrs = append(attrs,
		attribute.String(AttrGenAISystem, provider.System),
		attribute.String(AttrGenAIProviderName, provider.ProviderName),
		attribute.String(AttrGenAIOperationName, NormalizeOperation(call.operation)),
		attribute.String(AttrGenAIRequestModel, call.requestModel),
		attribute.String(AttrFrugalProjectID, config.ProjectID),
		attribute.String(AttrFrugalCallerFile, caller.file),
		attribute.String(AttrFrugalCallerFunction, caller.function),
		// Always present, false unless the caller declared a batch-API call,
		// so sync and batched series stay directly comparable.
		attribute.Bool(AttrFrugalBatched, call.batched),
	)
	if config.CustomerID != "" {
		attrs = append(attrs, attribute.String(AttrFrugalCustomerID, config.CustomerID))
	}
	// Stamped here rather than per instrument because the contract is "every
	// metric of the call": an instrument added later inherits it for free.
	if call.customLabel != "" {
		attrs = append(attrs, attribute.String(AttrFrugalCustomLabel, call.customLabel))
	}
	return attrs
}

// resolveCustomLabel maps a caller-supplied CustomLabel onto the label's
// closed vocabulary: the FRUGAL_CUSTOM_LABEL allowlist plus CustomLabelOther.
// An empty value means no label. Any other value is trimmed; when it is not
// allowlisted it becomes CustomLabelOther with a bounded warn-once, the same
// treatment a mistyped provider or operation gets.
func resolveCustomLabel(config *Config, raw string) string {
	if raw == "" {
		return ""
	}
	value := strings.TrimSpace(raw)
	if slices.Contains(config.CustomLabels, value) {
		return value
	}
	warnCustomLabelOnce("custom_label:"+value,
		fmt.Sprintf(`CustomLabel "%s" is not in the %s allowlist — coerced to "%s". `+
			"Add it to the env var (first %d entries are honored) to attribute it.",
			value, envCustomLabel, CustomLabelOther, maxCustomLabels))
	return CustomLabelOther
}

// attrsWith returns a NEW slice holding base plus extra.
//
// The copy is mandatory, not defensive, and it is required even when extra is
// empty. metric.WithAttributes forwards the slice to attribute.NewSet, which
// sorts and de-duplicates IN PLACE; a later append onto the same backing array
// would therefore land in a slot the previous emission's sort had already
// reshuffled, silently corrupting the attribute set. One small allocation per
// emitted point is the price of that guarantee. See also withComponent in
// otel.go, which copies for the same reason.
func attrsWith(base []attribute.KeyValue, extra ...attribute.KeyValue) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(base)+len(extra))
	out = append(out, base...)
	return append(out, extra...)
}

// internalErrorAttrs assembles the labels for a frugal.gen_ai.internal_errors
// point. An empty errorType omits the type label, which is what the
// cardinality-cap stage wants: the cap is a configuration condition, not a
// failure with a type.
//
// customLabel is the call's resolved frugal.custom_label, passed only by the
// call-scoped stages (the call-site and model cap hits); process-level stages pass ""
// and the label is omitted, matching the Node SDK.
func internalErrorAttrs(config *Config, stage, errorType, customLabel string) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 5)
	attrs = append(attrs,
		attribute.String(AttrFrugalProjectID, config.ProjectID),
		attribute.String(AttrFrugalInternalErrorStage, stage),
	)
	if errorType != "" {
		attrs = append(attrs, attribute.String(AttrFrugalInternalErrorType, errorType))
	}
	if config.CustomerID != "" {
		attrs = append(attrs, attribute.String(AttrFrugalCustomerID, config.CustomerID))
	}
	if customLabel != "" {
		attrs = append(attrs, attribute.String(AttrFrugalCustomLabel, customLabel))
	}
	return attrs
}

// recordCapHit emits the one-shot cardinality-cap diagnostic point, labeled
// with the custom label of the call that crossed the cap. Any failure is
// swallowed: a diagnostic must never be the thing that breaks a call.
func recordCapHit(config *Config, built *instruments, customLabel string) {
	defer func() { _ = recover() }()
	built.internalErrors.Add(context.Background(), 1,
		internalErrorAttrs(config, StageCardinalityCapHit, "", customLabel))
}

// noteModelCapHit drains the one-shot model-cap event and, when it fired,
// surfaces the transition exactly once: a warn-once diagnostic plus a single
// frugal.gen_ai.internal_errors{stage=model_cap_hit} point carrying the
// project/customer identity and the custom label of the call that crossed the
// cap. Any failure is swallowed: a diagnostic must never break a call.
func noteModelCapHit(config *Config, built *instruments, customLabel string) {
	if !consumeModelCapHitEvent() {
		return
	}
	emitLogOnce("model_cap", LevelWarn, modelCapHitMessage, nil)
	defer func() { _ = recover() }()
	built.internalErrors.Add(context.Background(), 1,
		internalErrorAttrs(config, StageModelCapHit, "", customLabel))
}

// errorTypeName derives the low-cardinality frugal.error.type label from an
// error.
//
// The rule: take the dynamic type from %T, drop any leading pointer stars, drop
// type arguments, then keep only the segment after the final dot — the bare type
// name, with its package path removed. So *github.com/acme/billing.RateLimited
// becomes "RateLimited", and errors.New's *errors.errorString becomes
// "errorString".
//
// Dropping the package qualifier is deliberate: Python reports
// type(exc).__name__ and Node reports err.name, so a "RateLimited" error is
// labeled identically by all three SDKs and the platform's error taxonomy does
// not fork per language. The Go type name is a bounded, compile-time-fixed set,
// so cardinality stays low without any further trimming.
//
// An ErrorTyper anywhere in the chain overrides the type name with its own
// label, when that label passes validErrorTypeLabel. That check bounds only the
// label's shape, not how many distinct labels the caller returns.
func errorTypeName(err error) string {
	if err == nil {
		return errorTypeUnknown
	}
	if labeled, ok := err.(typeLabeledError); ok {
		return labeled.errorTypeLabel()
	}
	if label, ok := errorTyperLabel(err); ok {
		return label
	}
	return shortTypeName(fmt.Sprintf("%T", err))
}

// maxErrorTypeLabel bounds the length of an ErrorTyper label.
const maxErrorTypeLabel = 64

// errorTyperLabel returns the FrugalErrorType of the first ErrorTyper in err's
// chain when it is a valid label. The chain walk and the method are caller
// code, so a panic in either (a nil-pointer receiver, a broken Unwrap) is
// recovered and treated as no label.
func errorTyperLabel(err error) (label string, ok bool) {
	defer func() {
		if recover() != nil {
			label, ok = "", false
		}
	}()
	var typer ErrorTyper
	if !errors.As(err, &typer) {
		return "", false
	}
	label = typer.FrugalErrorType()
	if !validErrorTypeLabel(label) {
		return "", false
	}
	return label, true
}

// validErrorTypeLabel reports whether label is an identifier-shaped type name:
// 1 to maxErrorTypeLabel ASCII letters, digits or underscores, not starting
// with a digit. This keeps a caller-chosen label in the same shape as a Go,
// Python or Node class name, and keeps free text out of the metric label.
func validErrorTypeLabel(label string) bool {
	if label == "" || len(label) > maxErrorTypeLabel {
		return false
	}
	for index := 0; index < len(label); index++ {
		char := label[index]
		switch {
		case char == '_', 'a' <= char && char <= 'z', 'A' <= char && char <= 'Z':
		case '0' <= char && char <= '9' && index > 0:
		default:
			return false
		}
	}
	return true
}

// typeLabeledError lets an internal wrapper report the type of the value it
// carries instead of its own. panicValue uses it so a recovered panic is labeled
// by what was thrown, not by the adapter that carries it.
type typeLabeledError interface {
	errorTypeLabel() string
}

// shortTypeName reduces a %T rendering to a bare type name.
func shortTypeName(name string) string {
	name = strings.TrimLeft(name, "*")
	// Cut type arguments before splitting: a generic type parameterized by a
	// qualified type renders as pkg.Wrapper[github.com/a/b.T], whose final dot
	// belongs to the argument rather than to the type itself.
	if index := strings.IndexByte(name, '['); index >= 0 {
		name = name[:index]
	}
	if index := strings.LastIndexByte(name, '.'); index >= 0 {
		name = name[index+1:]
	}
	if name == "" {
		return errorTypeUnknown
	}
	return name
}

// panicValue adapts a recovered panic that is not already an error, so a panic
// escaping a TrackAICall callback can still be recorded as a failed call.
type panicValue struct{ recovered any }

// Error renders the panic value.
func (p panicValue) Error() string {
	return fmt.Sprintf("panic: %v", p.recovered)
}

// errorTypeLabel reports the type of the panicked value rather than
// "panicValue", so frugal.error.type describes what the customer's code threw.
func (p panicValue) errorTypeLabel() string {
	if p.recovered == nil {
		return errorTypeUnknown
	}
	return shortTypeName(fmt.Sprintf("%T", p.recovered))
}

// panicAsError converts a recovered panic value into an error, passing through
// values that already implement error so their own type is the reported label.
func panicAsError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return panicValue{recovered: recovered}
}
