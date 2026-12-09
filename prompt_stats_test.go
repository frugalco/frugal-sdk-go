package frugal_test

// Prompt stats on the manual helpers: what StartAICall / TrackAICall emit when
// the caller passes CallInfo.Messages, SystemPrompt, Tools or ResponseFormat.
//
// Every test sets its own sample rate (1 unless it says otherwise), so none of
// them depends on the ambient environment. Each helper form is proven through
// the same three-call driver (runPromptMatrix): a first call, an identical
// second call from the same call site, and a third call whose system prompt
// changed.

import (
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"unicode/utf8"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// promptEnv is trackEnv with the prompt-analysis sample rate pinned to 1 and any
// extra variables applied. The configuration loads lazily, on the first
// StartAICall after this returns, so the variables are in effect.
func promptEnv(t *testing.T, extra map[string]string) *capture {
	t.Helper()
	clearEnv(t)
	resetState(t)

	t.Setenv("FRUGAL_CUSTOMER_ID", "test-customer")
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	t.Setenv("FRUGAL_MAX_CALL_SITES", "0")
	t.Setenv("FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE", "1")
	for name, value := range extra {
		t.Setenv(name, value)
	}

	captured, _ := newCapture(t, mustLoad(t))
	return captured
}

const (
	promptSystemA = "Be terse. Format as JSON. <b>ok</b>"
	promptSystemB = "Be verbose. Format as JSON. <b>ok</b>"
	// promptHTMLNoise is the number of HTML-tag characters in promptSystemA.
	promptHTMLNoise = len("<b>") + len("</b>")
)

var promptMessages = []frugal.Message{
	{Role: "user", Content: "What is 6 times 7?"},
	{Role: "assistant", Content: "42"},
	{Role: "user", Content: "And 8 times 9?"},
}

// promptInfo is a request that carries all four cache-prefix blocks while
// declaring neither tools nor a response format type, so its derived mode is
// none and the structured-output hint applies.
func promptInfo(system string) frugal.CallInfo {
	return frugal.CallInfo{
		Provider:       frugal.ProviderOpenAI,
		Model:          "gpt-x",
		MaxTokens:      100,
		Messages:       promptMessages,
		SystemPrompt:   system,
		Tools:          []any{},
		ResponseFormat: map[string]any{"schema": "s"},
	}
}

// promptNoise is the expected noise ratio for promptSystemA plus promptMessages.
func promptNoise() float64 {
	text := promptSystemA
	for _, m := range promptMessages {
		text += "\n" + m.Content
	}
	return float64(promptHTMLNoise) / float64(utf8.RuneCountInString(text))
}

// sumWhere adds up the points of one metric whose attributes include want.
func sumWhere(points []capturedPoint, name string, want map[string]any) float64 {
	total := 0.0
	for _, point := range byName(points, name) {
		match := true
		for key, value := range want {
			if point.attrs[key] != value {
				match = false
				break
			}
		}
		if match {
			total += point.sum
		}
	}
	return total
}

// analyzerMetrics are the metrics only a sampled, successful call may emit.
var analyzerMetrics = []string{
	frugal.MetricFewShotCount, frugal.MetricFewShotTokens, frugal.MetricNoiseRatio,
	frugal.MetricStructuredOutputHint, frugal.MetricCachePrefixStable,
}

func assertNoAnalyzerPoints(t *testing.T, points []capturedPoint) {
	t.Helper()
	for _, name := range analyzerMetrics {
		assertNoPoints(t, points, name)
	}
}

var promptBlocks = []string{frugal.BlockSystem, frugal.BlockUser, frugal.BlockTools, frugal.BlockSchema}

// runPromptMatrix drives finish three times from one call site and asserts the
// whole matrix: derived history and mode labels, the sampled statistics, the
// duplicate states, and cache-prefix stability (first call: nothing to compare;
// second: all four blocks stable; third: the system block changed). finish must
// report output tokens so the cap-utilization ratio equals capRatio, and a
// response model "resp-model".
func runPromptMatrix(t *testing.T, captured *capture, capRatio float64, finish func(info frugal.CallInfo)) {
	t.Helper()

	finish(promptInfo(promptSystemA))
	points := captured.collect(t)

	depth := onlyPoint(t, points, frugal.MetricHistoryDepth)
	if depth.sum != 3 || depth.count != 1 {
		t.Errorf("history depth = (sum %v, count %d), want (3, 1)", depth.sum, depth.count)
	}
	assertNoAttr(t, depth, frugal.AttrFrugalErrorType)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalHistoryBucket:        "3-5",
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputNone,
	})
	assertAttrs(t, tokenPoint(t, points, frugal.TokenOutput), map[string]any{frugal.AttrFrugalHistoryBucket: "3-5"})
	capPoint := onlyPoint(t, points, frugal.MetricOutputCapUtilization)
	if math.Abs(capPoint.sum-capRatio) > 1e-9 {
		t.Errorf("cap utilization = %v, want %v", capPoint.sum, capRatio)
	}
	assertAttrs(t, capPoint, map[string]any{frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputNone})

	if got := onlyPoint(t, points, frugal.MetricFewShotCount); got.sum != 1 || got.count != 1 {
		t.Errorf("few-shot count = (sum %v, count %d), want (1, 1)", got.sum, got.count)
	}
	// "What is 6 times 7?" (18) + "\n" + "42" (2) = 21 characters, ceil(21/4) = 6.
	if got := onlyPoint(t, points, frugal.MetricFewShotTokens).sum; got != 6 {
		t.Errorf("few-shot tokens = %v, want 6", got)
	}
	if got := onlyPoint(t, points, frugal.MetricNoiseRatio).sum; math.Abs(got-promptNoise()) > 1e-9 {
		t.Errorf("noise ratio = %v, want %v", got, promptNoise())
	}
	if got := onlyPoint(t, points, frugal.MetricStructuredOutputHint).sum; got != 1 {
		t.Errorf("structured-output hint = %v, want 1", got)
	}
	for _, name := range []string{
		frugal.MetricFewShotCount, frugal.MetricFewShotTokens, frugal.MetricNoiseRatio, frugal.MetricStructuredOutputHint,
	} {
		point := onlyPoint(t, points, name)
		assertAttrs(t, point, map[string]any{frugal.AttrGenAIResponseModel: "resp-model"})
		assertNoAttr(t, point, frugal.AttrFrugalHistoryBucket)
		assertNoAttr(t, point, frugal.AttrFrugalErrorType)
	}
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupFirstSeen}); got != 1 {
		t.Errorf("first_seen = %v, want 1", got)
	}
	assertNoPoints(t, points, frugal.MetricCachePrefixStable)
	for _, point := range byName(points, frugal.MetricDuplicateRequests) {
		assertNoAttr(t, point, frugal.AttrFrugalErrorType)
	}

	// An identical second call from the same site is a repeat, and every block
	// is stable.
	finish(promptInfo(promptSystemA))
	points = captured.collect(t)
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupFirstSeen}); got != 1 {
		t.Errorf("after repeat: first_seen = %v, want 1", got)
	}
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupRepeatSeen}); got != 1 {
		t.Errorf("after repeat: repeat_seen = %v, want 1", got)
	}
	if got := pointCount(points, frugal.MetricCachePrefixStable); got != len(promptBlocks) {
		t.Errorf("cache-prefix points = %d, want %d", got, len(promptBlocks))
	}
	for _, block := range promptBlocks {
		want := map[string]any{frugal.AttrFrugalBlock: block, frugal.AttrFrugalStable: true}
		if got := sumWhere(points, frugal.MetricCachePrefixStable, want); got != 1 {
			t.Errorf("block %s stable=true = %v, want 1", block, got)
		}
	}

	// A changed system prompt flips only the system block, and is not a repeat.
	finish(promptInfo(promptSystemB))
	points = captured.collect(t)
	for _, block := range promptBlocks {
		wantTrue := 2.0
		wantFalse := 0.0
		if block == frugal.BlockSystem {
			wantTrue, wantFalse = 1, 1
		}
		gotTrue := sumWhere(points, frugal.MetricCachePrefixStable, map[string]any{frugal.AttrFrugalBlock: block, frugal.AttrFrugalStable: true})
		gotFalse := sumWhere(points, frugal.MetricCachePrefixStable, map[string]any{frugal.AttrFrugalBlock: block, frugal.AttrFrugalStable: false})
		if gotTrue != wantTrue || gotFalse != wantFalse {
			t.Errorf("block %s: stable true/false = %v/%v, want %v/%v", block, gotTrue, gotFalse, wantTrue, wantFalse)
		}
	}
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupFirstSeen}); got != 2 {
		t.Errorf("after changed prompt: first_seen = %v, want 2", got)
	}
	if got := onlyPoint(t, points, frugal.MetricFewShotCount).count; got != 3 {
		t.Errorf("few-shot count observations = %d, want 3", got)
	}
}

