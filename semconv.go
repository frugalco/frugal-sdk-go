// OpenTelemetry GenAI semantic-convention constants + Frugal extensions.
//
// This file is the wire vocabulary: attribute names, metric names, units, and
// the sentinel values the platform joins on. It is a port of semconv.ts /
// semconv.py. It carries the prompt-analyzer metrics, their block and
// duplicate-state attributes, and the stages of the analyzer's own failures.
//
// The provider and operation *value* vocabularies (openai, anthropic, chat,
// embeddings, …) deliberately live in providers.go instead — the registry there
// is their single source of truth, and Go has no way to alias a constant into
// two files without duplicating it. The sibling SDKs re-declare a handful of
// them here; this package does not.

package frugal

// GenAI semantic-convention attribute names (stable as of semconv v1.28+).
const (
	// AttrGenAISystem is the legacy provider attribute. OTel renamed
	// gen_ai.system to gen_ai.provider.name; both are dual-emitted during the
	// transition. See providers.go for the value mapping.
	AttrGenAISystem = "gen_ai.system"
	// AttrGenAIProviderName is the current OTel spelling of the provider attribute.
	AttrGenAIProviderName = "gen_ai.provider.name"
	// AttrGenAIRequestModel is the model the caller requested.
	AttrGenAIRequestModel = "gen_ai.request.model"
	// AttrGenAIResponseModel is the model the provider actually served, when reported.
	AttrGenAIResponseModel = "gen_ai.response.model"
	// AttrGenAIOperationName is the normalized operation (chat, embeddings, …).
	AttrGenAIOperationName = "gen_ai.operation.name"
	// AttrGenAITokenType splits the token-usage histogram into input and output.
	AttrGenAITokenType = "gen_ai.token.type"
)

// GenAI semantic-convention token types, the values of AttrGenAITokenType.
const (
	// TokenInput labels prompt tokens.
	TokenInput = "input"
	// TokenOutput labels completion tokens.
	TokenOutput = "output"
)

// GenAI semantic-convention metric names.
const (
	// MetricOperationDuration is the end-to-end call latency histogram, in seconds.
	MetricOperationDuration = "gen_ai.client.operation.duration"
	// MetricTokenUsage is the token histogram, split by AttrGenAITokenType.
	MetricTokenUsage = "gen_ai.client.token.usage"
)

// Frugal-namespaced metric extensions.
const (
	// MetricCalls counts every instrumented call, successful or failed.
	MetricCalls = "frugal.gen_ai.calls"
	// MetricCacheReadTokens histograms prompt-cache read tokens, when reported.
	MetricCacheReadTokens = "frugal.gen_ai.cache_read_tokens"
	// MetricCacheWriteTokens histograms prompt-cache write tokens, when reported.
	MetricCacheWriteTokens = "frugal.gen_ai.cache_write_tokens"
	// MetricReasoningTokens histograms reasoning tokens, when reported.
	MetricReasoningTokens = "frugal.gen_ai.reasoning_tokens"
	// MetricErrors counts failed calls, labeled by AttrFrugalErrorType.
	MetricErrors = "frugal.gen_ai.errors"
	// MetricInternalErrors counts the SDK's own failures, labeled by
	// AttrFrugalInternalErrorStage. It is a process-level diagnostic and is
	// deliberately excluded from per-component fan-out.
	MetricInternalErrors = "frugal.gen_ai.internal_errors"
	// MetricOutputCapUtilization histograms outputTokens/maxTokens, clamped to 1.
	// For invoke_agent calls the ratio is also divided by the reported turns
	// (the per-response mean), and a call without a positive turn count records
	// no point; see recordCapUtilization.
	MetricOutputCapUtilization = "frugal.gen_ai.output_cap_utilization"
	// MetricAgentTurns histograms the model-response turns an agent invocation
	// completed. Recorded only on successful invoke_agent calls that reported a
	// positive turn count.
	MetricAgentTurns = "frugal.gen_ai.agent.turns"
	// MetricHistoryDepth histograms the number of messages in the request:
	// CallInfo.MessageCount when positive, else the length of
	// CallInfo.Messages. It never carries AttrFrugalErrorType.
	MetricHistoryDepth = "frugal.gen_ai.history_depth"
	// MetricCacheWriteTokensByTTL counts prompt-cache write tokens per cache
	// TTL, labeled by AttrFrugalCacheTTL. Each call adds its tokens to the
	// bucket for their TTL. For calls that also report their cache-write total
	// (WithCacheWriteTokens), its sum equals MetricCacheWriteTokens' sum.
	MetricCacheWriteTokensByTTL = "frugal.gen_ai.cache_write_tokens_by_ttl"
	// Counts per-call-site comparisons of a request block's hash with the
	// previous call's, labeled by AttrFrugalBlock and AttrFrugalStable.
	MetricCachePrefixStable = "frugal.gen_ai.cache_prefix_stable"
	// Histograms the consecutive user/assistant example pairs that precede the
	// final user message.
	MetricFewShotCount = "frugal.gen_ai.few_shot_count"
	// Histograms the approximate token size of that example block.
	MetricFewShotTokens = "frugal.gen_ai.few_shot_tokens"
	// Histograms the share of noise characters (HTML tags, base64 runs, large
	// whitespace) in the input text.
	MetricNoiseRatio = "frugal.gen_ai.noise_ratio"
	// Counts calls whose prompt asks for structured output in prose without
	// using tools or a response format.
	MetricStructuredOutputHint = "frugal.gen_ai.structured_output_hint"
	// Counts calls by request-duplication state, labeled by AttrFrugalDupState.
	MetricDuplicateRequests = "frugal.gen_ai.duplicate_requests"
)

