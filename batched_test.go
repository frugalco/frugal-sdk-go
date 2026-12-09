package frugal_test

// frugal.batched: the manual CallInfo.Batched flag reaches every point of the
// call, on success and failure, and defaults to false.

import (
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// assertBatchedEverywhere checks every collected point carries want.
func assertBatchedEverywhere(t *testing.T, points []capturedPoint, want bool) {
	t.Helper()
	if len(points) == 0 {
		t.Fatal("no points recorded")
	}
	for _, point := range points {
		if got, ok := point.attrs[frugal.AttrFrugalBatched]; !ok || got != want {
			t.Errorf("%s: %s = %v (present %v), want %v", point.name, frugal.AttrFrugalBatched, got, ok, want)
		}
	}
}

func TestBatchedTrueIsOnEveryPoint(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{
		Operation: frugal.OpInvokeAgent,
		MaxTokens: 100,
		Batched:   true,
	}).End(
		frugal.WithInputTokens(1),
		frugal.WithOutputTokens(2),
		frugal.WithCacheReadTokens(3),
		frugal.WithCacheWriteTokens(4),
		frugal.WithReasoningTokens(5),
		frugal.WithAgentTurns(6),
	)
	frugal.StartAICall(frugal.CallInfo{Batched: true}).Fail(boom{detail: "x"})

	points := captured.collect(t)
	for _, name := range []string{
		frugal.MetricOperationDuration, frugal.MetricCalls, frugal.MetricTokenUsage,
		frugal.MetricCacheReadTokens, frugal.MetricCacheWriteTokens, frugal.MetricReasoningTokens,
		frugal.MetricAgentTurns, frugal.MetricOutputCapUtilization, frugal.MetricErrors,
	} {
		if pointCount(points, name) == 0 {
			t.Errorf("no %s point recorded", name)
		}
	}
	assertBatchedEverywhere(t, points, true)
}

func TestBatchedDefaultsToFalseOnEveryPoint(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 100}).End(frugal.WithInputTokens(1), frugal.WithOutputTokens(2))
	frugal.StartAICall(frugal.CallInfo{}).Fail(boom{detail: "x"})

	assertBatchedEverywhere(t, captured.collect(t), false)
}

func TestBatchedSplitsSeriesFromSyncCalls(t *testing.T) {
	captured := trackEnv(t)

	for _, batched := range []bool{true, false} {
		_, _ = frugal.TrackAICall(frugal.CallInfo{Batched: batched},
			func(report func(...frugal.UsageOption)) (int, error) {
				report(frugal.WithInputTokens(1))
				return 0, nil
			})
	}

	calls := byName(captured.collect(t), frugal.MetricCalls)
	seen := map[any]int{}
	for _, point := range calls {
		seen[point.attrs[frugal.AttrFrugalBatched]] += int(point.sum)
	}
	if seen[true] != 1 || seen[false] != 1 || len(calls) != 2 {
		t.Errorf("calls by %s = %v over %d series, want one true and one false", frugal.AttrFrugalBatched, seen, len(calls))
	}
}
