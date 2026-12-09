package frugal_test

// Usage signals: the vendor normalizers, frugal.finish_reason and
// frugal.service_tier on frugal.gen_ai.calls, the cache-write TTL counter,
// and thinking tokens on frugal.gen_ai.reasoning_tokens.

import (
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"

	frugal "github.com/frugalco/frugal-sdk-go"
)

type normalizerCase struct {
	raw  string
	want string
}

func runNormalizer(t *testing.T, name string, normalize func(string) string, cases []normalizerCase) {
	t.Helper()
	for _, tc := range cases {
		if got := normalize(tc.raw); got != tc.want {
			t.Errorf("%s(%q) = %q, want %q", name, tc.raw, got, tc.want)
		}
	}
}

func TestFinishReasonAnthropic(t *testing.T) {
	runNormalizer(t, "AnthropicFinishReason", frugal.AnthropicFinishReason, []normalizerCase{
		{"end_turn", frugal.FinishReasonStop},
		{"stop_sequence", frugal.FinishReasonStop},
		{"max_tokens", frugal.FinishReasonLength},
		{"model_context_window_exceeded", frugal.FinishReasonContextWindow},
		{"tool_use", frugal.FinishReasonToolCall},
		{"refusal", frugal.FinishReasonRefusal},
		{"pause_turn", frugal.FinishReasonOther},
		{"something_new", frugal.FinishReasonOther},
		{"", ""},
	})
}

func TestFinishReasonChat(t *testing.T) {
	runNormalizer(t, "ChatFinishReason", frugal.ChatFinishReason, []normalizerCase{
		{"stop", frugal.FinishReasonStop},
		{"length", frugal.FinishReasonLength},
		{"tool_calls", frugal.FinishReasonToolCall},
		{"function_call", frugal.FinishReasonToolCall},
		{"content_filter", frugal.FinishReasonContentFilter},
		{"end_turn", frugal.FinishReasonOther},
		{"", ""},
	})
}

func TestFinishReasonConverse(t *testing.T) {
	runNormalizer(t, "ConverseFinishReason", frugal.ConverseFinishReason, []normalizerCase{
		{"end_turn", frugal.FinishReasonStop},
		{"stop_sequence", frugal.FinishReasonStop},
		{"max_tokens", frugal.FinishReasonLength},
		{"model_context_window_exceeded", frugal.FinishReasonContextWindow},
		{"tool_use", frugal.FinishReasonToolCall},
		{"guardrail_intervened", frugal.FinishReasonContentFilter},
		{"content_filtered", frugal.FinishReasonContentFilter},
		{"malformed_model_output", frugal.FinishReasonOther},
		{"malformed_tool_use", frugal.FinishReasonOther},
		{"refusal", frugal.FinishReasonOther},
		{"", ""},
	})
}

func TestFinishReasonResponses(t *testing.T) {
	cases := []struct {
		status, reason, want string
	}{
		{"completed", "", frugal.FinishReasonStop},
		{"completed", "max_output_tokens", frugal.FinishReasonStop},
		{"incomplete", "max_output_tokens", frugal.FinishReasonLength},
		{"incomplete", "content_filter", frugal.FinishReasonContentFilter},
		{"incomplete", "something_else", frugal.FinishReasonOther},
		{"incomplete", "", frugal.FinishReasonOther},
		{"failed", "", frugal.FinishReasonOther},
		{"cancelled", "", frugal.FinishReasonOther},
		{"queued", "", ""},
		{"in_progress", "", ""},
		{"", "max_output_tokens", ""},
	}
	for _, tc := range cases {
		if got := frugal.ResponsesFinishReason(tc.status, tc.reason); got != tc.want {
			t.Errorf("ResponsesFinishReason(%q, %q) = %q, want %q", tc.status, tc.reason, got, tc.want)
		}
	}
}