// Frugal-namespaced attribute names.
const (
	// AttrFrugalCustomerID is the optional customer label; omitted when unset.
	AttrFrugalCustomerID = "frugal.customer_id"
	// AttrFrugalProjectID is the primary attribution key.
	AttrFrugalProjectID = "frugal.project_id"
	// AttrFrugalTemporality is a constant resource attribute ("delta") stamped on
	// every export, so queries can select delta-temporality series and skip
	// older cumulative samples that share the same series.
	AttrFrugalTemporality = "frugal.temporality"
	// AttrFrugalComponent tags the extra per-component fan-out series only.
	AttrFrugalComponent = "frugal.component"
	// AttrFrugalCallerFile is the repo-relative file of the instrumented call site.
	AttrFrugalCallerFile = "frugal.caller_file"
	// AttrFrugalCallerFunction is the function containing the instrumented call site.
	AttrFrugalCallerFunction = "frugal.caller_function"
	// AttrFrugalErrorType is the low-cardinality type name of a failed call's error.
	AttrFrugalErrorType = "frugal.error.type"
	// AttrFrugalBatched marks batch-API calls; it carries CallInfo.Batched and
	// defaults to false.
	AttrFrugalBatched = "frugal.batched"
	// AttrFrugalStructuredOutputMode carries the structured-output mode:
	// CallInfo.StructuredOutputMode when set, else the mode derived from the
	// prompt fields.
	AttrFrugalStructuredOutputMode = "frugal.structured_output_mode"
	// AttrFrugalCustomLabel carries CallInfo.CustomLabel, restricted to the
	// FRUGAL_CUSTOM_LABEL allowlist plus CustomLabelOther; omitted when unset.
	AttrFrugalCustomLabel = "frugal.custom_label"
	// AttrFrugalHistoryBucket buckets the history depth (see
	// MetricHistoryDepth) into one of HistoryBuckets, on frugal.gen_ai.calls
	// and gen_ai.client.token.usage.
	AttrFrugalHistoryBucket = "frugal.history_bucket"
	// AttrFrugalInternalErrorStage names the SDK stage that failed.
	AttrFrugalInternalErrorStage = "frugal.internal_error.stage"
	// AttrFrugalInternalErrorType names the Go type of the recovered failure.
	AttrFrugalInternalErrorType = "frugal.internal_error.type"
	// AttrFrugalInstrument names the overflowing instrument on
	// internal_errors{stage=otel_cardinality_overflow} points.
	AttrFrugalInstrument = "frugal.instrument"
	// AttrFrugalFinishReason is the normalized stop reason, one of
	// FinishReasons. Only on frugal.gen_ai.calls, success path only; omitted
	// when no finish reason was reported.
	AttrFrugalFinishReason = "frugal.finish_reason"
	// AttrFrugalServiceTier is the normalized service tier, one of
	// ServiceTiers. Only on frugal.gen_ai.calls; omitted when no tier was
	// reported.
	AttrFrugalServiceTier = "frugal.service_tier"
	// AttrFrugalCacheTTL is the cache-write TTL bucket, one of CacheTTLs.
	// Only on frugal.gen_ai.cache_write_tokens_by_ttl.
	AttrFrugalCacheTTL = "frugal.cache_ttl"
	// AttrFrugalBlock names the request block a cache-prefix comparison covers,
	// one of the Block values.
	AttrFrugalBlock = "frugal.block"
	// AttrFrugalStable reports whether that block's hash matched the previous
	// call at the same call site (a bool).
	AttrFrugalStable = "frugal.stable"
	// AttrFrugalDupState is the request-duplication state, one of DupFirstSeen
	// and DupRepeatSeen.
	AttrFrugalDupState = "frugal.dup_state"
)

