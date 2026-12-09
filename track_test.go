package frugal_test

// The public-API behavior matrix: the union of the Node and Python suites'
// track tests, plus the Go-specific cases (nil handles, panic re-raise, the
// error-type derivation rule, and a concurrency hammer).

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// trackEnv installs the canonical track-test environment: a loadable
// configuration rooted at the real repo (so caller attribution resolves to this
// test file), an uncapped call-site budget, and instruments over a ManualReader.
func trackEnv(t *testing.T) *capture {
	t.Helper()
	clearEnv(t)
	resetState(t)

	t.Setenv("FRUGAL_CUSTOMER_ID", "test-customer")
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	// Unlimited: the cardinality cap has its own tests, and leaving it at the
	// default would let one test's call sites influence another's.
	t.Setenv("FRUGAL_MAX_CALL_SITES", "0")

	captured, _ := newCapture(t, mustLoad(t))
	return captured
}

// boom is a customer-defined error type, the Go analogue of the sibling suites'
// `class Boom(RuntimeError)`.
type boom struct{ detail string }

func (b boom) Error() string { return "boom: " + b.detail }

func TestTrackSuccessEmitsFullMetricSet(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{
		Provider: frugal.ProviderAnthropic,
		Model:    "claude-x",
	})
	call.End(
		frugal.WithResponseModel("claude-x-20260101"),
		frugal.WithInputTokens(10),
		frugal.WithOutputTokens(5),
		frugal.WithCacheReadTokens(7),
		frugal.WithCacheWriteTokens(3),
		frugal.WithReasoningTokens(11),
	)

	points := captured.collect(t)

	calls := onlyPoint(t, points, frugal.MetricCalls)
	if calls.sum != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, calls.sum)
	}
	assertAttrs(t, calls, map[string]any{
		frugal.AttrGenAISystem:          frugal.ProviderAnthropic,
		frugal.AttrGenAIProviderName:    frugal.ProviderAnthropic,
		frugal.AttrGenAIOperationName:   frugal.OpChat,
		frugal.AttrGenAIRequestModel:    "claude-x",
		frugal.AttrGenAIResponseModel:   "claude-x-20260101",
		frugal.AttrFrugalProjectID:      "test-project",
		frugal.AttrFrugalCustomerID:     "test-customer",
		frugal.AttrFrugalBatched:        false,
		frugal.AttrFrugalCallerFile:     "track_test.go",
		frugal.AttrFrugalCallerFunction: callerFunction(t),
	})

	duration := onlyPoint(t, points, frugal.MetricOperationDuration)
	if duration.count != 1 {
		t.Errorf("%s count = %d, want 1", frugal.MetricOperationDuration, duration.count)
	}

	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 10 {
		t.Errorf("input token sum = %v, want 10", got)
	}
	if got := tokenPoint(t, points, frugal.TokenOutput).sum; got != 5 {
		t.Errorf("output token sum = %v, want 5", got)
	}
	if got := onlyPoint(t, points, frugal.MetricCacheReadTokens).sum; got != 7 {
		t.Errorf("cache read sum = %v, want 7", got)
	}
	if got := onlyPoint(t, points, frugal.MetricCacheWriteTokens).sum; got != 3 {
		t.Errorf("cache write sum = %v, want 3", got)
	}
	if got := onlyPoint(t, points, frugal.MetricReasoningTokens).sum; got != 11 {
		t.Errorf("reasoning sum = %v, want 11", got)
	}

	// The base attributes must survive intact on the LAST point emitted, not
	// just the first: a full set on one point proves nothing about the point
	// after it. TestInstrumentAttrsWithNeverMutatesTheBase covers the specific
	// mechanism that could break this.
	for _, point := range []capturedPoint{
		tokenPoint(t, points, frugal.TokenOutput),
		onlyPoint(t, points, frugal.MetricReasoningTokens),
	} {
		assertAttrs(t, point, map[string]any{
			frugal.AttrGenAISystem:          frugal.ProviderAnthropic,
			frugal.AttrGenAIProviderName:    frugal.ProviderAnthropic,
			frugal.AttrGenAIOperationName:   frugal.OpChat,
			frugal.AttrGenAIRequestModel:    "claude-x",
			frugal.AttrGenAIResponseModel:   "claude-x-20260101",
			frugal.AttrFrugalProjectID:      "test-project",
			frugal.AttrFrugalCustomerID:     "test-customer",
			frugal.AttrFrugalBatched:        false,
			frugal.AttrFrugalCallerFile:     "track_test.go",
			frugal.AttrFrugalCallerFunction: callerFunction(t),
		})
	}
	assertNoAttr(t, onlyPoint(t, points, frugal.MetricReasoningTokens), frugal.AttrGenAITokenType)

	assertNoPoints(t, points, frugal.MetricErrors)
	// No MaxTokens was declared, so there is no cap to report utilization of.
	assertNoPoints(t, points, frugal.MetricOutputCapUtilization)
}