func TestPromptStatsStartAICallEnd(t *testing.T) {
	captured := promptEnv(t, nil)
	runPromptMatrix(t, captured, 0.2, func(info frugal.CallInfo) {
		frugal.StartAICall(info).End(
			frugal.WithResponseModel("resp-model"),
			frugal.WithInputTokens(10),
			frugal.WithOutputTokens(20),
		)
	})
}

func TestPromptStatsTrackAICallSuccess(t *testing.T) {
	captured := promptEnv(t, nil)
	runPromptMatrix(t, captured, 0.2, func(info frugal.CallInfo) {
		_, err := frugal.TrackAICall(info, func(report func(...frugal.UsageOption)) (string, error) {
			report(frugal.WithResponseModel("resp-model"), frugal.WithInputTokens(10), frugal.WithOutputTokens(20))
			return "ok", nil
		})
		if err != nil {
			t.Errorf("TrackAICall error = %v", err)
		}
	})
}

func TestPromptStatsSetUsageThenEnd(t *testing.T) {
	captured := promptEnv(t, nil)
	runPromptMatrix(t, captured, 0.2, func(info frugal.CallInfo) {
		call := frugal.StartAICall(info)
		call.SetUsage(frugal.WithResponseModel("resp-model"), frugal.WithInputTokens(10))
		call.End(frugal.WithOutputTokens(20))
	})
}

