// Prompt-derived emission for the manual helpers: the Start-time preparation of
// a call's prompt fields, and the duplicate-request and prompt-analysis points
// recorded when the call finishes.
//
// Memory rule: the full normalized snapshot, and with it every block-hash and
// statistic input, is kept only for a sampled call. Everything an unsampled call
// needs later (the bounded duplicate signature, the history depth, the derived
// structured-output mode) is computed at Start, when the call site and the
// sampling minute are already known, and the snapshot is then released.

package frugal

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

// callShapeFailedMessage and duplicateDetectionFailedMessage are the warn-once
// texts shared with the Node SDK.
const (
	callShapeFailedMessage = "call-shape label derivation failed: %s — history_depth and the " +
		"history_bucket/structured_output_mode labels may be missing"
	duplicateDetectionFailedMessage = "duplicate detection failed: %s — the duplicate_requests " +
		"metric may be missing or incomplete"
)

// callSiteID is the key shared by sampling, the duplicate signature and the
// block-hash LRU.
func callSiteID(caller callerInfo) string {
	return caller.file + ":" + caller.function
}

// preparePrompt turns the raw prompt input of call into the values the emitter
// keeps, and zeroes the raw input. It never panics: a panic while deriving is
// reported as a call_shape failure and the call keeps no prompt-derived value
// (a declared structured-output mode is unaffected). A call with no prompt field
// is returned unchanged, so its behavior is exactly that of a call that never
// passed one.
func preparePrompt(config *Config, built *instruments, call callContext, caller callerInfo) (prepared callContext) {
	if !call.hasPromptInput {
		return call
	}
	input := call.prompt
	call.prompt, call.hasPromptInput = promptInput{}, false
	mode := call.structuredOutputMode
	defer func() {
		if recovered := recover(); recovered != nil {
			reportCallShapeFailure(config, built, call.customLabel, fmt.Sprintf("%T", recovered))
			call.hasPayload, call.hasDerivedDepth, call.sampled = false, false, false
			call.derivedDepth, call.signature, call.payload = 0, "", nil
			call.structuredOutputMode = mode
			prepared = call
		}
	}()

	payload, degraded := buildPayload(input)
	if degraded {
		// The call still emits every core metric; only prompt-derived values are
		// affected, and they are the ones this stage reports.
		reportCallShapeFailure(config, built, call.customLabel, "UnencodablePrompt")
	}
	if payload == nil {
		return call
	}
	call.derivedDepth, call.hasDerivedDepth = historyDepth(payload)
	if !degraded {
		call.hasPayload = true
	}
	if !call.structuredOutputModeDeclared && !degraded {
		call.structuredOutputMode = structuredOutputMode(payload)
	}
	site := callSiteID(caller)
	// A degraded field hashes as a constant placeholder, which would count
	// unrelated calls as repeats, so a degraded call gets no signature.
	if config.DuplicateDetection && !degraded {
		call.signature = requestSignature(payload, call.requestModel, site)
	}
	call.sampled = shouldSample(site, config.PromptAnalysisSampleRate, time.Now().UnixMilli())
	if call.sampled {
		call.payload = payload
	}
	return call
}

// reportInternalStage counts one internal failure of a per-call stage: a
// warn-once diagnostic (the caller passes the key and message) plus one
// internal_errors point. Best effort and self-guarded.
func reportInternalStage(config *Config, built *instruments, customLabel, stage, errorType string) {
	defer func() { _ = recover() }()
	built.internalErrors.Add(context.Background(), 1,
		internalErrorAttrs(config, stage, errorType, customLabel))
}

// reportCallShapeFailure records a call_shape failure.
func reportCallShapeFailure(config *Config, built *instruments, customLabel, errorType string) {
	defer func() { _ = recover() }()
	emitLogOnce("call_shape_failed", LevelWarn, fmt.Sprintf(callShapeFailedMessage, errorType), nil)
	reportInternalStage(config, built, customLabel, StageCallShape, errorType)
}