func TestTrackDefaultsForZeroCallInfo(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(frugal.WithInputTokens(1))

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrGenAISystem:        frugal.ProviderCustom,
		frugal.AttrGenAIProviderName:  frugal.ProviderCustom,
		frugal.AttrGenAIOperationName: frugal.OpChat,
		frugal.AttrGenAIRequestModel:  frugal.ModelUnknown,
	})
}

func TestTrackBatchedIsFalseOnEveryPoint(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 100}).End(
		frugal.WithInputTokens(1),
		frugal.WithOutputTokens(2),
		frugal.WithCacheReadTokens(3),
		frugal.WithCacheWriteTokens(4),
		frugal.WithReasoningTokens(5),
	)
	frugal.StartAICall(frugal.CallInfo{}).Fail(boom{detail: "x"})

	points := captured.collect(t)
	if len(points) == 0 {
		t.Fatal("no points recorded")
	}
	for _, point := range points {
		if point.attrs[frugal.AttrFrugalBatched] != false {
			t.Errorf("%s: %s = %v, want false (attrs %+v)",
				point.name, frugal.AttrFrugalBatched, point.attrs[frugal.AttrFrugalBatched], point.attrs)
		}
	}
}

func TestTrackPartialUsageEmitsOnlyReportedFields(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(frugal.WithInputTokens(4))

	points := captured.collect(t)
	if got := pointCount(points, frugal.MetricTokenUsage); got != 1 {
		t.Errorf("token usage points = %d, want 1 (input only)", got)
	}
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 4 {
		t.Errorf("input token sum = %v, want 4", got)
	}
	assertNoPoints(t, points, frugal.MetricCacheReadTokens)
	assertNoPoints(t, points, frugal.MetricCacheWriteTokens)
	assertNoPoints(t, points, frugal.MetricReasoningTokens)
}

func TestTrackNoUsageReportedEmitsCallsOnly(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End()

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
	assertNoPoints(t, points, frugal.MetricTokenUsage)
	assertNoAttr(t, onlyPoint(t, points, frugal.MetricCalls), frugal.AttrGenAIResponseModel)
}

// TestTrackExplicitZeroIsReportedButOmissionIsNot is the set-versus-unset
// contract: an option applied with 0 emits a 0 point, while an option that was
// never applied emits nothing at all.
func TestTrackExplicitZeroIsReportedButOmissionIsNot(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End(
		frugal.WithOutputTokens(0),
		frugal.WithCacheReadTokens(0),
	)

	points := captured.collect(t)
	if got := pointCount(points, frugal.MetricTokenUsage); got != 1 {
		t.Errorf("token usage points = %d, want 1 (output only)", got)
	}
	output := tokenPoint(t, points, frugal.TokenOutput)
	if output.sum != 0 || output.count != 1 {
		t.Errorf("output token point = (sum %v, count %d), want (0, 1)", output.sum, output.count)
	}
	if got := onlyPoint(t, points, frugal.MetricCacheReadTokens).count; got != 1 {
		t.Errorf("cache read count = %d, want 1", got)
	}
	// Never applied, so never reported — the whole point of the option shape.
	assertNoPoints(t, points, frugal.MetricCacheWriteTokens)
	assertNoPoints(t, points, frugal.MetricReasoningTokens)
}

func TestTrackResponseModelOmittedWhenEmpty(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{Model: "m"}).End(
		frugal.WithResponseModel(""),
		frugal.WithInputTokens(1),
	)

	assertNoAttr(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), frugal.AttrGenAIResponseModel)
}

