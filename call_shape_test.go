package frugal_test

// Call shape: frugal.gen_ai.history_depth and the frugal.history_bucket and
// frugal.structured_output_mode labels on frugal.gen_ai.calls, all driven by
// what the caller declares in CallInfo.

import (
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

func TestHistoryBucketEdges(t *testing.T) {
	want := [...]string{"0", "1-2", "3-5", "6-10", "11-20", "21-50", "51+"}
	if frugal.HistoryBuckets != want {
		t.Errorf("HistoryBuckets = %v, want %v", frugal.HistoryBuckets, want)
	}

	cases := []struct {
		messages int
		want     string
	}{
		{-5, "0"}, {0, "0"},
		{1, "1-2"}, {2, "1-2"},
		{3, "3-5"}, {5, "3-5"},
		{6, "6-10"}, {10, "6-10"},
		{11, "11-20"}, {20, "11-20"},
		{21, "21-50"}, {50, "21-50"},
		{51, "51+"}, {10000, "51+"},
	}
	known := make(map[string]bool, len(want))
	for _, bucket := range want {
		known[bucket] = true
	}
	for _, testCase := range cases {
		got := frugal.HistoryBucket(testCase.messages)
		if got != testCase.want {
			t.Errorf("HistoryBucket(%d) = %q, want %q", testCase.messages, got, testCase.want)
		}
		if !known[got] {
			t.Errorf("HistoryBucket(%d) = %q is not in HistoryBuckets", testCase.messages, got)
		}
	}
}

func TestHistoryDepthAndBucketOnSuccess(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{
		Operation:    frugal.OpInvokeAgent,
		MaxTokens:    100,
		MessageCount: 7,
	}).End(
		frugal.WithInputTokens(1),
		frugal.WithOutputTokens(2),
		frugal.WithCacheReadTokens(3),
		frugal.WithReasoningTokens(4),
		frugal.WithAgentTurns(5),
	)

	points := captured.collect(t)

	depth := onlyPoint(t, points, frugal.MetricHistoryDepth)
	if depth.sum != 7 || depth.count != 1 {
		t.Errorf("history depth point = (sum %v, count %d), want (7, 1)", depth.sum, depth.count)
	}
	assertAttrs(t, depth, map[string]any{
		frugal.AttrGenAIOperationName: frugal.OpInvokeAgent,
		frugal.AttrFrugalProjectID:    "test-project",
	})
	assertNoAttr(t, depth, frugal.AttrFrugalHistoryBucket)
	assertNoAttr(t, depth, frugal.AttrFrugalErrorType)

	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{frugal.AttrFrugalHistoryBucket: "6-10"})
	assertAttrs(t, tokenPoint(t, points, frugal.TokenInput), map[string]any{frugal.AttrFrugalHistoryBucket: "6-10"})
	assertAttrs(t, tokenPoint(t, points, frugal.TokenOutput), map[string]any{frugal.AttrFrugalHistoryBucket: "6-10"})

	// The bucket is a calls / token.usage label only, as in the siblings.
	for _, name := range []string{
		frugal.MetricOperationDuration, frugal.MetricCacheReadTokens, frugal.MetricReasoningTokens,
		frugal.MetricAgentTurns, frugal.MetricOutputCapUtilization,
	} {
		assertNoAttr(t, onlyPoint(t, points, name), frugal.AttrFrugalHistoryBucket)
	}
}

func TestHistoryDepthOnFailureStripsErrorType(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{MessageCount: 2}).Fail(boom{detail: "x"})

	points := captured.collect(t)

	depth := onlyPoint(t, points, frugal.MetricHistoryDepth)
	if depth.sum != 2 {
		t.Errorf("history depth sum = %v, want 2", depth.sum)
	}
	assertNoAttr(t, depth, frugal.AttrFrugalErrorType)

	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalHistoryBucket: "1-2",
		frugal.AttrFrugalErrorType:     "boom",
	})
	failures := onlyPoint(t, points, frugal.MetricErrors)
	assertAttrs(t, failures, map[string]any{frugal.AttrFrugalErrorType: "boom"})
	assertNoAttr(t, failures, frugal.AttrFrugalHistoryBucket)
	assertNoPoints(t, points, frugal.MetricTokenUsage)
}

