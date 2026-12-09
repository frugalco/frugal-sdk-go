package frugal_test

// frugal.gen_ai.agent.turns: recorded only on a successful invoke_agent call
// that reported a positive turn count, fanned out like every other call metric.

import (
	"slices"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// componentTrackEnv is trackEnv with FRUGAL_COMPONENTS set, so the fan-out
// series can be asserted through the public API.
func componentTrackEnv(t *testing.T, components string) *capture {
	t.Helper()
	clearEnv(t)
	resetState(t)

	t.Setenv("FRUGAL_CUSTOMER_ID", "test-customer")
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	t.Setenv("FRUGAL_MAX_CALL_SITES", "0")
	t.Setenv("FRUGAL_COMPONENTS", components)

	captured, _ := newCapture(t, mustLoad(t))
	return captured
}

func TestAgentTurnsRecordedOnInvokeAgentSuccess(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{
		Provider:  frugal.ProviderAnthropic,
		Operation: frugal.OpInvokeAgent,
		Model:     "claude-x",
	}).End(frugal.WithAgentTurns(7))

	points := captured.collect(t)
	turns := onlyPoint(t, points, frugal.MetricAgentTurns)
	if turns.sum != 7 || turns.count != 1 {
		t.Errorf("agent turns point = (sum %v, count %d), want (7, 1)", turns.sum, turns.count)
	}
	assertAttrs(t, turns, map[string]any{
		frugal.AttrGenAIOperationName: frugal.OpInvokeAgent,
		frugal.AttrGenAISystem:        frugal.ProviderAnthropic,
		frugal.AttrGenAIRequestModel:  "claude-x",
		frugal.AttrFrugalProjectID:    "test-project",
		frugal.AttrFrugalBatched:      false,
	})
	// Turns alone carry no token accounting: no token point is invented.
	assertNoPoints(t, points, frugal.MetricTokenUsage)
}

func TestAgentTurnsLastWriteWins(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent})
	call.SetUsage(frugal.WithAgentTurns(3))
	call.End(frugal.WithAgentTurns(12))

	if got := onlyPoint(t, captured.collect(t), frugal.MetricAgentTurns).sum; got != 12 {
		t.Errorf("agent turns sum = %v, want 12 (last write wins)", got)
	}
}

func TestAgentTurnsNotRecordedOutsideInvokeAgent(t *testing.T) {
	for _, operation := range []string{"", frugal.OpChat, frugal.OpCreateAgent, "not-an-op"} {
		t.Run("op="+operation, func(t *testing.T) {
			captured := trackEnv(t)

			frugal.StartAICall(frugal.CallInfo{Operation: operation}).End(frugal.WithAgentTurns(4))

			points := captured.collect(t)
			assertNoPoints(t, points, frugal.MetricAgentTurns)
			if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
				t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
			}
		})
	}
}

func TestAgentTurnsNotRecordedOnFail(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent})
	call.SetUsage(frugal.WithAgentTurns(5))
	call.Fail(boom{detail: "agent gave up"})

	points := captured.collect(t)
	assertNoPoints(t, points, frugal.MetricAgentTurns)
	if got := onlyPoint(t, points, frugal.MetricErrors).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricErrors, got)
	}
}

func TestAgentTurnsZeroAndNegativeAreDropped(t *testing.T) {
	for _, turns := range []int64{0, -1, -50} {
		captured := trackEnv(t)

		frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent}).End(frugal.WithAgentTurns(turns))

		points := captured.collect(t)
		assertNoPoints(t, points, frugal.MetricAgentTurns)
		if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
			t.Errorf("turns=%d: %s sum = %v, want 1", turns, frugal.MetricCalls, got)
		}
	}
}

func TestAgentTurnsUnreportedEmitsNothing(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent}).End()

	assertNoPoints(t, captured.collect(t), frugal.MetricAgentTurns)
}

func TestAgentTurnsFanOutByComponent(t *testing.T) {
	captured := componentTrackEnv(t, "ai-handler,reco")

	frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent}).End(frugal.WithAgentTurns(2))

	turns := byName(captured.collect(t), frugal.MetricAgentTurns)
	got := componentsOf(turns)
	slices.Sort(got)
	if want := []string{"", "ai-handler", "reco"}; !equalStrings(got, want) {
		t.Errorf("agent turns components = %v, want %v", got, want)
	}
	for _, point := range turns {
		if point.sum != 2 {
			t.Errorf("component %v: agent turns sum = %v, want 2", point.attrs[frugal.AttrFrugalComponent], point.sum)
		}
	}
}

func TestAgentTurnsBucketBoundaries(t *testing.T) {
	want := []float64{1, 2, 3, 4, 5, 6, 8, 10, 12, 15, 20, 25, 30, 40, 50, 75, 100}

	got := frugal.AgentTurnBuckets()
	if !slices.Equal(got, want) {
		t.Fatalf("AgentTurnBuckets() = %v, want %v", got, want)
	}
	// Each call must return a fresh slice: the aggregation owns the one it gets.
	got[0] = -1
	if again := frugal.AgentTurnBuckets(); again[0] != 1 {
		t.Errorf("AgentTurnBuckets() shares its backing array: got %v after mutating a previous result", again)
	}

	captured := trackEnv(t)
	frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent}).End(frugal.WithAgentTurns(9))
	if bounds := onlyPoint(t, captured.collect(t), frugal.MetricAgentTurns).bounds; !slices.Equal(bounds, want) {
		t.Errorf("agent turns histogram bounds = %v, want %v", bounds, want)
	}
}

func TestAgentCapUtilizationIsPerResponseMean(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent, MaxTokens: 1000}).End(
		frugal.WithOutputTokens(1500),
		frugal.WithAgentTurns(3),
	)

	if got := onlyPoint(t, captured.collect(t), frugal.MetricOutputCapUtilization).sum; got != 0.5 {
		t.Errorf("agent cap utilization = %v, want 0.5 (1500 / (1000 * 3))", got)
	}
}

func TestAgentCapUtilizationClampsAtOne(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent, MaxTokens: 100}).End(
		frugal.WithOutputTokens(900),
		frugal.WithAgentTurns(2),
	)

	if got := onlyPoint(t, captured.collect(t), frugal.MetricOutputCapUtilization).sum; got != 1 {
		t.Errorf("agent cap utilization = %v, want 1 (clamped)", got)
	}
}

func TestAgentCapUtilizationNeedsAValidTurnCount(t *testing.T) {
	cases := map[string][]frugal.UsageOption{
		"no turns":      {frugal.WithOutputTokens(500)},
		"zero turns":    {frugal.WithOutputTokens(500), frugal.WithAgentTurns(0)},
		"negative turn": {frugal.WithOutputTokens(500), frugal.WithAgentTurns(-2)},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			captured := trackEnv(t)
			frugal.StartAICall(frugal.CallInfo{Operation: frugal.OpInvokeAgent, MaxTokens: 1000}).End(opts...)
			assertNoPoints(t, captured.collect(t), frugal.MetricOutputCapUtilization)
		})
	}
}

func TestChatCapUtilizationIgnoresAgentTurns(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 1000}).End(
		frugal.WithOutputTokens(500),
		frugal.WithAgentTurns(5),
	)

	if got := onlyPoint(t, captured.collect(t), frugal.MetricOutputCapUtilization).sum; got != 0.5 {
		t.Errorf("chat cap utilization = %v, want 0.5 (unscaled)", got)
	}
}