func TestPromptStatsInvokeAgent(t *testing.T) {
	captured := promptEnv(t, nil)
	// The agent ratio is the per-response mean: 20 / (100 * 2 turns).
	runPromptMatrix(t, captured, 0.1, func(info frugal.CallInfo) {
		info.Operation = frugal.OpInvokeAgent
		frugal.StartAICall(info).End(
			frugal.WithResponseModel("resp-model"),
			frugal.WithOutputTokens(20),
			frugal.WithAgentTurns(2),
		)
	})
	points := captured.collect(t)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricAgentTurns), map[string]any{
		frugal.AttrGenAIOperationName: frugal.OpInvokeAgent,
	})
	assertAttrs(t, onlyPoint(t, points, frugal.MetricFewShotCount), map[string]any{
		frugal.AttrGenAIOperationName: frugal.OpInvokeAgent,
	})
}

type promptBoom struct{}

func (promptBoom) Error() string { return "boom" }

func TestPromptStatsFailAndTrackAICallError(t *testing.T) {
	captured := promptEnv(t, nil)
	info := promptInfo(promptSystemA)

	// Three failures of one request from one site: first_seen, then two repeats.
	frugal.StartAICall(info).Fail(promptBoom{})
	frugal.StartAICall(info).Fail(promptBoom{},
		frugal.WithInputTokens(10), frugal.WithOutputTokens(20), frugal.WithResponseModel("resp-model"))
	_, err := frugal.TrackAICall(info, func(report func(...frugal.UsageOption)) (string, error) {
		report(frugal.WithInputTokens(10))
		return "", promptBoom{}
	})
	if err == nil {
		t.Fatal("TrackAICall error = nil, want the callback's error")
	}

	points := captured.collect(t)
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupFirstSeen}); got != 1 {
		t.Errorf("first_seen = %v, want 1", got)
	}
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupRepeatSeen}); got != 2 {
		t.Errorf("repeat_seen = %v, want 2", got)
	}
	for _, point := range byName(points, frugal.MetricDuplicateRequests) {
		assertNoAttr(t, point, frugal.AttrFrugalErrorType)
	}
	if got := sumWhere(points, frugal.MetricErrors, map[string]any{frugal.AttrFrugalErrorType: "promptBoom"}); got != 3 {
		t.Errorf("errors = %v, want 3", got)
	}
	if got := sumWhere(points, frugal.MetricCalls, map[string]any{
		frugal.AttrFrugalErrorType: "promptBoom", frugal.AttrFrugalHistoryBucket: "3-5",
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputNone,
	}); got != 3 {
		t.Errorf("labeled failed calls = %v, want 3", got)
	}
	// The depth is recorded on every failure, one series split by the response
	// model only the billed Fail reported.
	var depthObservations uint64
	for _, depth := range byName(points, frugal.MetricHistoryDepth) {
		depthObservations += depth.count
		assertNoAttr(t, depth, frugal.AttrFrugalErrorType)
	}
	if depthObservations != 3 {
		t.Errorf("history depth observations = %d, want 3", depthObservations)
	}
	// Billed usage on Fail does not change the rule: no analyzer metrics, and no
	// cap-utilization point.
	assertNoAnalyzerPoints(t, points)
	assertNoPoints(t, points, frugal.MetricOutputCapUtilization)
}

