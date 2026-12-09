// Normalization of the per-call usage signals: frugal.finish_reason and
// frugal.service_tier on the calls counter, and the cache-write TTL split.
//
// This SDK wraps no client, so the caller reads the raw vendor field and
// reports it through WithFinishReason, WithServiceTier or
// WithCacheWriteTokensByTTL. The exported normalizers below map raw vendor
// values onto the closed vocabularies in semconv.go with exactly the tables the
// Node (usage-signals.ts) and Python (usage_signals.py) SDKs use, so the same
// traffic is labeled identically by all three. GeminiFinishReason and
// VertexServiceTier are Go-only for now: the Node and Python SDKs have no
// Gemini or Vertex wrapper, so they carry no such table. An empty vendor value
// maps to "" (the label is omitted); an unrecognized non-empty value maps to
// "other".

package frugal

// Vendor stop-reason tables, one per provider API.
var (
	anthropicStopReasons = map[string]string{
		"end_turn":                      FinishReasonStop,
		"stop_sequence":                 FinishReasonStop,
		"max_tokens":                    FinishReasonLength,
		"model_context_window_exceeded": FinishReasonContextWindow,
		"tool_use":                      FinishReasonToolCall,
		"refusal":                       FinishReasonRefusal,
	}
	chatFinishReasons = map[string]string{
		"stop":           FinishReasonStop,
		"length":         FinishReasonLength,
		"tool_calls":     FinishReasonToolCall,
		"function_call":  FinishReasonToolCall,
		"content_filter": FinishReasonContentFilter,
	}
	converseStopReasons = map[string]string{
		"end_turn":                      FinishReasonStop,
		"stop_sequence":                 FinishReasonStop,
		"max_tokens":                    FinishReasonLength,
		"model_context_window_exceeded": FinishReasonContextWindow,
		"tool_use":                      FinishReasonToolCall,
		"guardrail_intervened":          FinishReasonContentFilter,
		"content_filtered":              FinishReasonContentFilter,
	}
	responsesIncompleteReasons = map[string]string{
		"max_output_tokens": FinishReasonLength,
		"content_filter":    FinishReasonContentFilter,
	}
	geminiFinishReasons = map[string]string{
		"FINISH_REASON_UNSPECIFIED": "",
		"STOP":                      FinishReasonStop,
		"MAX_TOKENS":                FinishReasonLength,
		"SAFETY":                    FinishReasonContentFilter,
		"RECITATION":                FinishReasonContentFilter,
		"BLOCKLIST":                 FinishReasonContentFilter,
		"PROHIBITED_CONTENT":        FinishReasonContentFilter,
		"SPII":                      FinishReasonContentFilter,
		"MODEL_ARMOR":               FinishReasonContentFilter,
		"IMAGE_SAFETY":              FinishReasonContentFilter,
		"IMAGE_PROHIBITED_CONTENT":  FinishReasonContentFilter,
		"IMAGE_RECITATION":          FinishReasonContentFilter,
	}
)

// Vendor service-tier tables.
var (
	openAIServiceTiers = map[string]string{
		"default":   ServiceTierStandard,
		"flex":      ServiceTierFlex,
		"priority":  ServiceTierFast,
		"fast":      ServiceTierFast,
		"ultrafast": ServiceTierUltrafast,
	}
	anthropicServiceTiers = map[string]string{
		"standard": ServiceTierStandard,
		"priority": ServiceTierFast,
		"batch":    ServiceTierBatch,
	}
	vertexTrafficTypes = map[string]string{
		"TRAFFIC_TYPE_UNSPECIFIED": "",
		"ON_DEMAND":                ServiceTierStandard,
		"ON_DEMAND_PRIORITY":       ServiceTierFast,
		"ON_DEMAND_FLEX":           ServiceTierFlex,
	}
)

// lookupSignal maps raw through table: "" stays "", an unmapped value becomes
// other.
func lookupSignal(table map[string]string, raw, other string) string {
	if raw == "" {
		return ""
	}
	if value, ok := table[raw]; ok {
		return value
	}
	return other
}