// reportDuplicateFailure records a duplicate_detection failure.
func reportDuplicateFailure(config *Config, built *instruments, customLabel, errorType string) {
	defer func() { _ = recover() }()
	emitLogOnce("duplicate_detection_failed", LevelWarn, fmt.Sprintf(duplicateDetectionFailedMessage, errorType), nil)
	reportInternalStage(config, built, customLabel, StageDuplicateDetection, errorType)
}

// recordDuplicate classifies the call's request signature against the shared
// filter and counts it as first_seen or repeat_seen. It runs on success and on
// failure, on 100% of calls with a signature. shapeBase must NOT carry
// frugal.error.type: the counter has two label values, and an error-class label
// would split it and make success and error points non-additive.
func (e *callEmitter) recordDuplicate(ctx context.Context, shapeBase []attribute.KeyValue) {
	if e.call.signature == "" {
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			reportDuplicateFailure(e.config, e.instruments, e.call.customLabel, fmt.Sprintf("%T", recovered))
		}
	}()
	filter := getSharedDuplicateFilter(e.config)
	if filter == nil {
		return
	}
	state, err := filter.seenBefore(e.call.signature)
	if err != nil {
		reportDuplicateFailure(e.config, e.instruments, e.call.customLabel, fmt.Sprintf("%T", err))
		return
	}
	if state == "" {
		// The filter latched itself off after a failed allocation.
		return
	}
	e.instruments.duplicateRequests.Add(ctx, 1,
		attrsWith(shapeBase, attribute.String(AttrFrugalDupState, state)))
}

// maybeAnalyze records the prompt statistics of a sampled, successful call and
// compares its block hashes with the previous call at the same call site. base
// carries the response model and no history bucket, as in the siblings. A
// panic here reaches End's safeCall, which reports it as an emission failure;
// maybeAnalyze runs last, so no other point of the call is lost.
func (e *callEmitter) maybeAnalyze(ctx context.Context, base []attribute.KeyValue) {
	payload := e.call.payload
	if payload == nil || !e.call.sampled {
		return
	}
	result := analyzeRequest(payload)

	if result.fewShotCount != nil {
		e.instruments.fewShotCount.Record(ctx, float64(*result.fewShotCount), attrsWith(base))
	}
	if result.fewShotTokens != nil {
		e.instruments.fewShotTokens.Record(ctx, float64(*result.fewShotTokens), attrsWith(base))
	}
	if result.noiseRatio != nil {
		e.instruments.noiseRatio.Record(ctx, *result.noiseRatio, attrsWith(base))
	}
	if result.structuredOutputHint {
		e.instruments.structuredOutputHint.Add(ctx, 1, attrsWith(base))
	}

	lru := getSharedBlockHashLRU(e.config.MaxCallSites)
	current := blockHashes{
		system: result.systemHash,
		user:   result.userHash,
		tools:  result.toolsHash,
		schema: result.schemaHash,
	}
	previous, had := lru.swap(callSiteID(e.caller), current)
	if !had {
		return
	}
	e.recordStable(ctx, base, BlockSystem, previous.system, current.system)
	e.recordStable(ctx, base, BlockUser, previous.user, current.user)
	e.recordStable(ctx, base, BlockTools, previous.tools, current.tools)
	e.recordStable(ctx, base, BlockSchema, previous.schema, current.schema)
}

// recordStable counts one block as stable or changed. It emits only when both
// calls had the block, because comparing absent with present would conflate "no
// system prompt this time" with churn.
func (e *callEmitter) recordStable(ctx context.Context, base []attribute.KeyValue, block, previous, current string) {
	if previous == "" || current == "" {
		return
	}
	e.instruments.cachePrefixStable.Add(ctx, 1, attrsWith(base,
		attribute.String(AttrFrugalBlock, block),
		attribute.Bool(AttrFrugalStable, previous == current),
	))
}