func TestGeminiFinishReason(t *testing.T) {
	runNormalizer(t, "GeminiFinishReason", frugal.GeminiFinishReason, []normalizerCase{
		{"STOP", frugal.FinishReasonStop},
		{"MAX_TOKENS", frugal.FinishReasonLength},
		{"SAFETY", frugal.FinishReasonContentFilter},
		{"RECITATION", frugal.FinishReasonContentFilter},
		{"BLOCKLIST", frugal.FinishReasonContentFilter},
		{"PROHIBITED_CONTENT", frugal.FinishReasonContentFilter},
		{"SPII", frugal.FinishReasonContentFilter},
		{"MODEL_ARMOR", frugal.FinishReasonContentFilter},
		{"IMAGE_SAFETY", frugal.FinishReasonContentFilter},
		{"IMAGE_PROHIBITED_CONTENT", frugal.FinishReasonContentFilter},
		{"IMAGE_RECITATION", frugal.FinishReasonContentFilter},
		{"OTHER", frugal.FinishReasonOther},
		{"MALFORMED_FUNCTION_CALL", frugal.FinishReasonOther},
		{"LANGUAGE", frugal.FinishReasonOther},
		// Matching is exact, as in the other normalizers.
		{"stop", frugal.FinishReasonOther},
		{"FINISH_REASON_UNSPECIFIED", ""},
		{"", ""},
	})
}

func TestVertexServiceTier(t *testing.T) {
	runNormalizer(t, "VertexServiceTier", frugal.VertexServiceTier, []normalizerCase{
		{"ON_DEMAND", frugal.ServiceTierStandard},
		{"ON_DEMAND_PRIORITY", frugal.ServiceTierFast},
		{"ON_DEMAND_FLEX", frugal.ServiceTierFlex},
		{"PROVISIONED_THROUGHPUT", frugal.ServiceTierOther},
		{"SOMETHING_NEW", frugal.ServiceTierOther},
		{"TRAFFIC_TYPE_UNSPECIFIED", ""},
		{"", ""},
	})
}

func TestServiceTierOpenAI(t *testing.T) {
	runNormalizer(t, "OpenAIServiceTier", frugal.OpenAIServiceTier, []normalizerCase{
		{"default", frugal.ServiceTierStandard},
		{"flex", frugal.ServiceTierFlex},
		{"priority", frugal.ServiceTierFast},
		{"fast", frugal.ServiceTierFast},
		{"ultrafast", frugal.ServiceTierUltrafast},
		{"scale", frugal.ServiceTierOther},
		{"auto", frugal.ServiceTierOther},
		{"", ""},
	})
}

func TestServiceTierAnthropic(t *testing.T) {
	cases := []struct {
		responseSpeed, requestSpeed, usageTier, want string
	}{
		{"fast", "", "", frugal.ServiceTierFast},
		{"", "fast", "", frugal.ServiceTierFast},
		{"fast", "", "standard", frugal.ServiceTierFast},
		// The response speed reports what was actually used, so it wins.
		{"standard", "fast", "standard", frugal.ServiceTierStandard},
		{"", "", "standard", frugal.ServiceTierStandard},
		{"", "", "priority", frugal.ServiceTierFast},
		{"", "", "batch", frugal.ServiceTierBatch},
		{"", "", "mystery", frugal.ServiceTierOther},
		{"standard", "", "", ""},
		{"", "", "", ""},
	}
	for _, tc := range cases {
		if got := frugal.AnthropicServiceTier(tc.responseSpeed, tc.requestSpeed, tc.usageTier); got != tc.want {
			t.Errorf("AnthropicServiceTier(%q, %q, %q) = %q, want %q",
				tc.responseSpeed, tc.requestSpeed, tc.usageTier, got, tc.want)
		}
	}
}

// Every normalizer output must be in the vocabulary (or "" for omitted).
func TestFinishReasonAndServiceTierNormalizersStayInVocabulary(t *testing.T) {
	inFinish := map[string]bool{"": true}
	for _, value := range frugal.FinishReasons {
		inFinish[value] = true
	}
	inTier := map[string]bool{"": true}
	for _, value := range frugal.ServiceTiers {
		inTier[value] = true
	}
	raws := []string{"", "end_turn", "stop", "length", "tool_use", "tool_calls", "max_tokens",
		"guardrail_intervened", "default", "priority", "batch", "standard", "fast", "x",
		"STOP", "MAX_TOKENS", "SAFETY", "FINISH_REASON_UNSPECIFIED", "ON_DEMAND", "ON_DEMAND_FLEX",
		"PROVISIONED_THROUGHPUT"}
	for _, raw := range raws {
		for _, got := range []string{
			frugal.AnthropicFinishReason(raw), frugal.ChatFinishReason(raw),
			frugal.ConverseFinishReason(raw), frugal.ResponsesFinishReason(raw, raw),
			frugal.GeminiFinishReason(raw),
		} {
			if !inFinish[got] {
				t.Errorf("finish normalizer returned %q for %q", got, raw)
			}
		}
		for _, got := range []string{
			frugal.OpenAIServiceTier(raw), frugal.AnthropicServiceTier(raw, raw, raw),
			frugal.VertexServiceTier(raw),
		} {
			if !inTier[got] {
				t.Errorf("tier normalizer returned %q for %q", got, raw)
			}
		}
	}
}