// AnthropicFinishReason normalizes an Anthropic Messages stop_reason (also
// Claude on Vertex and Bedrock InvokeModel; streaming: the message_delta
// event's delta.stop_reason) for WithFinishReason. end_turn and stop_sequence
// map to stop, max_tokens to length, model_context_window_exceeded to
// context_window, tool_use to tool_call, refusal to refusal, anything else
// (pause_turn, …) to other, and "" to "".
func AnthropicFinishReason(stopReason string) string {
	return lookupSignal(anthropicStopReasons, stopReason, FinishReasonOther)
}

// ChatFinishReason normalizes an OpenAI Chat Completions (or legacy
// Completions) choices[0].finish_reason for WithFinishReason. stop maps to
// stop, length to length, tool_calls and function_call to tool_call,
// content_filter to content_filter, anything else to other, and "" to "".
func ChatFinishReason(finishReason string) string {
	return lookupSignal(chatFinishReasons, finishReason, FinishReasonOther)
}

// ConverseFinishReason normalizes a Bedrock Converse stopReason (ConverseStream:
// messageStop.stopReason) for WithFinishReason. end_turn and stop_sequence map
// to stop, max_tokens to length, model_context_window_exceeded to
// context_window, tool_use to tool_call, guardrail_intervened and
// content_filtered to content_filter, anything else to other, and "" to "".
func ConverseFinishReason(stopReason string) string {
	return lookupSignal(converseStopReasons, stopReason, FinishReasonOther)
}

// ResponsesFinishReason normalizes an OpenAI Responses status plus
// incomplete_details.reason for WithFinishReason. completed maps to stop (the
// output items are not inspected); incomplete maps by its reason —
// max_output_tokens to length, content_filter to content_filter, anything
// else, including no reason, to other; queued, in_progress and "" have no
// outcome yet and map to ""; any other status (failed, cancelled, …) maps to
// other.
func ResponsesFinishReason(status, incompleteReason string) string {
	switch status {
	case "", "queued", "in_progress":
		return ""
	case "completed":
		return FinishReasonStop
	case "incomplete":
		if reason := lookupSignal(responsesIncompleteReasons, incompleteReason, FinishReasonOther); reason != "" {
			return reason
		}
		return FinishReasonOther
	default:
		return FinishReasonOther
	}
}

// GeminiFinishReason normalizes a Gemini generateContent
// candidates[0].finishReason (Vertex AI and the Gemini API; streaming: the last
// chunk's candidate) for WithFinishReason. STOP maps to stop, MAX_TOKENS to
// length, SAFETY, RECITATION, BLOCKLIST, PROHIBITED_CONTENT, SPII, MODEL_ARMOR
// and the IMAGE_SAFETY / IMAGE_PROHIBITED_CONTENT / IMAGE_RECITATION variants to
// content_filter, anything else (OTHER, MALFORMED_FUNCTION_CALL, …) to other,
// and "" or FINISH_REASON_UNSPECIFIED to "". Gemini ends a function-calling
// turn with STOP, so a tool call reads as stop: the response parts are not
// inspected.
func GeminiFinishReason(finishReason string) string {
	return lookupSignal(geminiFinishReasons, finishReason, FinishReasonOther)
}

// VertexServiceTier normalizes a Vertex AI usageMetadata.trafficType for
// WithServiceTier. ON_DEMAND (pay-as-you-go) maps to standard,
// ON_DEMAND_PRIORITY to fast, ON_DEMAND_FLEX to flex, anything else
// (PROVISIONED_THROUGHPUT, …) to other, and "" or TRAFFIC_TYPE_UNSPECIFIED to
// "". Provisioned Throughput is reserved capacity rather than a speed or price
// tier, so it has no closer value than other.
func VertexServiceTier(trafficType string) string {
	return lookupSignal(vertexTrafficTypes, trafficType, ServiceTierOther)
}

