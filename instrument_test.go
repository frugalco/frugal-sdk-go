package frugal_test

// Emission-layer behavior driven through the public API: the output-cap
// utilization histogram, the structured-output-mode label, and the one-shot
// cardinality-cap report.

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// instrumentEnv is trackEnv with an explicit call-site budget, so the
// cardinality-cap cases can drive the cap without touching the other tests.
func instrumentEnv(t *testing.T, maxCallSites string) *capture {
	t.Helper()
	clearEnv(t)
	resetState(t)

	t.Setenv("FRUGAL_CUSTOMER_ID", "test-customer")
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	t.Setenv("FRUGAL_MAX_CALL_SITES", maxCallSites)

	captured, _ := newCapture(t, mustLoad(t))
	return captured
}

func TestInstrumentOutputCapUtilizationRatio(t *testing.T) {
	captured := instrumentEnv(t, "0")

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 400}).End(frugal.WithOutputTokens(100))

	point := onlyPoint(t, captured.collect(t), frugal.MetricOutputCapUtilization)
	if point.sum != 0.25 {
		t.Errorf("utilization = %v, want 0.25", point.sum)
	}
	assertAttrs(t, point, map[string]any{
		frugal.AttrFrugalStructuredOutputMode: frugal.StructuredOutputNone,
	})
}

// TestInstrumentOutputCapUtilizationClampsAtOne covers a provider that overruns
// the declared cap: it is reported as fully saturated rather than as an outlier
// above 1.
func TestInstrumentOutputCapUtilizationClampsAtOne(t *testing.T) {
	captured := instrumentEnv(t, "0")

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 100}).End(frugal.WithOutputTokens(250))

	if got := onlyPoint(t, captured.collect(t), frugal.MetricOutputCapUtilization).sum; got != 1 {
		t.Errorf("utilization = %v, want 1 (clamped)", got)
	}
}

// TestInstrumentOutputCapUtilizationNeedsBothHalves checks the guard: the ratio
// needs a declared cap AND reported output tokens, and neither alone will do.
func TestInstrumentOutputCapUtilizationNeedsBothHalves(t *testing.T) {
	cases := []struct {
		name string
		info frugal.CallInfo
		opts []frugal.UsageOption
	}{
		{
			name: "no max tokens declared",
			info: frugal.CallInfo{},
			opts: []frugal.UsageOption{frugal.WithOutputTokens(10)},
		},
		{
			name: "output tokens never reported",
			info: frugal.CallInfo{MaxTokens: 100},
			opts: []frugal.UsageOption{frugal.WithInputTokens(10)},
		},
		{
			name: "negative max tokens",
			info: frugal.CallInfo{MaxTokens: -5},
			opts: []frugal.UsageOption{frugal.WithOutputTokens(10)},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			captured := instrumentEnv(t, "0")
			frugal.StartAICall(testCase.info).End(testCase.opts...)
			assertNoPoints(t, captured.collect(t), frugal.MetricOutputCapUtilization)
		})
	}
}

// TestInstrumentZeroOutputStillReportsUtilization is the set-versus-unset rule
// applied to the ratio: a reported zero is a real 0% utilization measurement.
func TestInstrumentZeroOutputStillReportsUtilization(t *testing.T) {
	captured := instrumentEnv(t, "0")

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 100}).End(frugal.WithOutputTokens(0))

	point := onlyPoint(t, captured.collect(t), frugal.MetricOutputCapUtilization)
	if point.sum != 0 || point.count != 1 {
		t.Errorf("utilization point = (sum %v, count %d), want (0, 1)", point.sum, point.count)
	}
}

// TestInstrumentStructuredOutputModeCoercion locks the label's cardinality at
// the four accepted values.
func TestInstrumentStructuredOutputModeCoercion(t *testing.T) {
	cases := []struct {
		name     string
		declared string
		want     string
	}{
		{name: "empty defaults to none", declared: "", want: frugal.StructuredOutputNone},
		{name: "none", declared: frugal.StructuredOutputNone, want: frugal.StructuredOutputNone},
		{name: "json object", declared: frugal.StructuredOutputJSONObject, want: frugal.StructuredOutputJSONObject},
		{name: "json schema", declared: frugal.StructuredOutputJSONSchema, want: frugal.StructuredOutputJSONSchema},
		{name: "tools", declared: frugal.StructuredOutputTools, want: frugal.StructuredOutputTools},
		{name: "unknown coerces to none", declared: "grammar", want: frugal.StructuredOutputNone},
		{name: "wrong case coerces to none", declared: "JSON_SCHEMA", want: frugal.StructuredOutputNone},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			captured := instrumentEnv(t, "0")

			frugal.StartAICall(frugal.CallInfo{
				MaxTokens:            100,
				StructuredOutputMode: testCase.declared,
			}).End(frugal.WithOutputTokens(50))

			assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricOutputCapUtilization),
				map[string]any{frugal.AttrFrugalStructuredOutputMode: testCase.want})
		})
	}
}