func TestPromptStatsTrackAICallPanic(t *testing.T) {
	captured := promptEnv(t, nil)
	info := promptInfo(promptSystemA)

	func() {
		defer func() {
			if recovered := recover(); recovered != "kaboom" {
				t.Errorf("recovered = %v, want the callback's panic value", recovered)
			}
		}()
		_, _ = frugal.TrackAICall(info, func(report func(...frugal.UsageOption)) (string, error) {
			panic("kaboom")
		})
	}()

	points := captured.collect(t)
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupFirstSeen}); got != 1 {
		t.Errorf("first_seen = %v, want 1", got)
	}
	for _, point := range byName(points, frugal.MetricDuplicateRequests) {
		assertNoAttr(t, point, frugal.AttrFrugalErrorType)
	}
	assertAttrs(t, onlyPoint(t, points, frugal.MetricErrors), map[string]any{frugal.AttrFrugalErrorType: "string"})
	if got := onlyPoint(t, points, frugal.MetricHistoryDepth).sum; got != 3 {
		t.Errorf("history depth = %v, want 3", got)
	}
	assertNoAnalyzerPoints(t, points)
}

func TestPromptStatsNoPayloadUnchanged(t *testing.T) {
	captured := promptEnv(t, nil)

	// MaxTokens alone creates no payload.
	frugal.StartAICall(frugal.CallInfo{Model: "gpt-x", MaxTokens: 100}).End(
		frugal.WithInputTokens(10), frugal.WithOutputTokens(20))
	frugal.StartAICall(frugal.CallInfo{Model: "gpt-x", MaxTokens: 100}).Fail(promptBoom{})

	points := captured.collect(t)
	var names []string
	for _, point := range points {
		if !slices.Contains(names, point.name) {
			names = append(names, point.name)
		}
	}
	slices.Sort(names)
	want := []string{
		frugal.MetricCalls, frugal.MetricErrors, frugal.MetricOperationDuration,
		frugal.MetricOutputCapUtilization, frugal.MetricTokenUsage,
	}
	slices.Sort(want)
	if !equalStrings(names, want) {
		t.Errorf("metric names = %v, want %v", names, want)
	}
	for _, point := range byName(points, frugal.MetricCalls) {
		assertNoAttr(t, point, frugal.AttrFrugalHistoryBucket)
		assertNoAttr(t, point, frugal.AttrFrugalStructuredOutputMode)
	}
	if got := onlyPoint(t, points, frugal.MetricOutputCapUtilization); got.attrs[frugal.AttrFrugalStructuredOutputMode] != frugal.StructuredOutputNone {
		t.Errorf("cap utilization mode = %v, want none", got.attrs[frugal.AttrFrugalStructuredOutputMode])
	}
}

func TestPromptStatsSampleRateZero(t *testing.T) {
	captured := promptEnv(t, map[string]string{"FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE": "0"})

	info := promptInfo(promptSystemA)
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))

	points := captured.collect(t)
	assertNoAnalyzerPoints(t, points)
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupFirstSeen}); got != 1 {
		t.Errorf("first_seen = %v, want 1", got)
	}
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupRepeatSeen}); got != 1 {
		t.Errorf("repeat_seen = %v, want 1", got)
	}
	if got := onlyPoint(t, points, frugal.MetricHistoryDepth).count; got != 2 {
		t.Errorf("history depth observations = %d, want 2", got)
	}
	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalHistoryBucket:        "3-5",
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputNone,
	})
}