// OpenAIServiceTier normalizes an OpenAI response service_tier (Chat
// Completions and Responses) for WithServiceTier. default maps to standard,
// flex to flex, priority and fast to fast, ultrafast to ultrafast, anything
// else (scale, auto, …) to other, and "" to "".
func OpenAIServiceTier(serviceTier string) string {
	return lookupSignal(openAIServiceTiers, serviceTier, ServiceTierOther)
}

// AnthropicServiceTier normalizes Anthropic's tier signals for WithServiceTier.
// The response usage.speed reports the speed actually used, so it wins; the
// request speed counts only when the response has none. A resulting speed of
// "fast" yields fast. Otherwise usage.service_tier decides: standard maps to
// standard, priority to fast, batch to batch, anything else to other. No value
// anywhere yields "".
func AnthropicServiceTier(responseSpeed, requestSpeed, usageServiceTier string) string {
	speed := responseSpeed
	if speed == "" {
		speed = requestSpeed
	}
	if speed == "fast" {
		return ServiceTierFast
	}
	return lookupSignal(anthropicServiceTiers, usageServiceTier, ServiceTierOther)
}

// asFinishReason passes a value already in FinishReasons through, coerces any
// other non-empty value to other, and keeps "" as "" (label omitted).
func asFinishReason(value string) string {
	return asVocabulary(value, FinishReasons[:], FinishReasonOther)
}

// asServiceTier is asFinishReason for ServiceTiers.
func asServiceTier(value string) string {
	return asVocabulary(value, ServiceTiers[:], ServiceTierOther)
}

// asVocabulary is the shared vocabulary guard behind asFinishReason and
// asServiceTier.
func asVocabulary(value string, vocabulary []string, other string) string {
	if value == "" {
		return ""
	}
	for _, known := range vocabulary {
		if known == value {
			return value
		}
	}
	return other
}

// cacheTTLIndex returns the index in CacheTTLs of ttl, mapping anything that is
// not one of the four named TTLs (including "unknown" itself) to the index of
// CacheTTLUnknown.
func cacheTTLIndex(ttl string) int {
	for index, known := range CacheTTLs {
		if known == ttl {
			return index
		}
	}
	return cacheTTLUnknownIndex
}

// cacheTTLUnknownIndex is the position of CacheTTLUnknown in CacheTTLs.
const cacheTTLUnknownIndex = len(CacheTTLs) - 1

// cacheTTLIncrement is one point on frugal.gen_ai.cache_write_tokens_by_ttl.
type cacheTTLIncrement struct {
	ttl    string
	tokens int64
}

// cacheWriteTTLIncrements computes the per-TTL increments for one call, in
// CacheTTLs order. Without a reported cache-write total the buckets are taken
// as is. With one, buckets are taken in CacheTTLs order and clamped so they
// never sum to more than the total, and any of the total the breakdown does not
// cover (no breakdown at all, or a partial one) is added to unknown, so the
// counter's sum equals the cache_write_tokens histogram's sum. Zero buckets are
// skipped. Negative values never reach here: the options drop them.
func cacheWriteTTLIncrements(usage usageData) []cacheTTLIncrement {
	var amounts [len(CacheTTLs)]int64
	remaining := usage.cacheWriteTokens
	for index := range CacheTTLs {
		if !usage.hasCacheWriteByTTL[index] {
			continue
		}
		amount := usage.cacheWriteByTTL[index]
		if usage.hasCacheWriteTokens {
			amount = min(amount, remaining)
			remaining -= amount
		}
		amounts[index] = amount
	}
	if usage.hasCacheWriteTokens && remaining > 0 {
		amounts[cacheTTLUnknownIndex] += remaining
	}
	var out []cacheTTLIncrement
	for index, ttl := range CacheTTLs {
		if amounts[index] > 0 {
			out = append(out, cacheTTLIncrement{ttl: ttl, tokens: amounts[index]})
		}
	}
	return out
}