func TestFinishReasonAndServiceTierLabelOnCallsOnly(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 100}).End(
		frugal.WithInputTokens(1),
		frugal.WithOutputTokens(100),
		frugal.WithCacheWriteTokens(3),
		frugal.WithReasoningTokens(4),
		frugal.WithFinishReason(frugal.AnthropicFinishReason("max_tokens")),
		frugal.WithServiceTier(frugal.OpenAIServiceTier("priority")),
	)

	points := captured.collect(t)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalFinishReason: frugal.FinishReasonLength,
		frugal.AttrFrugalServiceTier:  frugal.ServiceTierFast,
	})
	for _, point := range points {
		if point.name == frugal.MetricCalls {
			continue
		}
		assertNoAttr(t, point, frugal.AttrFrugalFinishReason)
		assertNoAttr(t, point, frugal.AttrFrugalServiceTier)
	}
	if pointCount(points, frugal.MetricTokenUsage) != 2 {
		t.Errorf("token usage points = %d, want 2", pointCount(points, frugal.MetricTokenUsage))
	}
}

func TestFinishReasonAndServiceTierAbsentWhenNotReported(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(frugal.WithInputTokens(1))
	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithFinishReason(""),
		frugal.WithServiceTier(frugal.OpenAIServiceTier("")),
	)

	for _, point := range byName(captured.collect(t), frugal.MetricCalls) {
		assertNoAttr(t, point, frugal.AttrFrugalFinishReason)
		assertNoAttr(t, point, frugal.AttrFrugalServiceTier)
	}
}

func TestFinishReasonAndServiceTierCoerceUnknownToOther(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithFinishReason("end_turn"),
		frugal.WithServiceTier("priority"),
	)

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalFinishReason: frugal.FinishReasonOther,
		frugal.AttrFrugalServiceTier:  frugal.ServiceTierOther,
	})
}

func TestFinishReasonLastReportWinsAndEmptyClears(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.SetUsage(frugal.WithFinishReason(frugal.FinishReasonStop), frugal.WithServiceTier(frugal.ServiceTierFlex))
	call.SetUsage(frugal.WithFinishReason(frugal.FinishReasonToolCall))
	call.End(frugal.WithServiceTier(""))

	calls := onlyPoint(t, captured.collect(t), frugal.MetricCalls)
	assertAttrs(t, calls, map[string]any{frugal.AttrFrugalFinishReason: frugal.FinishReasonToolCall})
	assertNoAttr(t, calls, frugal.AttrFrugalServiceTier)
}

// Both labels ride the success path only: neither is on a failed call, even
// when Fail itself is passed them alongside billed usage.
func TestFinishReasonAndServiceTierNotOnFailure(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{Batched: true})
	call.SetUsage(frugal.WithFinishReason(frugal.FinishReasonStop), frugal.WithServiceTier(frugal.ServiceTierFlex))
	call.Fail(boom{detail: "x"}, frugal.WithInputTokens(1), frugal.WithServiceTier(frugal.ServiceTierFast))

	calls := onlyPoint(t, captured.collect(t), frugal.MetricCalls)
	assertAttrs(t, calls, map[string]any{frugal.AttrFrugalErrorType: "boom"})
	assertNoAttr(t, calls, frugal.AttrFrugalFinishReason)
	assertNoAttr(t, calls, frugal.AttrFrugalServiceTier)
}