// Values of AttrFrugalBlock, shared value for value with the Node and Python
// SDKs.
const (
	// BlockSystem is the system prompt.
	BlockSystem = "system"
	// BlockUser is the user messages.
	BlockUser = "user"
	// BlockTools is the tool definitions.
	BlockTools = "tools"
	// BlockSchema is the response schema.
	BlockSchema = "schema"
)

// Values of AttrFrugalDupState, shared value for value with the Node and Python
// SDKs.
const (
	// DupFirstSeen marks a request signature not seen within the window.
	DupFirstSeen = "first_seen"
	// DupRepeatSeen marks a request signature already seen within the window.
	DupRepeatSeen = "repeat_seen"
)

// Values of AttrFrugalFinishReason. The vocabulary is a wire contract shared
// value for value with the Node and Python SDKs.
const (
	// FinishReasonStop is a natural end of output (end of turn, stop sequence).
	FinishReasonStop = "stop"
	// FinishReasonLength is output cut off at the request's output-token cap.
	FinishReasonLength = "length"
	// FinishReasonContextWindow is output cut off by the model's context window.
	FinishReasonContextWindow = "context_window"
	// FinishReasonToolCall is a response that stopped to call a tool.
	FinishReasonToolCall = "tool_call"
	// FinishReasonRefusal is a model refusal.
	FinishReasonRefusal = "refusal"
	// FinishReasonContentFilter is output stopped by a content filter or guardrail.
	FinishReasonContentFilter = "content_filter"
	// FinishReasonOther is any other reported reason.
	FinishReasonOther = "other"
)

// FinishReasons is the AttrFrugalFinishReason vocabulary, in the shared
// cross-SDK order.
var FinishReasons = [...]string{
	FinishReasonStop, FinishReasonLength, FinishReasonContextWindow, FinishReasonToolCall,
	FinishReasonRefusal, FinishReasonContentFilter, FinishReasonOther,
}

// Values of AttrFrugalServiceTier. The vocabulary is a wire contract shared
// value for value with the Node and Python SDKs.
const (
	// ServiceTierStandard is the provider's default tier.
	ServiceTierStandard = "standard"
	// ServiceTierFlex is a discounted, slower tier (OpenAI flex processing).
	ServiceTierFlex = "flex"
	// ServiceTierFast is a premium low-latency tier (OpenAI priority/fast,
	// Anthropic fast mode or priority).
	ServiceTierFast = "fast"
	// ServiceTierUltrafast is OpenAI's ultrafast tier.
	ServiceTierUltrafast = "ultrafast"
	// ServiceTierBatch is a provider batch tier.
	ServiceTierBatch = "batch"
	// ServiceTierOther is any other reported tier.
	ServiceTierOther = "other"
)

// ServiceTiers is the AttrFrugalServiceTier vocabulary, in the shared
// cross-SDK order.
var ServiceTiers = [...]string{
	ServiceTierStandard, ServiceTierFlex, ServiceTierFast, ServiceTierUltrafast,
	ServiceTierBatch, ServiceTierOther,
}