func TestTrackErrorPathEmitsErrorsAndNoTokens(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderOpenAI})
	call.SetUsage(frugal.WithInputTokens(2))
	call.Fail(boom{detail: "nope"})

	points := captured.collect(t)

	failures := onlyPoint(t, points, frugal.MetricErrors)
	if failures.sum != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricErrors, failures.sum)
	}
	assertAttrs(t, failures, map[string]any{
		frugal.AttrFrugalErrorType: "boom",
		frugal.AttrGenAISystem:     frugal.ProviderOpenAI,
	})

	// A failed call is still a call, and it still has a duration.
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
	if got := onlyPoint(t, points, frugal.MetricOperationDuration).count; got != 1 {
		t.Errorf("%s count = %d, want 1", frugal.MetricOperationDuration, got)
	}

	// Usage reported before the failure is deliberately not emitted.
	assertNoPoints(t, points, frugal.MetricTokenUsage)
	assertNoAttr(t, failures, frugal.AttrGenAIResponseModel)
}

// TestTrackErrorTypeNameRule locks the frugal.error.type derivation: leading
// stars dropped, type arguments dropped, package path dropped, bare type name
// kept — so the label matches what the Python and Node SDKs report for the same
// error.
func TestTrackErrorTypeNameRule(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "value receiver", err: boom{}, want: "boom"},
		{name: "pointer receiver", err: &pointerBoom{}, want: "pointerBoom"},
		{name: "stdlib errors.New", err: errors.New("x"), want: "errorString"},
		{name: "wrapped", err: fmt.Errorf("context: %w", boom{}), want: "wrapError"},
		{name: "generic", err: wrapped[int]{}, want: "wrapped"},
		{name: "nil", err: nil, want: frugal.ErrorTypeUnknown},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := frugal.ErrorTypeName(testCase.err); got != testCase.want {
				t.Errorf("ErrorTypeName(%T) = %q, want %q", testCase.err, got, testCase.want)
			}
		})
	}
}

type pointerBoom struct{}

func (*pointerBoom) Error() string { return "pointer boom" }

type wrapped[T any] struct{}

func (wrapped[T]) Error() string { return "wrapped" }

// TestTrackPanicValueReportsThrownType checks that a panic carrying a non-error
// value is labeled by what was thrown, not by the adapter carrying it.
func TestTrackPanicValueReportsThrownType(t *testing.T) {
	if got := frugal.ErrorTypeName(frugal.PanicAsError("kaboom")); got != "string" {
		t.Errorf("panic(string) label = %q, want %q", got, "string")
	}
	if got := frugal.ErrorTypeName(frugal.PanicAsError(boom{})); got != "boom" {
		t.Errorf("panic(boom) label = %q, want %q", got, "boom")
	}
	if got := frugal.ErrorTypeName(frugal.PanicAsError(nil)); got != frugal.ErrorTypeUnknown {
		t.Errorf("panic(nil) label = %q, want %q", got, frugal.ErrorTypeUnknown)
	}
}

func TestTrackNilErrorUsesUnknownSentinel(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).Fail(nil)

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricErrors), map[string]any{
		frugal.AttrFrugalErrorType: frugal.ErrorTypeUnknown,
	})
}

func TestTrackEndIsIdempotent(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderOpenAI})
	call.SetUsage(frugal.WithInputTokens(3))
	call.End(frugal.WithOutputTokens(2))
	call.End(frugal.WithOutputTokens(99))

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 3 {
		t.Errorf("input token sum = %v, want 3", got)
	}
	// 99 arrived after finalize and must be discarded, not merged.
	if got := tokenPoint(t, points, frugal.TokenOutput).sum; got != 2 {
		t.Errorf("output token sum = %v, want 2", got)
	}
}

func TestTrackFailAfterEndIsIgnored(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.End(frugal.WithInputTokens(1))
	call.Fail(boom{detail: "late"})

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
	assertNoPoints(t, points, frugal.MetricErrors)
}

func TestTrackEndAfterFailIsIgnored(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.Fail(boom{detail: "first"})
	call.End(frugal.WithInputTokens(1))

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricErrors).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricErrors, got)
	}
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
	assertNoPoints(t, points, frugal.MetricTokenUsage)
}