// historyCall finishes one call from a single shared call site, so success and
// failure land on the same caller attributes.
func historyCall(fail bool) {
	call := frugal.StartAICall(frugal.CallInfo{MessageCount: 4})
	if fail {
		call.Fail(boom{detail: "x"})
		return
	}
	call.End()
}

// TestHistoryDepthSuccessAndFailureShareOneSeries is the reason the error type
// is stripped: with it, success and failure points would split per exception
// class and stop being additive.
func TestHistoryDepthSuccessAndFailureShareOneSeries(t *testing.T) {
	captured := trackEnv(t)

	historyCall(false)
	historyCall(true)

	depth := onlyPoint(t, captured.collect(t), frugal.MetricHistoryDepth)
	if depth.count != 2 || depth.sum != 8 {
		t.Errorf("history depth = (sum %v, count %d), want (8, 2) in one series", depth.sum, depth.count)
	}
}

func TestHistoryDepthAbsentWhenMessageCountUnset(t *testing.T) {
	for _, messages := range []int{0, -3} {
		captured := trackEnv(t)

		frugal.StartAICall(frugal.CallInfo{MessageCount: messages}).End(frugal.WithInputTokens(1))
		frugal.StartAICall(frugal.CallInfo{MessageCount: messages}).Fail(boom{detail: "x"})

		points := captured.collect(t)
		assertNoPoints(t, points, frugal.MetricHistoryDepth)
		for _, point := range points {
			assertNoAttr(t, point, frugal.AttrFrugalHistoryBucket)
		}
	}
}

func TestHistoryDepthFanOutByComponent(t *testing.T) {
	captured := componentTrackEnv(t, "ai-handler")

	frugal.StartAICall(frugal.CallInfo{MessageCount: 60}).End()

	points := captured.collect(t)
	if got := pointCount(points, frugal.MetricHistoryDepth); got != 2 {
		t.Errorf("history depth points = %d, want 2 (base + one component)", got)
	}
	for _, point := range byName(points, frugal.MetricCalls) {
		assertAttrs(t, point, map[string]any{frugal.AttrFrugalHistoryBucket: "51+"})
	}
}

func TestStructuredOutputModeOnCallsWhenDeclared(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{
		MaxTokens:            100,
		StructuredOutputMode: frugal.StructuredOutputJSONSchema,
		MessageCount:         3,
	}).End(frugal.WithInputTokens(1), frugal.WithOutputTokens(50))

	points := captured.collect(t)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputJSONSchema,
		frugal.AttrFrugalHistoryBucket:        "3-5",
	})
	assertAttrs(t, onlyPoint(t, points, frugal.MetricOutputCapUtilization), map[string]any{
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputJSONSchema,
	})
	// Never on token.usage, even though the bucket is.
	for _, point := range byName(points, frugal.MetricTokenUsage) {
		assertNoAttr(t, point, frugal.AttrFrugalStructuredOutputMode)
		assertAttrs(t, point, map[string]any{frugal.AttrFrugalHistoryBucket: "3-5"})
	}
	for _, name := range []string{frugal.MetricOperationDuration, frugal.MetricHistoryDepth} {
		assertNoAttr(t, onlyPoint(t, points, name), frugal.AttrFrugalStructuredOutputMode)
	}
}

func TestStructuredOutputModeOnCallsOnFailure(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{StructuredOutputMode: frugal.StructuredOutputTools}).Fail(boom{detail: "x"})

	points := captured.collect(t)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputTools,
		frugal.AttrFrugalErrorType:            "boom",
	})
	assertNoAttr(t, onlyPoint(t, points, frugal.MetricErrors), frugal.AttrFrugalStructuredOutputMode)
}

func TestStructuredOutputModeOnCallsAbsentWhenUndeclared(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 100, MessageCount: 1}).End(frugal.WithOutputTokens(10))
	frugal.StartAICall(frugal.CallInfo{}).Fail(boom{detail: "x"})

	points := captured.collect(t)
	for _, point := range byName(points, frugal.MetricCalls) {
		assertNoAttr(t, point, frugal.AttrFrugalStructuredOutputMode)
	}
	// Cap utilization keeps its always-stamped mode, defaulting to none.
	assertAttrs(t, onlyPoint(t, points, frugal.MetricOutputCapUtilization), map[string]any{
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputNone,
	})
}

func TestStructuredOutputModeOnCallsNormalizesUnknownValues(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{StructuredOutputMode: "xml"}).End()

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputNone,
	})
}
