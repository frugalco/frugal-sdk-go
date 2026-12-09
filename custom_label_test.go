package frugal_test

// frugal.custom_label: the FRUGAL_CUSTOM_LABEL allowlist parse, the emit-time
// coercion to "other", and the stamping contract: every metric of the call
// except the frugal.gen_ai.internal_errors setup_failed / emission points.

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// labelTrackEnv is trackEnv with a FRUGAL_CUSTOM_LABEL allowlist and an
// explicit call-site budget.
func labelTrackEnv(t *testing.T, labels, maxCallSites string) *capture {
	t.Helper()
	clearEnv(t)
	resetState(t)

	t.Setenv("FRUGAL_CUSTOMER_ID", "test-customer")
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	t.Setenv("FRUGAL_MAX_CALL_SITES", maxCallSites)
	t.Setenv("FRUGAL_CUSTOM_LABEL", labels)

	captured, _ := newCapture(t, mustLoad(t))
	return captured
}

// numberedLabels returns "l1,l2,...,ln".
func numberedLabels(n int) []string {
	out := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, "l"+strconv.Itoa(i))
	}
	return out
}

func TestCustomLabelConfigParsing(t *testing.T) {
	twenty := numberedLabels(20)
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{name: "unset", raw: "", want: nil},
		{name: "blank", raw: "  ,  ", want: nil},
		{name: "trims drops empties and dedupes in order", raw: " billing, search ,,billing", want: []string{"billing", "search"}},
		{name: "exactly twenty", raw: strings.Join(twenty, ","), want: twenty},
		{name: "twenty plus trailing comma", raw: strings.Join(twenty, ",") + ",", want: twenty},
		{name: "twenty one keeps the first twenty", raw: strings.Join(numberedLabels(21), ","), want: twenty},
		// The slice is over RAW positions: 19 empty entries push "b" to the
		// 21st slot, so it is dropped even though only two labels are non-empty.
		{name: "first twenty raw entries", raw: strings.Repeat(",", 19) + "a,b", want: []string{"a"}},
		{name: "duplicates still use raw slots", raw: strings.Repeat("a,", 20) + "b", want: []string{"a"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			setupEnv(t)
			t.Setenv("FRUGAL_CUSTOM_LABEL", testCase.raw)

			if got := mustLoad(t).CustomLabels; !equalStrings(got, testCase.want) {
				t.Errorf("CustomLabels = %v, want %v", got, testCase.want)
			}
		})
	}
	if frugal.MaxCustomLabels != 20 {
		t.Errorf("MaxCustomLabels = %d, want 20", frugal.MaxCustomLabels)
	}
}

func TestCustomLabelTruncationWarnsOnlyOnARealDrop(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantDropped int
	}{
		{name: "exactly twenty", raw: strings.Join(numberedLabels(20), ",")},
		{name: "twenty plus trailing comma", raw: strings.Join(numberedLabels(20), ",") + ","},
		{name: "twenty plus blank tail", raw: strings.Join(numberedLabels(20), ",") + ",  ,"},
		{name: "twenty one", raw: strings.Join(numberedLabels(21), ","), wantDropped: 1},
		{name: "two dropped among blanks", raw: strings.Join(numberedLabels(22), ",") + ", ,", wantDropped: 2},
		{name: "non-empty entry pushed past twenty", raw: strings.Repeat(",", 20) + "late", wantDropped: 1},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			setupEnv(t)
			logs := record(t)
			t.Setenv("FRUGAL_CUSTOM_LABEL", testCase.raw)

			for range 3 {
				mustLoad(t)
			}

			warnings := logs.containing("non-empty entries past the first")
			if testCase.wantDropped == 0 {
				if len(warnings) != 0 {
					t.Errorf("truncation warnings = %v, want none", warnings)
				}
				return
			}
			if len(warnings) != 1 {
				t.Fatalf("truncation warnings = %v, want exactly 1 across 3 loads", warnings)
			}
			want := "FRUGAL_CUSTOM_LABEL has " + strconv.Itoa(testCase.wantDropped) +
				" non-empty entries past the first 20; they are ignored and values matching them " +
				`are coerced to "other".`
			if warnings[0] != want {
				t.Errorf("truncation warning = %q, want %q", warnings[0], want)
			}
		})
	}
}