func TestTrackFailIsIdempotent(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.Fail(boom{detail: "x"})
	call.Fail(boom{detail: "y"})

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricErrors).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricErrors, got)
	}
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
}

func TestTrackSetUsageAfterEndIsIgnored(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.End(frugal.WithInputTokens(1))
	call.SetUsage(frugal.WithOutputTokens(50))

	points := captured.collect(t)
	if got := pointCount(points, frugal.MetricTokenUsage); got != 1 {
		t.Errorf("token usage points = %d, want 1", got)
	}
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 1 {
		t.Errorf("input token sum = %v, want 1", got)
	}
}

// TestTrackSetUsageMergesPerFieldLastWriteWins mirrors the sibling suites: a
// later report of one field must not clear the fields reported earlier.
func TestTrackSetUsageMergesPerFieldLastWriteWins(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.SetUsage(frugal.WithInputTokens(3), frugal.WithOutputTokens(1))
	call.SetUsage(frugal.WithInputTokens(9))
	call.End()

	points := captured.collect(t)
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 9 {
		t.Errorf("input token sum = %v, want 9 (last write wins)", got)
	}
	if got := tokenPoint(t, points, frugal.TokenOutput).sum; got != 1 {
		t.Errorf("output token sum = %v, want 1 (earlier field preserved)", got)
	}
}

func TestTrackDisabledSDKEmitsNothing(t *testing.T) {
	clearEnv(t)
	resetState(t)
	captured, _ := newCapture(t, testConfig())

	call := frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderOpenAI})
	if call == nil {
		t.Fatal("StartAICall() = nil, want a usable no-op handle")
	}
	call.SetUsage(frugal.WithInputTokens(5))
	call.End(frugal.WithOutputTokens(3))
	call.Fail(boom{detail: "x"})

	value, err := frugal.TrackAICall(frugal.CallInfo{},
		func(report func(...frugal.UsageOption)) (int, error) {
			report(frugal.WithInputTokens(5))
			return 42, nil
		})
	if value != 42 || err != nil {
		t.Errorf("TrackAICall() = (%v, %v), want (42, nil)", value, err)
	}

	if points := captured.collect(t); len(points) != 0 {
		t.Errorf("collected %d points with the SDK disabled, want 0: %+v", len(points), points)
	}
}

func TestTrackNilHandleMethodsAreSafe(t *testing.T) {
	var call *frugal.AICall
	call.SetUsage(frugal.WithInputTokens(1))
	call.End(frugal.WithOutputTokens(1))
	call.Fail(boom{detail: "x"})
}

func TestTrackAICallPassesValueThrough(t *testing.T) {
	captured := trackEnv(t)

	value, err := frugal.TrackAICall(
		frugal.CallInfo{Provider: frugal.ProviderOpenAI, Model: "gpt-x"},
		func(report func(...frugal.UsageOption)) (string, error) {
			report(frugal.WithInputTokens(10))
			report(frugal.WithOutputTokens(7))
			return "passthru", nil
		})
	if err != nil {
		t.Fatalf("TrackAICall() error = %v", err)
	}
	if value != "passthru" {
		t.Errorf("TrackAICall() = %q, want %q", value, "passthru")
	}

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 10 {
		t.Errorf("input token sum = %v, want 10", got)
	}
	if got := tokenPoint(t, points, frugal.TokenOutput).sum; got != 7 {
		t.Errorf("output token sum = %v, want 7", got)
	}
	assertNoPoints(t, points, frugal.MetricErrors)
}

// TestTrackAICallPassesErrorThrough checks that BOTH return values reach the
// caller untouched — including a partially built value returned alongside an
// error, which the instrumentation must not replace with the zero value.
func TestTrackAICallPassesErrorThrough(t *testing.T) {
	captured := trackEnv(t)

	failure := boom{detail: "upstream"}
	value, err := frugal.TrackAICall(frugal.CallInfo{},
		func(report func(...frugal.UsageOption)) (string, error) {
			report(frugal.WithInputTokens(2))
			return "partial", failure
		})
	if !errors.Is(err, error(failure)) {
		t.Errorf("TrackAICall() error = %v, want %v", err, failure)
	}
	if value != "partial" {
		t.Errorf("TrackAICall() value = %q, want %q (passed through untouched)", value, "partial")
	}

	points := captured.collect(t)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricErrors), map[string]any{
		frugal.AttrFrugalErrorType: "boom",
	})
	assertNoPoints(t, points, frugal.MetricTokenUsage)
}