// Values of AttrFrugalCacheTTL. The vocabulary is a wire contract shared value
// for value with the Node and Python SDKs.
const (
	// CacheTTL5m is Anthropic's 5-minute cache (ephemeral_5m_input_tokens;
	// Bedrock Converse cacheDetails ttl "5m").
	CacheTTL5m = "5m"
	// CacheTTL1h is Anthropic's 1-hour cache (ephemeral_1h_input_tokens;
	// Bedrock Converse cacheDetails ttl "1h").
	CacheTTL1h = "1h"
	// CacheTTL30m is OpenAI Responses' ttl_30m_tokens cache-write bucket.
	CacheTTL30m = "30m"
	// CacheTTL12h is OpenAI Responses' ttl_12h_tokens cache-write bucket.
	CacheTTL12h = "12h"
	// CacheTTLUnknown holds cache writes with no TTL breakdown, the part of a
	// total a partial breakdown does not cover, and unrecognized TTLs.
	CacheTTLUnknown = "unknown"
)

// CacheTTLs is the AttrFrugalCacheTTL vocabulary, in the shared cross-SDK
// order.
var CacheTTLs = [...]string{CacheTTL5m, CacheTTL1h, CacheTTL30m, CacheTTL12h, CacheTTLUnknown}

// Explicit histogram bucket boundaries, registered as OTel views. They are
// shared with the Node and Python SDKs; OTel's defaults would collapse each of
// these distributions into one or two buckets.
var (
	// OperationDurationBoundaries are the gen_ai.client.operation.duration
	// edges, in seconds.
	OperationDurationBoundaries = [...]float64{0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 7.5, 10, 15, 20, 30, 60}
	// OutputCapUtilizationBoundaries are the frugal.gen_ai.output_cap_utilization
	// edges, dense near 1.0. Buckets are upper-inclusive and the ratio is
	// clamped at 1.0, so the top bucket (0.99, 1.0] holds every call at 99% of
	// its cap or more, including calls truncated at the cap; no bucket isolates
	// the truncated calls.
	OutputCapUtilizationBoundaries = [...]float64{0.1, 0.25, 0.5, 0.75, 0.9, 0.95, 0.98, 0.99, 1.0}
	// TokenUsageBoundaries are the gen_ai.client.token.usage edges. They
	// include the long-context pricing thresholds (100K, 200K, 272K).
	TokenUsageBoundaries = [...]float64{
		1, 4, 16, 64, 256, 1024, 4096, 16384, 32768, 65536,
		100000, 131072, 200000, 272000, 524288, 1048576, 2097152,
	}
)

// Stage values for AttrFrugalInternalErrorStage on MetricInternalErrors.
const (
	// StageSetupFailed marks a failure while building a call handle.
	StageSetupFailed = "setup_failed"
	// StageEmission marks a failure while recording a metric point.
	StageEmission = "emission"
	// StageCardinalityCapHit marks the one-shot call-site cap crossing.
	StageCardinalityCapHit = "cardinality_cap_hit"
	// StageModelCapHit marks the one-shot FRUGAL_MAX_MODELS cap crossing.
	StageModelCapHit = "model_cap_hit"
	// StageOTelCardinalityOverflow marks an instrument whose attribute sets
	// exceeded FRUGAL_MAX_SERIES_PER_INSTRUMENT, so OTel merged the excess into
	// its {otel.metric.overflow=true} series. Labeled with AttrFrugalInstrument
	// and reported once per instrument per exporter.
	StageOTelCardinalityOverflow = "otel_cardinality_overflow"
	// StageCallShape marks a failure while deriving the payload-based labels of
	// a call (history depth, structured-output mode).
	StageCallShape = "call_shape"
	// StageDuplicateDetection marks a failure while recording a
	// duplicate-request point.
	StageDuplicateDetection = "duplicate_detection"
)

// CustomLabelOther is the AttrFrugalCustomLabel value a CustomLabel outside the
// FRUGAL_CUSTOM_LABEL allowlist is coerced to. It is reserved: an allowlist
// entry spelled "other" is ignored.
const CustomLabelOther = "other"