func TestCustomLabelReservedOtherIsDroppedWithOneWarning(t *testing.T) {
	setupEnv(t)
	logs := record(t)
	t.Setenv("FRUGAL_CUSTOM_LABEL", "billing, other ,search")

	for range 3 {
		if got := mustLoad(t).CustomLabels; !equalStrings(got, []string{"billing", "search"}) {
			t.Errorf("CustomLabels = %v, want [billing search]", got)
		}
	}

	warnings := logs.containing("reserved value")
	if len(warnings) != 1 {
		t.Fatalf("reserved warnings = %v, want exactly 1", warnings)
	}
	want := `FRUGAL_CUSTOM_LABEL contains the reserved value "other" (the coercion sentinel); ` +
		"it is ignored — rename that label to keep it distinguishable from coerced values."
	if warnings[0] != want {
		t.Errorf("reserved warning = %q, want %q", warnings[0], want)
	}
}

func TestCustomLabelAllowlistedIsOnEveryPoint(t *testing.T) {
	captured := labelTrackEnv(t, "billing,search", "0")

	frugal.StartAICall(frugal.CallInfo{
		Operation:   frugal.OpInvokeAgent,
		MaxTokens:   100,
		CustomLabel: " billing ",
	}).End(
		frugal.WithResponseModel("m-2026"),
		frugal.WithInputTokens(1),
		frugal.WithOutputTokens(2),
		frugal.WithCacheReadTokens(3),
		frugal.WithCacheWriteTokens(4),
		frugal.WithReasoningTokens(5),
		frugal.WithAgentTurns(6),
	)
	frugal.StartAICall(frugal.CallInfo{CustomLabel: "billing"}).Fail(boom{detail: "x"})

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
	for _, point := range points {
		if got := point.attrs[frugal.AttrFrugalCustomLabel]; got != "billing" {
			t.Errorf("%s: %s = %v, want billing (attrs %+v)", point.name, frugal.AttrFrugalCustomLabel, got, point.attrs)
		}
	}
}

func TestCustomLabelOffAllowlistIsCoercedToOtherWithOneWarning(t *testing.T) {
	captured := labelTrackEnv(t, "billing", "0")
	logs := record(t)

	for range 3 {
		frugal.StartAICall(frugal.CallInfo{CustomLabel: "marketing"}).End(frugal.WithInputTokens(1))
	}

	points := captured.collect(t)
	for _, point := range points {
		if got := point.attrs[frugal.AttrFrugalCustomLabel]; got != frugal.CustomLabelOther {
			t.Errorf("%s: %s = %v, want %q", point.name, frugal.AttrFrugalCustomLabel, got, frugal.CustomLabelOther)
		}
	}
	warnings := logs.containing(`CustomLabel "marketing"`)
	if len(warnings) != 1 {
		t.Fatalf("coercion warnings = %v, want exactly 1 across 3 calls", warnings)
	}
	want := `CustomLabel "marketing" is not in the FRUGAL_CUSTOM_LABEL allowlist — coerced to "other". ` +
		"Add it to the env var (first 20 entries are honored) to attribute it."
	if warnings[0] != want {
		t.Errorf("coercion warning = %q, want %q", warnings[0], want)
	}
}

func TestCustomLabelWithoutAllowlistIsAlwaysOther(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{CustomLabel: "billing"}).End()
	frugal.StartAICall(frugal.CallInfo{CustomLabel: "   "}).End()

	for _, point := range byName(captured.collect(t), frugal.MetricCalls) {
		if got := point.attrs[frugal.AttrFrugalCustomLabel]; got != frugal.CustomLabelOther {
			t.Errorf("%s = %v, want %q", frugal.AttrFrugalCustomLabel, got, frugal.CustomLabelOther)
		}
	}
}