func TestTrackAICallRepanicsAndRecordsFailure(t *testing.T) {
	captured := trackEnv(t)

	func() {
		defer func() {
			recovered := recover()
			if recovered == nil {
				t.Fatal("TrackAICall swallowed the callback's panic")
			}
			if got, ok := recovered.(string); !ok || got != "kaboom" {
				t.Errorf("re-panicked with %#v, want the original %q", recovered, "kaboom")
			}
		}()
		_, _ = frugal.TrackAICall(frugal.CallInfo{},
			func(report func(...frugal.UsageOption)) (int, error) {
				report(frugal.WithInputTokens(1))
				panic("kaboom")
			})
	}()

	points := captured.collect(t)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricErrors), map[string]any{
		frugal.AttrFrugalErrorType: "string",
	})
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}
}

func TestTrackAICallRepanicsWithErrorValue(t *testing.T) {
	captured := trackEnv(t)

	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("TrackAICall swallowed the callback's panic")
			}
		}()
		_, _ = frugal.TrackAICall(frugal.CallInfo{},
			func(func(...frugal.UsageOption)) (int, error) { panic(boom{detail: "thrown"}) })
	}()

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricErrors), map[string]any{
		frugal.AttrFrugalErrorType: "boom",
	})
}

// TestTrackSetupFailureRecordsInternalError covers the richer Python behavior:
// a failure to build the handle is reported both on the debug channel and as an
// internal_errors point, and the caller still gets a usable no-op handle.
func TestTrackSetupFailureRecordsInternalError(t *testing.T) {
	captured := trackEnv(t)
	logs := record(t)

	frugal.SetSetupFailureHookForTests(func() error { return errors.New("setup exploded") })
	t.Cleanup(func() { frugal.SetSetupFailureHookForTests(nil) })

	ran := false
	value, err := frugal.TrackAICall(frugal.CallInfo{},
		func(report func(...frugal.UsageOption)) (int, error) {
			ran = true
			report(frugal.WithInputTokens(5))
			return 7, nil
		})
	if !ran {
		t.Error("the instrumented function did not run despite a setup failure")
	}
	if value != 7 || err != nil {
		t.Errorf("TrackAICall() = (%v, %v), want (7, nil)", value, err)
	}

	points := captured.collect(t)
	internal := onlyPoint(t, points, frugal.MetricInternalErrors)
	assertAttrs(t, internal, map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageSetupFailed,
		frugal.AttrFrugalInternalErrorType:  "*errors.errorString",
		frugal.AttrFrugalProjectID:          "test-project",
		frugal.AttrFrugalCustomerID:         "test-customer",
	})

	// Degraded to a no-op handle: no call telemetry at all.
	assertNoPoints(t, points, frugal.MetricCalls)
	assertNoPoints(t, points, frugal.MetricTokenUsage)

	if got := logs.containing("track setup failed"); len(got) != 1 {
		t.Errorf("track setup failed diagnostics = %v, want exactly 1", got)
	}
}

func TestTrackSetupPanicIsRecoveredAndRecorded(t *testing.T) {
	captured := trackEnv(t)

	frugal.SetSetupFailureHookForTests(func() error { panic("setup panicked") })
	t.Cleanup(func() { frugal.SetSetupFailureHookForTests(nil) })

	call := frugal.StartAICall(frugal.CallInfo{})
	if call == nil {
		t.Fatal("StartAICall() = nil after a setup panic, want a no-op handle")
	}
	call.End(frugal.WithInputTokens(1))

	points := captured.collect(t)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricInternalErrors), map[string]any{
		frugal.AttrFrugalInternalErrorStage: frugal.StageSetupFailed,
		frugal.AttrFrugalInternalErrorType:  "string",
	})
	assertNoPoints(t, points, frugal.MetricCalls)
}