// HistoryBuckets is the AttrFrugalHistoryBucket vocabulary, in ascending
// order. It is a wire contract the platform cross-tabs on, shared with the
// Node and Python SDKs. Edges are inclusive: 1-2 holds both 1 and 2 messages.
var HistoryBuckets = [...]string{"0", "1-2", "3-5", "6-10", "11-20", "21-50", "51+"}

// Values of AttrFrugalStructuredOutputMode.
const (
	// StructuredOutputNone is the default: free-form text output.
	StructuredOutputNone = "none"
	// StructuredOutputJSONObject is a bare JSON-object response format.
	StructuredOutputJSONObject = "json_object"
	// StructuredOutputJSONSchema is a schema-constrained JSON response format.
	StructuredOutputJSONSchema = "json_schema"
	// StructuredOutputTools is tool/function-calling-shaped output.
	StructuredOutputTools = "tools"
)

// Probes: agent-added hypothesis metrics. Counter and histogram are named
// MetricProbePrefix + <probe name>; each declared label rides on a point as
// AttrFrugalProbeLabelPrefix + <label key>. Shared value for value with the Node
// and Python SDKs.
const (
	// MetricProbePrefix prefixes every probe metric name.
	MetricProbePrefix = "frugal.probe."
	// AttrFrugalProbeLabelPrefix prefixes the attribute of each declared probe label.
	AttrFrugalProbeLabelPrefix = "frugal.probe."
	// AttrFrugalHypothesisID is the hypothesis a probe tests, on every probe point.
	AttrFrugalHypothesisID = "frugal.hypothesis_id"
	// AttrFrugalSampleRate is the reserved point label on every point of a sampled
	// probe (rate < 1): the rate as a decimal string (e.g. "0.1"). It sits
	// outside the user-declared frugal.probe.* namespace so it cannot collide;
	// readers scale totals by it.
	AttrFrugalSampleRate = "frugal.sample_rate"
	// StageProbe marks a failure while recording a probe point.
	StageProbe = "probe"
)

// OpenTelemetry instrument units (UCUM), used when building the instruments.
const (
	// UnitSeconds is the duration histogram unit.
	UnitSeconds = "s"
	// UnitToken is the token histogram unit.
	UnitToken = "{token}"
	// UnitCall is the call counter unit.
	UnitCall = "{call}"
	// UnitError is the error counter unit.
	UnitError = "{error}"
	// UnitRatio is the dimensionless unit for ratio histograms.
	UnitRatio = "1"
	// UnitTurn is the agent-turn histogram unit.
	UnitTurn = "{turn}"
	// UnitMessage is the history-depth histogram unit.
	UnitMessage = "{message}"
	// UnitEvent is the probe counter unit.
	UnitEvent = "{event}"
	// UnitExample is the few-shot example-count histogram unit.
	UnitExample = "{example}"
)

// Shared sentinels. These exact strings are the wire values for ANY axis the
// SDK could not resolve or had to collapse, shared with the Node and Python
// SDKs; the Frugal platform matches on them, so they must never drift.
const (
	// Unknown marks a value the SDK could not determine: an unset request
	// model, or a caller stack walk that resolved nothing.
	Unknown = "<unknown>"
	// Overflow marks a value collapsed by a cardinality cap: a call site past
	// FRUGAL_MAX_CALL_SITES or a model past FRUGAL_MAX_MODELS.
	Overflow = "<overflow>"
)

// Caller-attribution sentinels. CallerFileUnknown and CallerOverflow are the
// older caller-specific spellings of Unknown and Overflow, kept as aliases.
//
// The Node SDK also defines an "<anonymous>" function sentinel; it has no Go
// equivalent and is deliberately not ported. Go function symbols always carry a
// name — an anonymous closure is reported by the runtime as
// pkg.Outer.func1 — so there is no nameless-function case to sentinel.
const (
	// CallerFileExternal marks a call site outside the configured repo root.
	CallerFileExternal = "<external>"
	// CallerFileUnknown marks a stack walk that resolved nothing. It is an
	// alias of Unknown.
	CallerFileUnknown = Unknown
	// CallerOverflow marks a call site beyond the cardinality cap; both the file
	// and the function attribute use this same value. It is an alias of
	// Overflow.
	CallerOverflow = Overflow
)