func TestPromptStatsDuplicateDetectionOff(t *testing.T) {
	captured := promptEnv(t, map[string]string{"FRUGAL_DUPLICATE_REQUEST_DETECTION": "false"})

	info := promptInfo(promptSystemA)
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))
	frugal.StartAICall(info).Fail(promptBoom{})

	points := captured.collect(t)
	assertNoPoints(t, points, frugal.MetricDuplicateRequests)
	// Everything else is unaffected.
	if got := onlyPoint(t, points, frugal.MetricFewShotCount).count; got != 1 {
		t.Errorf("few-shot count observations = %d, want 1", got)
	}
	if got := onlyPoint(t, points, frugal.MetricHistoryDepth).count; got != 2 {
		t.Errorf("history depth observations = %d, want 2", got)
	}
	if frugal.SharedDuplicateFilterForTests(frugal.ProcessConfigForTests()) != nil {
		t.Error("a duplicate filter was built with detection off")
	}
}

func TestPromptStatsExplicitDeclarationsWin(t *testing.T) {
	captured := promptEnv(t, nil)
	tools := []any{map[string]any{"type": "function", "name": "lookup"}}

	// Declared MessageCount and StructuredOutputMode beat the derived values.
	declared := promptInfo(promptSystemA)
	declared.Tools = tools
	declared.MessageCount = 25
	declared.StructuredOutputMode = frugal.StructuredOutputJSONObject
	frugal.StartAICall(declared).End(frugal.WithOutputTokens(20))

	// Nothing declared: the tools array derives the mode, Messages the depth.
	derivedTools := promptInfo(promptSystemA)
	derivedTools.Tools = tools
	frugal.StartAICall(derivedTools).End(frugal.WithOutputTokens(20))

	// Derived from the response format's type.
	derivedSchema := promptInfo(promptSystemA)
	derivedSchema.ResponseFormat = map[string]any{"type": "json_schema"}
	frugal.StartAICall(derivedSchema).End(frugal.WithOutputTokens(20))

	points := captured.collect(t)
	for _, want := range []map[string]any{
		{frugal.AttrFrugalHistoryBucket: "21-50", frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputJSONObject},
		{frugal.AttrFrugalHistoryBucket: "3-5", frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputTools},
		{frugal.AttrFrugalHistoryBucket: "3-5", frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputJSONSchema},
	} {
		if got := sumWhere(points, frugal.MetricCalls, want); got != 1 {
			t.Errorf("calls with %v = %v, want 1", want, got)
		}
		modeOnly := map[string]any{frugal.AttrFrugalStructuredOutputMode: want[frugal.AttrFrugalStructuredOutputMode]}
		if got := byName(points, frugal.MetricOutputCapUtilization); sumWhere(points, frugal.MetricOutputCapUtilization, modeOnly) == 0 {
			t.Errorf("no cap utilization point with mode %v among %+v", modeOnly, got)
		}
	}
	if got := sumWhere(points, frugal.MetricHistoryDepth, map[string]any{}); got != 25+3+3 {
		t.Errorf("history depth sum = %v, want 31", got)
	}
}

// Unencodable prompt values.
type unencodable struct{}

func (unencodable) MarshalJSON() ([]byte, error) { return nil, errors.New("not encodable") }

type panickingEncoder struct{}

func (panickingEncoder) MarshalJSON() ([]byte, error) { panic("encoder exploded") }