// TestTrackSetupFailureDiagnosticIsWarnOnce locks the once-key: a repeatedly
// failing setup must not spam the debug channel.
func TestTrackSetupFailureDiagnosticIsWarnOnce(t *testing.T) {
	trackEnv(t)
	logs := record(t)

	frugal.SetSetupFailureHookForTests(func() error { return errors.New("setup exploded") })
	t.Cleanup(func() { frugal.SetSetupFailureHookForTests(nil) })

	for range 5 {
		frugal.StartAICall(frugal.CallInfo{}).End()
	}

	if got := logs.containing("track setup failed"); len(got) != 1 {
		t.Errorf("track setup failed diagnostics = %v, want exactly 1", got)
	}
}

// TestStartAICallAttributesToTheCaller is the frame-skip contract: neither
// track.go nor instrument.go may ever appear as the call site.
func TestStartAICallAttributesToTheCaller(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{}).End()

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalCallerFile:     "track_test.go",
		frugal.AttrFrugalCallerFunction: callerFunction(t),
	})
}

// TestTrackAICallAttributesToTheCaller covers the generic wrapper, whose extra
// frames and internal closures must be skipped just as StartAICall's are.
func TestTrackAICallAttributesToTheCaller(t *testing.T) {
	captured := trackEnv(t)

	_, _ = frugal.TrackAICall(frugal.CallInfo{},
		func(func(...frugal.UsageOption)) (int, error) { return 1, nil })

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrFrugalCallerFile:     "track_test.go",
		frugal.AttrFrugalCallerFunction: callerFunction(t),
	})
}

// callerFunction is the frugal.caller_function value the SDK reports for a call
// made directly from the named test. Symbols outside the main module's import
// path — the external test package is one — pass through unstripped.
func callerFunction(t *testing.T) string {
	t.Helper()
	return frugal.ModulePath + "_test." + t.Name()
}

// hammerOneCall is a named function so every goroutine in the concurrency test
// shares one call site, which makes the resulting counter a single aggregated
// point whose sum is the exact number of calls made.
func hammerOneCall() {
	call := frugal.StartAICall(frugal.CallInfo{
		Provider:  frugal.ProviderOpenAI,
		Model:     "gpt-x",
		MaxTokens: 100,
	})
	call.SetUsage(frugal.WithInputTokens(1))
	call.End(frugal.WithOutputTokens(2))
}

func TestTrackConcurrentCallsAreRaceFree(t *testing.T) {
	captured := trackEnv(t)

	const goroutines, callsEach = 16, 25

	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range callsEach {
				hammerOneCall()
			}
		}()
	}
	wg.Wait()

	points := captured.collect(t)
	total := float64(goroutines * callsEach)
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != total {
		t.Errorf("%s sum = %v, want %v", frugal.MetricCalls, got, total)
	}
	if got := onlyPoint(t, points, frugal.MetricOperationDuration).count; got != uint64(total) {
		t.Errorf("%s count = %d, want %v", frugal.MetricOperationDuration, got, total)
	}
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != total {
		t.Errorf("input token sum = %v, want %v", got, total)
	}
	if got := onlyPoint(t, points, frugal.MetricOutputCapUtilization).count; got != uint64(total) {
		t.Errorf("%s count = %d, want %v", frugal.MetricOutputCapUtilization, got, total)
	}
}

// TestTrackConcurrentFinalizeOfOneHandleEmitsOnce shares a single handle across
// goroutines, which the finalize guards must resolve to exactly one emission.
func TestTrackConcurrentFinalizeOfOneHandleEmitsOnce(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			call.SetUsage(frugal.WithInputTokens(int64(i)))
			if i%2 == 0 {
				call.End(frugal.WithOutputTokens(1))
				return
			}
			call.Fail(boom{detail: "concurrent"})
		}()
	}
	wg.Wait()

	points := captured.collect(t)
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want exactly 1", frugal.MetricCalls, got)
	}
	if failures := pointCount(points, frugal.MetricErrors); failures > 1 {
		t.Errorf("%s points = %d, want at most 1", frugal.MetricErrors, failures)
	}
}