func TestServiceTierBatchedDefaultsToBatch(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{Batched: true, Model: "implicit"}).End(frugal.WithInputTokens(1))
	frugal.StartAICall(frugal.CallInfo{Batched: true, Model: "explicit"}).End(
		frugal.WithServiceTier(frugal.ServiceTierFlex))
	frugal.StartAICall(frugal.CallInfo{Model: "sync"}).End(frugal.WithInputTokens(1))

	want := map[string]any{"implicit": frugal.ServiceTierBatch, "explicit": frugal.ServiceTierFlex}
	for _, point := range byName(captured.collect(t), frugal.MetricCalls) {
		model := point.attrs[frugal.AttrGenAIRequestModel]
		if model == "sync" {
			assertNoAttr(t, point, frugal.AttrFrugalServiceTier)
			continue
		}
		assertAttrs(t, point, map[string]any{frugal.AttrFrugalServiceTier: want[model.(string)]})
	}
}

// ttlSums reads the cache_write_tokens_by_ttl counter back as ttl -> sum.
func ttlSums(t *testing.T, points []capturedPoint) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, point := range byName(points, frugal.MetricCacheWriteTokensByTTL) {
		ttl, _ := point.attrs[frugal.AttrFrugalCacheTTL].(string)
		out[ttl] += point.sum
	}
	return out
}

func assertTTLSums(t *testing.T, got, want map[string]float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("ttl sums = %v, want %v", got, want)
		return
	}
	for ttl, sum := range want {
		if got[ttl] != sum {
			t.Errorf("ttl sums = %v, want %v", got, want)
			return
		}
	}
}

func TestCacheWriteTTLFullBreakdown(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithCacheWriteTokens(300),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 100),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL1h, 200),
	)

	points := captured.collect(t)
	assertTTLSums(t, ttlSums(t, points), map[string]float64{"5m": 100, "1h": 200})
	// The histogram keeps its one-record-per-call semantics.
	hist := onlyPoint(t, points, frugal.MetricCacheWriteTokens)
	if hist.sum != 300 || hist.count != 1 {
		t.Errorf("cache_write_tokens = (sum %v, count %d), want (300, 1)", hist.sum, hist.count)
	}
}

func TestCacheWriteTTLPartialBreakdownRemainderIsUnknown(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithCacheWriteTokens(500),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL30m, 120),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL12h, 0),
	)

	assertTTLSums(t, ttlSums(t, captured.collect(t)), map[string]float64{"30m": 120, "unknown": 380})
}

func TestCacheWriteTTLOverCoveredBreakdownIsClampedToTotal(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithCacheWriteTokens(100),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 70),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL1h, 50),
	)

	points := captured.collect(t)
	assertTTLSums(t, ttlSums(t, points), map[string]float64{"5m": 70, "1h": 30})
	hist := onlyPoint(t, points, frugal.MetricCacheWriteTokens)
	if hist.sum != 100 {
		t.Errorf("cache_write_tokens sum = %v, want 100", hist.sum)
	}
}

func TestCacheWriteTTLNoBreakdownIsAllUnknown(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(frugal.WithCacheWriteTokens(64))

	assertTTLSums(t, ttlSums(t, captured.collect(t)), map[string]float64{"unknown": 64})
}

func TestCacheWriteTTLUnrecognizedTTLIsUnknown(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithCacheWriteTokens(50),
		frugal.WithCacheWriteTokensByTTL("2h", 30),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 10),
	)

	// 30 reported under unknown plus the 10 the breakdown leaves uncovered.
	assertTTLSums(t, ttlSums(t, captured.collect(t)), map[string]float64{"5m": 10, "unknown": 40})
}

func TestCacheWriteTTLZeroAndNegativeEmitNothing(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithCacheWriteTokens(0),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 0),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL1h, -5),
	)
	frugal.StartAICall(frugal.CallInfo{}).End(frugal.WithInputTokens(1))

	points := captured.collect(t)
	assertNoPoints(t, points, frugal.MetricCacheWriteTokensByTTL)
	// The explicit zero still reaches the histogram, as every reported zero does.
	if got := onlyPoint(t, points, frugal.MetricCacheWriteTokens).count; got != 1 {
		t.Errorf("cache_write_tokens count = %d, want 1", got)
	}
}

func TestCacheWriteTTLLastReportPerBucketWins(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.SetUsage(frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 10), frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL1h, 7))
	call.End(frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 25))

	// No total reported: the buckets are taken as is, nothing goes to unknown.
	assertTTLSums(t, ttlSums(t, captured.collect(t)), map[string]float64{"5m": 25, "1h": 7})
}