func TestPromptStatsBadPayloadIsolated(t *testing.T) {
	captured := promptEnv(t, nil)
	logs := record(t)

	for _, messages := range []any{unencodable{}, panickingEncoder{}} {
		call := frugal.StartAICall(frugal.CallInfo{Model: "gpt-x", MaxTokens: 100, Messages: messages})
		call.End(frugal.WithInputTokens(10), frugal.WithOutputTokens(20))
	}

	points := captured.collect(t)
	// Core metrics are unaffected.
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 2 {
		t.Errorf("calls = %v, want 2", got)
	}
	if got := onlyPoint(t, points, frugal.MetricOperationDuration).count; got != 2 {
		t.Errorf("duration observations = %d, want 2", got)
	}
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 20 {
		t.Errorf("input tokens = %v, want 20", got)
	}
	// One call_shape point per bad call, and never setup_failed.
	if got := sumWhere(points, frugal.MetricInternalErrors, map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageCallShape,
		frugal.AttrFrugalInternalErrorType:  "UnencodablePrompt",
	}); got != 2 {
		t.Errorf("call_shape UnencodablePrompt internal errors = %v, want 2", got)
	}
	if got := sumWhere(points, frugal.MetricInternalErrors, map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageSetupFailed,
	}); got != 0 {
		t.Errorf("setup_failed internal errors = %v, want 0", got)
	}
	if got := len(logs.containing("call-shape label derivation failed")); got != 1 {
		t.Errorf("call_shape warnings = %d, want exactly 1 (warn-once)", got)
	}
	assertNoPoints(t, points, frugal.MetricFewShotCount)
	// A degraded call has no duplicate signature, so it never counts as a repeat.
	assertNoPoints(t, points, frugal.MetricDuplicateRequests)
	degraded := frugal.PrepareCallForTests(testConfig(), frugal.CallInfo{
		Messages: []frugal.Message{{Role: "user", Content: "hi"}}, Tools: unencodable{},
	})
	if degraded.HasPayload || degraded.Signature != "" {
		t.Errorf("degraded call: HasPayload = %v, Signature = %q, want false and empty", degraded.HasPayload, degraded.Signature)
	}
}

func TestPromptStatsDuplicateDetectionStageFailure(t *testing.T) {
	captured := promptEnv(t, map[string]string{"FRUGAL_CUSTOM_LABEL": "support"})
	logs := record(t)
	frugal.InstallUnallocatableDuplicateFilterForTests()

	info := promptInfo(promptSystemA)
	info.CustomLabel = "support"
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))

	points := captured.collect(t)
	if got := sumWhere(points, frugal.MetricInternalErrors, map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageDuplicateDetection,
		frugal.AttrFrugalCustomLabel:        "support",
	}); got != 1 {
		t.Errorf("duplicate_detection internal errors = %v, want 1 (the filter latches off)", got)
	}
	if got := len(logs.containing("duplicate detection failed")); got != 1 {
		t.Errorf("duplicate_detection warnings = %d, want exactly 1 (warn-once)", got)
	}
	assertNoPoints(t, points, frugal.MetricDuplicateRequests)
}

func TestPromptStatsComponentFanOut(t *testing.T) {
	captured := promptEnv(t, map[string]string{"FRUGAL_COMPONENTS": "ai-handler,reco"})

	info := promptInfo(promptSystemA)
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))

	points := captured.collect(t)
	for _, name := range append([]string{frugal.MetricDuplicateRequests}, analyzerMetrics...) {
		seen := map[string]bool{}
		for _, component := range componentsOf(byName(points, name)) {
			seen[component] = true
		}
		for _, component := range []string{"", "ai-handler", "reco"} {
			if !seen[component] {
				t.Errorf("%s: no series for component %q (have %v)", name, component, seen)
			}
		}
		if len(seen) != 3 {
			t.Errorf("%s: components = %v, want exactly the base series and two components", name, seen)
		}
	}
}

func TestPromptStatsCustomLabelAndBatched(t *testing.T) {
	captured := promptEnv(t, map[string]string{"FRUGAL_CUSTOM_LABEL": "support,search"})

	info := promptInfo(promptSystemA)
	info.CustomLabel = "support"
	info.Batched = true
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))
	frugal.StartAICall(info).End(frugal.WithOutputTokens(20))
	frugal.StartAICall(info).Fail(promptBoom{})

	points := captured.collect(t)
	for _, name := range append([]string{frugal.MetricDuplicateRequests, frugal.MetricHistoryDepth}, analyzerMetrics...) {
		matching := byName(points, name)
		if len(matching) == 0 {
			t.Errorf("no %s points recorded", name)
		}
		for _, point := range matching {
			assertAttrs(t, point, map[string]any{
				frugal.AttrFrugalCustomLabel: "support",
				frugal.AttrFrugalBatched:     true,
			})
		}
	}
}

// promptHammer is a named function so every goroutine shares one call site.
func promptHammer() {
	frugal.StartAICall(promptInfo(promptSystemA)).End(frugal.WithOutputTokens(20))
}