// TestTrackUnknownProviderIsCoercedAndWarned checks that normalization runs
// through the emission chokepoint rather than being bypassed by the public API.
func TestTrackUnknownProviderIsCoercedAndWarned(t *testing.T) {
	captured := trackEnv(t)
	logs := record(t)

	frugal.StartAICall(frugal.CallInfo{Provider: "amazon-bedrock", Operation: "chatt"}).End()

	assertAttrs(t, onlyPoint(t, captured.collect(t), frugal.MetricCalls), map[string]any{
		frugal.AttrGenAISystem:        frugal.ProviderCustom,
		frugal.AttrGenAIProviderName:  frugal.ProviderCustom,
		frugal.AttrGenAIOperationName: frugal.OpOther,
	})
	if got := logs.containing("amazon-bedrock"); len(got) != 1 {
		t.Errorf("provider diagnostics = %v, want exactly 1", got)
	}
	if got := logs.containing("chatt"); len(got) != 1 {
		t.Errorf("operation diagnostics = %v, want exactly 1", got)
	}
}

// TestTrackCustomProviderPassesThrough covers the FRUGAL_CUSTOM_PROVIDERS
// allowlist reaching the emitted labels.
func TestTrackCustomProviderPassesThrough(t *testing.T) {
	clearEnv(t)
	resetState(t)
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	t.Setenv("FRUGAL_MAX_CALL_SITES", "0")
	t.Setenv("FRUGAL_CUSTOM_PROVIDERS", "together_ai,fireworks")
	captured, _ := newCapture(t, mustLoad(t))

	frugal.StartAICall(frugal.CallInfo{Provider: "together_ai"}).End()

	calls := onlyPoint(t, captured.collect(t), frugal.MetricCalls)
	assertAttrs(t, calls, map[string]any{
		frugal.AttrGenAISystem:       "together_ai",
		frugal.AttrGenAIProviderName: "together_ai",
	})
	// No FRUGAL_CUSTOMER_ID was configured, so the label is omitted entirely.
	assertNoAttr(t, calls, frugal.AttrFrugalCustomerID)
}

// TestTrackExternalCallSiteUsesSentinel covers a repo root the call site is not
// under, which is what production sees for vendored or generated code.
func TestTrackExternalCallSiteUsesSentinel(t *testing.T) {
	clearEnv(t)
	resetState(t)
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", t.TempDir())
	t.Setenv("FRUGAL_MAX_CALL_SITES", "0")
	captured, _ := newCapture(t, mustLoad(t))

	frugal.StartAICall(frugal.CallInfo{}).End()

	calls := onlyPoint(t, captured.collect(t), frugal.MetricCalls)
	assertAttrs(t, calls, map[string]any{
		frugal.AttrFrugalCallerFile: frugal.CallerFileExternal,
	})
	// The function name survives even when the file does not.
	if function, _ := calls.attrs[frugal.AttrFrugalCallerFunction].(string); !strings.Contains(function, t.Name()) {
		t.Errorf("caller function = %q, want it to contain %q", function, t.Name())
	}
}

// TestTrackFailWithUsageEmitsBilledTokens locks the opt-in rule: usage passed to
// Fail itself is recorded on the error path, every point carries
// frugal.error.type, and agent turns and cap utilization never appear.
func TestTrackFailWithUsageEmitsBilledTokens(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{
		Provider:     frugal.ProviderOpenAI,
		Operation:    frugal.OpInvokeAgent,
		MaxTokens:    100,
		MessageCount: 4,
	})
	call.Fail(boom{detail: "billed"},
		frugal.WithResponseModel("gpt-served"),
		frugal.WithInputTokens(10),
		frugal.WithOutputTokens(5),
		frugal.WithCacheReadTokens(7),
		frugal.WithCacheWriteTokens(3),
		frugal.WithReasoningTokens(2),
		frugal.WithAgentTurns(3),
	)

	points := captured.collect(t)

	if got := onlyPoint(t, points, frugal.MetricErrors).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricErrors, got)
	}
	if got := onlyPoint(t, points, frugal.MetricCalls).sum; got != 1 {
		t.Errorf("%s sum = %v, want 1", frugal.MetricCalls, got)
	}

	input := tokenPoint(t, points, frugal.TokenInput)
	output := tokenPoint(t, points, frugal.TokenOutput)
	if input.sum != 10 || output.sum != 5 {
		t.Errorf("token sums = (%v, %v), want (10, 5)", input.sum, output.sum)
	}
	if got := onlyPoint(t, points, frugal.MetricCacheReadTokens).sum; got != 7 {
		t.Errorf("cache read sum = %v, want 7", got)
	}
	if got := onlyPoint(t, points, frugal.MetricCacheWriteTokens).sum; got != 3 {
		t.Errorf("cache write sum = %v, want 3", got)
	}
	if got := onlyPoint(t, points, frugal.MetricReasoningTokens).sum; got != 2 {
		t.Errorf("reasoning sum = %v, want 2", got)
	}

	for _, point := range []capturedPoint{
		input,
		output,
		onlyPoint(t, points, frugal.MetricCacheReadTokens),
		onlyPoint(t, points, frugal.MetricCacheWriteTokens),
		onlyPoint(t, points, frugal.MetricReasoningTokens),
		onlyPoint(t, points, frugal.MetricCalls),
	} {
		assertAttrs(t, point, map[string]any{
			frugal.AttrFrugalErrorType:    "boom",
			frugal.AttrGenAIResponseModel: "gpt-served",
		})
	}
	assertAttrs(t, input, map[string]any{frugal.AttrFrugalHistoryBucket: "3-5"})
	assertAttrs(t, output, map[string]any{frugal.AttrFrugalHistoryBucket: "3-5"})

	assertNoPoints(t, points, frugal.MetricAgentTurns)
	assertNoPoints(t, points, frugal.MetricOutputCapUtilization)
}