// TestInstrumentAttrsWithNeverMutatesTheBase locks the one guarantee that keeps
// a chain of emissions from corrupting each other.
//
// metric.WithAttributes hands its slice to attribute.NewSet, which sorts and
// de-duplicates IN PLACE. So if attrsWith ever returned a slice aliasing the
// base — which a plain append does whenever the base has spare capacity — the
// recording of one point would reorder the base array, and the next point built
// from that base would silently lose an attribute or inherit a stray one.
//
// The failure is invisible today only because gen_ai.token.type happens to sort
// last, so it lands outside the base's length. Nothing guarantees that for the
// next attribute anyone adds, which is exactly why the copy is unconditional
// and why this test asserts the mechanism rather than one emission's output.
func TestInstrumentAttrsWithNeverMutatesTheBase(t *testing.T) {
	// Deliberate spare capacity: this is the shape a plain append would alias.
	base := make([]attribute.KeyValue, 0, 8)
	base = append(base,
		attribute.String("zzz.last", "z"),
		attribute.String("aaa.first", "a"),
	)
	snapshot := append([]attribute.KeyValue(nil), base...)

	first := frugal.AttrsWith(base, attribute.String("mmm.middle", "m"))
	second := frugal.AttrsWith(base)

	// Recording sorts in place; simulate it directly so the test does not
	// depend on any particular instrument doing the sorting.
	attribute.NewSet(first...)

	if len(base) != len(snapshot) {
		t.Fatalf("base length = %d, want %d", len(base), len(snapshot))
	}
	for i := range base {
		if base[i] != snapshot[i] {
			t.Errorf("base[%d] = %v, want %v (attrsWith aliased the base)", i, base[i], snapshot[i])
		}
	}
	for i := range second {
		if second[i] != snapshot[i] {
			t.Errorf("second copy[%d] = %v, want %v", i, second[i], snapshot[i])
		}
	}
	if len(first) != len(base)+1 {
		t.Errorf("extended copy length = %d, want %d", len(first), len(base)+1)
	}
}

// capSiteOne, capSiteTwo, and capSiteThree are distinct named functions so each
// is a distinct (file, function) call site, which is what the cardinality cap
// counts.
func capSiteOne() { frugal.StartAICall(frugal.CallInfo{}).End() }
func capSiteTwo() { frugal.StartAICall(frugal.CallInfo{}).End() }

func capSiteThree() { frugal.StartAICall(frugal.CallInfo{}).End() }

// TestInstrumentCapHitEmitsWarnOnceAndInternalError covers the one-shot cap
// report end to end: caller.go arms the event, startCall consumes it, and
// exactly one diagnostic and one internal_errors point come out no matter how
// many further call sites overflow.
func TestInstrumentCapHitEmitsWarnOnceAndInternalError(t *testing.T) {
	captured := instrumentEnv(t, "1")
	logs := record(t)

	capSiteOne()
	capSiteTwo()
	capSiteThree()

	points := captured.collect(t)

	internal := onlyPoint(t, points, frugal.MetricInternalErrors)
	if internal.sum != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricInternalErrors, internal.sum)
	}
	assertAttrs(t, internal, map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageCardinalityCapHit,
		frugal.AttrFrugalProjectID:          "test-project",
		frugal.AttrFrugalCustomerID:         "test-customer",
	})
	// The cap is a configuration condition, not a typed failure.
	assertNoAttr(t, internal, frugal.AttrFrugalInternalErrorType)

	warnings := logs.containing("cardinality cap hit")
	if len(warnings) != 1 {
		t.Fatalf("cap diagnostics = %v, want exactly 1", warnings)
	}
	if warnings[0] != frugal.CapHitMessage {
		t.Errorf("cap diagnostic = %q, want %q", warnings[0], frugal.CapHitMessage)
	}

	// The two overflowing sites share one degraded series: the file survives
	// because it already had a registered site, the function does not.
	overflow := 0
	for _, point := range byName(points, frugal.MetricCalls) {
		if point.attrs[frugal.AttrFrugalCallerFunction] == frugal.CallerOverflow {
			overflow++
			if got := point.sum; got != 2 {
				t.Errorf("overflow series sum = %v, want 2", got)
			}
			assertAttrs(t, point, map[string]any{
				frugal.AttrFrugalCallerFile: "instrument_test.go",
			})
		}
	}
	if overflow != 1 {
		t.Errorf("overflow series = %d, want 1", overflow)
	}
}