func TestCustomLabelLiteralOtherIsAccepted(t *testing.T) {
	captured := labelTrackEnv(t, "billing", "0")
	logs := record(t)

	frugal.StartAICall(frugal.CallInfo{CustomLabel: frugal.CustomLabelOther}).End()

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalCustomLabel: frugal.CustomLabelOther,
	})
	// "other" is not allowlisted, so it goes through the ordinary coercion
	// path (and its warning); the value on the wire is the same either way.
	if got := logs.containing(`CustomLabel "other"`); len(got) != 1 {
		t.Errorf("warnings = %v, want exactly 1", got)
	}
}

func TestCustomLabelEmptyIsAbsentAndSilent(t *testing.T) {
	captured := labelTrackEnv(t, "billing", "0")
	logs := record(t)

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 10}).End(frugal.WithInputTokens(1), frugal.WithOutputTokens(1))
	frugal.StartAICall(frugal.CallInfo{}).Fail(boom{detail: "x"})

	points := captured.collect(t)
	if len(points) == 0 {
		t.Fatal("no points recorded")
	}
	for _, point := range points {
		assertNoAttr(t, point, frugal.AttrFrugalCustomLabel)
	}
	if got := logs.containing("CustomLabel"); len(got) != 0 {
		t.Errorf("warnings = %v, want none", got)
	}
}

// Two distinct call sites, so a budget of one makes the second cross the cap.
func labelCapSiteOne() { frugal.StartAICall(frugal.CallInfo{CustomLabel: "billing"}).End() }
func labelCapSiteTwo() { frugal.StartAICall(frugal.CallInfo{CustomLabel: "billing"}).End() }

func TestCustomLabelIsOnTheCapHitInternalError(t *testing.T) {
	captured := labelTrackEnv(t, "billing", "1")

	labelCapSiteOne()
	labelCapSiteTwo()

	internal := onlyPoint(t, captured.collect(t), frugal.MetricInternalErrors)
	assertAttrs(t, internal, map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageCardinalityCapHit,
		frugal.AttrFrugalCustomLabel:        "billing",
		frugal.AttrFrugalProjectID:          "test-project",
	})
}

func TestCustomLabelIsAbsentOnSetupFailedInternalError(t *testing.T) {
	captured := labelTrackEnv(t, "billing", "0")

	frugal.SetSetupFailureHookForTests(func() error { return errors.New("setup exploded") })
	t.Cleanup(func() { frugal.SetSetupFailureHookForTests(nil) })

	frugal.StartAICall(frugal.CallInfo{CustomLabel: "billing"}).End()

	internal := onlyPoint(t, captured.collect(t), frugal.MetricInternalErrors)
	assertAttrs(t, internal, map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageSetupFailed,
	})
	assertNoAttr(t, internal, frugal.AttrFrugalCustomLabel)
}

// Custom-label warnings have their own warn-once budget: a flood of distinct
// unlisted labels must not use up the provider/operation budget.
func TestCustomLabelWarningsDoNotStarveProviderWarnings(t *testing.T) {
	captured := labelTrackEnv(t, "billing", "0")
	logs := record(t)

	for i := 0; i < 40; i++ {
		frugal.StartAICall(frugal.CallInfo{CustomLabel: "unlisted" + strconv.Itoa(i)}).End()
	}
	captured.collect(t)

	if got := frugal.NormalizeProvider("amazon-bedrock", nil); got.System != frugal.ProviderCustom {
		t.Errorf("provider = %+v, want the custom sentinel", got)
	}
	if got := logs.containing(`unknown gen_ai provider "amazon-bedrock"`); len(got) != 1 {
		t.Errorf("provider typo warnings = %v, want exactly 1 individual warning", got)
	}
	if got := logs.containing("distinct invalid provider/operation values seen"); len(got) != 0 {
		t.Errorf("provider/operation cap notices = %v, want none", got)
	}

	const wantNotice = `frugal-metrics: 32+ distinct unlisted custom_label values seen; ` +
		`further values are coerced to "other" without an individual warning.`
	notices := logs.containing("distinct unlisted custom_label values seen")
	if len(notices) != 1 || notices[0] != wantNotice {
		t.Errorf("custom_label cap notices = %q, want exactly [%q]", notices, wantNotice)
	}
	if got := logs.containing(`CustomLabel "unlisted`); len(got) != 32 {
		t.Errorf("individual custom_label warnings = %d, want 32", len(got))
	}
}