// TestTrackFailWithUsageMergesEarlierSetUsage checks that the usage passed to
// Fail merges over earlier SetUsage reports, last write wins.
func TestTrackFailWithUsageMergesEarlierSetUsage(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.SetUsage(frugal.WithInputTokens(2), frugal.WithOutputTokens(4))
	call.Fail(boom{detail: "merge"}, frugal.WithOutputTokens(9))
	call.End(frugal.WithInputTokens(100))

	points := captured.collect(t)

	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 2 {
		t.Errorf("input token sum = %v, want 2 (from the earlier SetUsage)", got)
	}
	if got := tokenPoint(t, points, frugal.TokenOutput).sum; got != 9 {
		t.Errorf("output token sum = %v, want 9 (Fail overrides)", got)
	}
	assertAttrs(t, tokenPoint(t, points, frugal.TokenInput), map[string]any{
		frugal.AttrFrugalErrorType: "boom",
	})
	if got := pointCount(points, frugal.MetricErrors); got != 1 {
		t.Errorf("error points = %d, want 1 (End after Fail is ignored)", got)
	}
}

// Only a billed field passed to Fail releases usage onto the error path: an
// option that reports none, or a nil option, leaves earlier SetUsage tokens out.
func TestTrackFailWithoutBilledOptionEmitsNoUsage(t *testing.T) {
	cases := map[string][]frugal.UsageOption{
		"finish reason":  {frugal.WithFinishReason(frugal.FinishReasonStop)},
		"service tier":   {frugal.WithServiceTier(frugal.ServiceTierFlex)},
		"response model": {frugal.WithResponseModel("served")},
		"agent turns":    {frugal.WithAgentTurns(2)},
		"nil option":     {nil},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			captured := trackEnv(t)

			call := frugal.StartAICall(frugal.CallInfo{})
			call.SetUsage(frugal.WithInputTokens(2), frugal.WithCacheReadTokens(3))
			call.Fail(boom{detail: "unbilled"}, opts...)

			points := captured.collect(t)
			for _, metric := range []string{frugal.MetricTokenUsage, frugal.MetricCacheReadTokens} {
				if got := pointCount(points, metric); got != 0 {
					t.Errorf("%s points = %d, want 0", metric, got)
				}
			}
			calls := onlyPoint(t, points, frugal.MetricCalls)
			assertNoAttr(t, calls, frugal.AttrGenAIResponseModel)
		})
	}
}

func TestTrackFailWithCacheWriteByTTLAloneEmitsUsage(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{})
	call.SetUsage(frugal.WithInputTokens(2))
	call.Fail(boom{detail: "ttl"}, frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, 4))

	points := captured.collect(t)
	if got := tokenPoint(t, points, frugal.TokenInput).sum; got != 2 {
		t.Errorf("input token sum = %v, want 2 (merged from SetUsage)", got)
	}
	if got := pointCount(points, frugal.MetricCacheWriteTokensByTTL); got != 1 {
		t.Errorf("%s points = %d, want 1", frugal.MetricCacheWriteTokensByTTL, got)
	}
}