func TestPromptStatsConcurrent(t *testing.T) {
	captured := promptEnv(t, nil)

	const goroutines, callsEach = 16, 25
	const total = goroutines * callsEach

	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range callsEach {
				promptHammer()
			}
		}()
	}
	wg.Wait()

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != total {
		t.Errorf("calls = %v, want %d", got, total)
	}
	// The filter and the LRU are serialized, so exactly one call is first_seen
	// and every other call compares against exactly one predecessor.
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupFirstSeen}); got != 1 {
		t.Errorf("first_seen = %v, want 1", got)
	}
	if got := sumWhere(points, frugal.MetricDuplicateRequests, map[string]any{frugal.AttrFrugalDupState: frugal.DupRepeatSeen}); got != total-1 {
		t.Errorf("repeat_seen = %v, want %d", got, total-1)
	}
	if got := onlyPoint(t, points, frugal.MetricFewShotCount).count; got != total {
		t.Errorf("few-shot count observations = %d, want %d", got, total)
	}
	if got := sumWhere(points, frugal.MetricCachePrefixStable, map[string]any{frugal.AttrFrugalStable: true}); got != 4*(total-1) {
		t.Errorf("stable=true = %v, want %d", got, 4*(total-1))
	}
	if got := sumWhere(points, frugal.MetricCachePrefixStable, map[string]any{frugal.AttrFrugalStable: false}); got != 0 {
		t.Errorf("stable=false = %v, want 0", got)
	}
}

func TestPromptStatsUnsampledKeepsNoSnapshot(t *testing.T) {
	resetState(t)
	info := promptInfo(promptSystemA)

	unsampled := testConfig()
	unsampled.PromptAnalysisSampleRate = 0
	kept := frugal.PrepareCallForTests(unsampled, info)
	if !kept.HasPayload || kept.Sampled {
		t.Fatalf("unsampled call: HasPayload = %v, Sampled = %v, want true and false", kept.HasPayload, kept.Sampled)
	}
	if kept.SnapshotKept {
		t.Error("an unsampled call kept the full payload snapshot")
	}
	if kept.RawInputKept {
		t.Error("an unsampled call kept the raw prompt input")
	}
	if kept.Signature == "" || !kept.HasDepth || kept.Depth != 3 || kept.Mode != frugal.StructuredOutputNone {
		t.Errorf("unsampled call dropped its small derived values: %+v", kept)
	}

	sampled := testConfig()
	sampled.PromptAnalysisSampleRate = 1
	kept = frugal.PrepareCallForTests(sampled, info)
	if !kept.Sampled || !kept.SnapshotKept || kept.RawInputKept {
		t.Errorf("sampled call: %+v, want a kept snapshot and no raw input", kept)
	}

	// Signature rules: off with detection off or without a messages array, and no
	// payload at all for MaxTokens alone.
	off := testConfig()
	off.DuplicateDetection = false
	if got := frugal.PrepareCallForTests(off, info).Signature; got != "" {
		t.Errorf("signature with detection off = %q, want empty", got)
	}
	if got := frugal.PrepareCallForTests(testConfig(), frugal.CallInfo{SystemPrompt: "s"}).Signature; got != "" {
		t.Errorf("signature without messages = %q, want empty", got)
	}
	if frugal.PrepareCallForTests(testConfig(), frugal.CallInfo{MaxTokens: 5}).HasPayload {
		t.Error("MaxTokens alone created a payload")
	}
	if frugal.PrepareCallForTests(testConfig(), frugal.CallInfo{PreviousResponseID: "r"}).HasPayload {
		t.Error("PreviousResponseID alone created a payload")
	}
	// CallInfo.PreviousResponseID reaches the signature.
	plain := frugal.PrepareCallForTests(testConfig(), info).Signature
	withID := info
	withID.PreviousResponseID = "resp_1"
	first := frugal.PrepareCallForTests(testConfig(), withID).Signature
	withID.PreviousResponseID = "resp_2"
	second := frugal.PrepareCallForTests(testConfig(), withID).Signature
	if first == "" || first == plain || first == second {
		t.Errorf("PreviousResponseID signatures: none %q, resp_1 %q, resp_2 %q, want three distinct", plain, first, second)
	}
	var nilMessages []frugal.Message
	if frugal.PrepareCallForTests(testConfig(), frugal.CallInfo{Messages: nilMessages}).HasPayload {
		t.Error("a typed nil Messages created a payload")
	}
}