func TestCacheWriteTTLCarriesHistogramAttributes(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderAnthropic, Model: "claude-x", MessageCount: 3}).End(
		frugal.WithResponseModel("claude-x-1"),
		frugal.WithCacheWriteTokens(9),
		frugal.WithFinishReason(frugal.FinishReasonStop),
	)

	points := captured.collect(t)
	hist := onlyPoint(t, points, frugal.MetricCacheWriteTokens)
	ttl := onlyPoint(t, points, frugal.MetricCacheWriteTokensByTTL)
	if len(ttl.attrs) != len(hist.attrs)+1 {
		t.Errorf("ttl attrs = %v, want histogram attrs %v plus %s", ttl.attrs, hist.attrs, frugal.AttrFrugalCacheTTL)
	}
	assertAttrs(t, ttl, hist.attrs)
	assertAttrs(t, ttl, map[string]any{frugal.AttrFrugalCacheTTL: frugal.CacheTTLUnknown})
	assertNoAttr(t, ttl, frugal.AttrFrugalFinishReason)
	assertNoAttr(t, ttl, frugal.AttrFrugalHistoryBucket)
}

// A bare Fail emits no cache metrics, the TTL counter included.
func TestCacheWriteTTLNotOnFailure(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.SetUsage(frugal.WithCacheWriteTokens(9), frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 9))
	call.Fail(boom{detail: "x"})

	assertNoPoints(t, captured.collect(t), frugal.MetricCacheWriteTokensByTTL)
}

// Usage passed to Fail itself records the TTL split too, labeled with the error
// type, so the counter keeps summing to the cache_write_tokens histogram.
func TestCacheWriteTTLOnFailWithUsage(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.Fail(boom{detail: "x"},
		frugal.WithCacheWriteTokens(9),
		frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 6),
	)

	points := captured.collect(t)
	assertTTLSums(t, ttlSums(t, points), map[string]float64{"5m": 6, "unknown": 3})
	for _, point := range points {
		if point.name == frugal.MetricCacheWriteTokensByTTL {
			assertAttrs(t, point, map[string]any{frugal.AttrFrugalErrorType: "boom"})
		}
	}
}

func TestCacheWriteTTLFansOutPerComponent(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig("ai-handler", "reco"))

	frugal.EmitForTests(built, frugal.MetricCacheWriteTokensByTTL, 5,
		append(baseAttrs(), attribute.String(frugal.AttrFrugalCacheTTL, frugal.CacheTTL1h)))

	points := byName(captured.collect(t), frugal.MetricCacheWriteTokensByTTL)
	if len(points) != 3 {
		t.Fatalf("points = %d, want 3 (base + 2 components)", len(points))
	}
	components := componentsOf(points)
	slices.Sort(components)
	if want := []string{"", "ai-handler", "reco"}; !slices.Equal(components, want) {
		t.Errorf("components = %v, want %v", components, want)
	}
	for _, point := range points {
		if point.sum != 5 || point.attrs[frugal.AttrFrugalCacheTTL] != frugal.CacheTTL1h {
			t.Errorf("point %v: sum %v", point.attrs, point.sum)
		}
	}
}

// Thinking tokens (Anthropic usage.output_tokens_details.thinking_tokens) are
// reported through WithReasoningTokens and land on reasoning_tokens without
// changing the output-token point.
func TestFinishReasonWithThinkingTokensRecordsReasoning(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderAnthropic}).End(
		frugal.WithOutputTokens(900),
		frugal.WithReasoningTokens(600),
		frugal.WithFinishReason(frugal.AnthropicFinishReason("end_turn")),
	)

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricReasoningTokens).sum; got != 600 {
		t.Errorf("reasoning sum = %v, want 600", got)
	}
	if got := tokenPoint(t, points, frugal.TokenOutput).sum; got != 900 {
		t.Errorf("output sum = %v, want 900", got)
	}
	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalFinishReason: frugal.FinishReasonStop,
	})
}

// Structured output stays caller-declared: json_schema (for Anthropic
// output_config.format or Converse outputConfig.textFormat) reaches calls.
func TestFinishReasonWithStructuredOutputJSONSchema(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{StructuredOutputMode: frugal.StructuredOutputJSONSchema}).End(
		frugal.WithFinishReason(frugal.FinishReasonStop))

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputJSONSchema,
		frugal.AttrFrugalFinishReason:         frugal.FinishReasonStop,
	})
}
