package frugal_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	frugal "github.com/frugalco/frugal-sdk-go"
)

const (
	probeHyp    = "hyp_0123456789"
	probeName   = "rank_items_cache_would_hit"
	probeMetric = "frugal.probe." + probeName
)

var probeNoon = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)

// probeEnv configures the SDK from the environment, installs a ManualReader
// capture and pins the probe clock to probeNoon.
func probeEnv(t *testing.T) *capture {
	t.Helper()
	setupEnv(t)
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	return probeCapture(t)
}

func probeCapture(t *testing.T) *capture {
	t.Helper()
	got, _ := newCapture(t, mustLoad(t))
	setProbeNow(probeNoon)
	return got
}

func setProbeNow(now time.Time) {
	frugal.SetProbeClockForTests(func() time.Time { return now }, nil)
}

func validProbe(patch ...func(*frugal.ProbeOptions)) frugal.ProbeOptions {
	opts := frugal.ProbeOptions{
		Name:         probeName,
		HypothesisID: probeHyp,
		Expires:      "2027-01-31",
		Labels:       map[string][]string{"outcome": {"hit", "miss"}},
	}
	for _, fn := range patch {
		fn(&opts)
	}
	return opts
}

func validRepeat(patch ...func(*frugal.RepeatRatioProbeOptions)) frugal.RepeatRatioProbeOptions {
	opts := frugal.RepeatRatioProbeOptions{
		Name:          "rank_items_prompt_repeat",
		HypothesisID:  probeHyp,
		Expires:       "2027-01-31",
		WindowSeconds: 60,
		MaxKeys:       100,
	}
	for _, fn := range patch {
		fn(&opts)
	}
	return opts
}

func probePoints(points []capturedPoint) []capturedPoint {
	var out []capturedPoint
	for _, point := range points {
		if strings.HasPrefix(point.name, "frugal.probe.") {
			out = append(out, point)
		}
	}
	return out
}

func probeByOutcome(points []capturedPoint, name, outcome string) (capturedPoint, bool) {
	for _, point := range byName(points, name) {
		if point.attrs["frugal.probe.outcome"] == outcome {
			return point, true
		}
	}
	return capturedPoint{}, false
}

func warnCount(r *recorder, sub string) int {
	n := 0
	for _, entry := range r.all() {
		if entry.level == frugal.LevelWarn && strings.Contains(entry.message, sub) {
			n++
		}
	}
	return n
}

func TestProbeValidation(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)

	bad := map[string]func(*frugal.ProbeOptions){
		"upper-case name":      func(o *frugal.ProbeOptions) { o.Name = "Bad-Name" },
		"empty name":           func(o *frugal.ProbeOptions) { o.Name = "" },
		"61-char name":         func(o *frugal.ProbeOptions) { o.Name = strings.Repeat("x", 61) },
		"bad hypothesis":       func(o *frugal.ProbeOptions) { o.HypothesisID = "hyp_xyz" },
		"upper hypothesis":     func(o *frugal.ProbeOptions) { o.HypothesisID = "hyp_0123456ABC" },
		"empty hypothesis":     func(o *frugal.ProbeOptions) { o.HypothesisID = "" },
		"empty expires":        func(o *frugal.ProbeOptions) { o.Expires = "" },
		"word expires":         func(o *frugal.ProbeOptions) { o.Expires = "tomorrow" },
		"not a calendar date":  func(o *frugal.ProbeOptions) { o.Expires = "2027-02-30" },
		"timestamp expires":    func(o *frugal.ProbeOptions) { o.Expires = "2027-01-31T00:00:00Z" },
		"short month":          func(o *frugal.ProbeOptions) { o.Expires = "2027-1-31" },
		"negative sample rate": func(o *frugal.ProbeOptions) { o.SampleRate = -0.5 },
		"sample rate above 1":  func(o *frugal.ProbeOptions) { o.SampleRate = 1.5 },
		"NaN sample rate":      func(o *frugal.ProbeOptions) { o.SampleRate = nan() },
		"bad label key":        func(o *frugal.ProbeOptions) { o.Labels = map[string][]string{"Bad Key": {"a"}} },
		"digit-led label key":  func(o *frugal.ProbeOptions) { o.Labels = map[string][]string{"1k": {"a"}} },
		"41-char label key": func(o *frugal.ProbeOptions) {
			o.Labels = map[string][]string{"k" + strings.Repeat("x", 40): {"a"}}
		},
		"no allowed values": func(o *frugal.ProbeOptions) { o.Labels = map[string][]string{"outcome": {}} },
		"nil allowed values": func(o *frugal.ProbeOptions) {
			o.Labels = map[string][]string{"outcome": nil}
		},
		"empty allowed value": func(o *frugal.ProbeOptions) { o.Labels = map[string][]string{"outcome": {""}} },
		"65-char allowed value": func(o *frugal.ProbeOptions) {
			o.Labels = map[string][]string{"outcome": {strings.Repeat("x", 65)}}
		},
		"51 allowed values": func(o *frugal.ProbeOptions) {
			values := make([]string, 51)
			for i := range values {
				values[i] = fmt.Sprintf("v%d", i)
			}
			o.Labels = map[string][]string{"outcome": values}
		},
		"9 label keys": func(o *frugal.ProbeOptions) {
			o.Labels = map[string][]string{}
			for i := 0; i < 9; i++ {
				o.Labels[fmt.Sprintf("k%d", i)] = []string{"a"}
			}
		},
	}
	for label, patch := range bad {
		p := frugal.Probe(validProbe(patch))
		if p == nil {
			t.Fatalf("%s: Probe returned nil, want a no-op handle", label)
		}
		p.Count(map[string]string{"outcome": "hit"})
		p.Count(nil)
		p.Observe(1, nil)
	}
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("invalid probes recorded %+v, want nothing", n)
	}
	if n := warnCount(logs, "ignored"); n < len(bad)/2 {
		t.Errorf("warn-once count = %d, want at least %d distinct warnings", n, len(bad)/2)
	}
}

func nan() float64 {
	zero := 0.0
	return zero / zero
}

func TestProbeBoundaryLimitsAreAccepted(t *testing.T) {
	got := probeEnv(t)
	values := make([]string, 50)
	for i := range values {
		values[i] = fmt.Sprintf("v%d", i)
	}
	labels := map[string][]string{"outcome": values}
	for i := 1; i < 8; i++ {
		labels[fmt.Sprintf("k%d", i)] = []string{strings.Repeat("y", 64)}
	}
	labels["k"+strings.Repeat("x", 39)] = []string{"a"}
	delete(labels, "k7")
	p := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
		o.Name = strings.Repeat("n", 60)
		o.Labels = labels
	}))
	p.Count(map[string]string{"outcome": "v49", "k1": strings.Repeat("y", 64)})
	if n := len(probePoints(got.collect(t))); n != 1 {
		t.Errorf("points = %d, want 1 for a probe at every limit", n)
	}
}

func TestProbeValidProbeRecords(t *testing.T) {
	got := probeEnv(t)
	frugal.Probe(validProbe()).Count(map[string]string{"outcome": "hit"})
	if n := pointCount(got.collect(t), probeMetric); n != 1 {
		t.Errorf("points = %d, want 1", n)
	}
}

func TestProbeRejectsYearsBelow100(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Expires = "0099-12-31" })).
		Count(map[string]string{"outcome": "hit"})
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("recorded %+v, want nothing", n)
	}
	if n := warnCount(logs, "ISO date"); n != 1 {
		t.Errorf("ISO-date warn count = %d, want 1", n)
	}
}

// TestProbeLabelValueLengthCountsUTF16Units pins Node parity for astral-plane
// characters: each emoji is one rune but two UTF-16 units.
func TestProbeLabelValueLengthCountsUTF16Units(t *testing.T) {
	got := probeEnv(t)
	fits := strings.Repeat("\U0001F600", 32)    // 64 units
	tooLong := strings.Repeat("\U0001F600", 33) // 66 units, 33 runes
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
		o.Labels = map[string][]string{"outcome": {fits}}
	})).Count(map[string]string{"outcome": fits})
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
		o.Name = "too_long"
		o.Labels = map[string][]string{"outcome": {tooLong}}
	})).Count(map[string]string{"outcome": tooLong})
	points := probePoints(got.collect(t))
	if len(points) != 1 || points[0].name != probeMetric {
		t.Errorf("points = %+v, want only %s", points, probeMetric)
	}
}

func TestProbeNoOpWhenSDKDisabled(t *testing.T) {
	got := probeEnv(t)
	t.Setenv("FRUGAL_DISABLED", "1")
	p := frugal.Probe(validProbe())
	p.Count(map[string]string{"outcome": "hit"})
	frugal.RepeatRatioProbe(validRepeat()).RecordString("x")
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("disabled SDK recorded %+v", n)
	}
}

func TestProbeNilAndZeroHandlesAreNoOps(t *testing.T) {
	probeEnv(t)
	var p *frugal.ProbeHandle
	p.Count(nil)
	p.CountN(nil, 2)
	p.Observe(1, nil)
	(&frugal.ProbeHandle{}).Count(nil)
	var r *frugal.RepeatRatioHandle
	r.Record([]byte("x"))
	r.RecordString("x")
	(&frugal.RepeatRatioHandle{}).Record([]byte("x"))
}

func TestProbeEmissionNamesAndAttributes(t *testing.T) {
	got := probeEnv(t)
	p := frugal.Probe(validProbe())
	p.Count(map[string]string{"outcome": "hit"})
	p.Count(map[string]string{"outcome": "hit"})
	p.CountN(map[string]string{"outcome": "miss"}, 3)
	p.CountN(map[string]string{"outcome": "miss"}, 0.5)

	points := got.collect(t)
	hit, _ := probeByOutcome(points, probeMetric, "hit")
	miss, _ := probeByOutcome(points, probeMetric, "miss")
	if hit.sum != 2 {
		t.Errorf("hit sum = %v, want 2", hit.sum)
	}
	if miss.sum != 3.5 {
		t.Errorf("miss sum = %v, want 3.5 (counters accept non-integer values)", miss.sum)
	}
	want := map[string]bool{
		"frugal.caller_file":     true,
		"frugal.caller_function": true,
		"frugal.customer_id":     true,
		"frugal.hypothesis_id":   true,
		"frugal.probe.outcome":   true,
		"frugal.project_id":      true,
	}
	if len(hit.attrs) != len(want) {
		t.Errorf("attributes = %v, want exactly %v", hit.attrs, want)
	}
	for key := range hit.attrs {
		if !want[key] {
			t.Errorf("unexpected attribute %q", key)
		}
	}
	assertAttrs(t, hit, map[string]any{
		"frugal.hypothesis_id": probeHyp,
		"frugal.project_id":    "test-project",
		"frugal.customer_id":   "test-customer",
		"frugal.caller_file":   "probe_test.go",
	})
	if fn, _ := hit.attrs["frugal.caller_function"].(string); !strings.Contains(fn, "TestProbeEmissionNamesAndAttributes") {
		t.Errorf("caller_function = %q, want the test function", fn)
	}
}

func TestProbeMetadata(t *testing.T) {
	got := probeEnv(t)
	frugal.Probe(validProbe()).Count(nil)
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Name = "lat" })).Observe(2, nil)
	scopes := got.scopes(t)
	if len(scopes) != 1 || scopes[0].name != "frugal-metrics" || scopes[0].version != frugal.Version {
		t.Errorf("scopes = %+v, want one frugal-metrics@%s scope", scopes, frugal.Version)
	}
}

func TestProbeCustomerIDOmittedWhenUnset(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_CUSTOMER_ID", "")
	got := probeCapture(t)
	frugal.Probe(validProbe()).Count(nil)
	assertNoAttr(t, onlyPoint(t, got.collect(t), probeMetric), "frugal.customer_id")
}

func TestProbeObserveRecordsHistogram(t *testing.T) {
	got := probeEnv(t)
	p := frugal.Probe(validProbe())
	p.Observe(1234, map[string]string{"outcome": "miss"})
	p.Observe(10, map[string]string{"outcome": "miss"})
	point := onlyPoint(t, got.collect(t), probeMetric)
	if point.sum != 1244 || point.count != 2 {
		t.Errorf("histogram sum/count = %v/%d, want 1244/2", point.sum, point.count)
	}
}

func TestProbeCallsWithoutLabels(t *testing.T) {
	got := probeEnv(t)
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Labels = nil })).Count(nil)
	point := onlyPoint(t, got.collect(t), probeMetric)
	if point.sum != 1 {
		t.Errorf("sum = %v, want 1", point.sum)
	}
	assertNoAttr(t, point, "frugal.probe.outcome")
}

func TestProbeDropsUndeclaredLabelKey(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	p := frugal.Probe(validProbe())
	p.Count(map[string]string{"outcome": "hit", "extra": "x"})
	p.Count(map[string]string{"extra": "x"})
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("recorded %+v, want nothing", n)
	}
	if n := warnCount(logs, "not declared"); n != 1 {
		t.Errorf("warn-once count = %d, want 1", n)
	}
}

func TestProbeUndeclaredKeyWarningOmitsTheKey(t *testing.T) {
	probeEnv(t)
	logs := record(t)
	frugal.Probe(validProbe()).Count(map[string]string{"secret_key_name": "x"})
	if n := warnCount(logs, "a label key is not declared; call dropped"); n != 1 {
		t.Errorf("warn count = %d, want 1", n)
	}
	if strings.Contains(fmt.Sprint(logs.all()), "secret_key_name") {
		t.Error("the undeclared label key reached the debug channel")
	}
}

func TestProbeStaysNoOpAfterUnconfiguredFirstCallUntilReset(t *testing.T) {
	got := probeEnv(t)
	t.Setenv("FRUGAL_DISABLED", "1")
	p := frugal.Probe(validProbe())
	r := frugal.RepeatRatioProbe(validRepeat())
	p.Count(nil)
	r.RecordString("k")
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Fatalf("recorded %+v while unconfigured, want nothing", n)
	}
	t.Setenv("FRUGAL_DISABLED", "")
	p.Count(nil)
	r.RecordString("k")
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Fatalf("recorded %+v after the env was fixed, want a no-op until the process config is reset", n)
	}
	frugal.ResetProcessConfigForTests()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.Count(nil)
			r.RecordString("k")
		}()
	}
	wg.Wait()
	points := got.collect(t)
	if len(byName(points, probeMetric)) == 0 || len(byName(points, "frugal.probe.rank_items_prompt_repeat")) == 0 {
		t.Errorf("points = %+v, want both probes to record once configured", probePoints(points))
	}
}

func TestProbeDropsUndeclaredValueAndNeverLeaksIt(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	p := frugal.Probe(validProbe())
	p.Count(map[string]string{"outcome": "secret-user-text"})
	p.Observe(5, map[string]string{"outcome": "secret-user-text"})
	points := got.collect(t)
	if n := probePoints(points); len(n) != 0 {
		t.Errorf("recorded %+v, want nothing", n)
	}
	if strings.Contains(fmt.Sprint(points), "secret-user-text") || strings.Contains(fmt.Sprint(logs.all()), "secret-user-text") {
		t.Error("an undeclared label value reached a point or the debug channel")
	}
	if n := warnCount(logs, "outside the declared set"); n != 1 {
		t.Errorf("warn-once count = %d, want 1", n)
	}
}

func TestProbeHistogramDropsNonFiniteValues(t *testing.T) {
	got := probeEnv(t)
	p := frugal.Probe(validProbe())
	p.Observe(nan(), nil)
	p.Observe(1/zeroFloat(), nil)
	p.Observe(-4, nil)
	point := onlyPoint(t, got.collect(t), probeMetric)
	if point.count != 1 || point.sum != -4 {
		t.Errorf("histogram count/sum = %d/%v, want only the finite negative sample", point.count, point.sum)
	}
}

func zeroFloat() float64 { return 0 }

func TestProbeNegativeCounterAndNonFiniteDropped(t *testing.T) {
	got := probeEnv(t)
	p := frugal.Probe(validProbe())
	p.CountN(nil, -1)
	p.CountN(nil, 1/zeroFloat())
	p.CountN(nil, nan())
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("recorded %+v, want nothing", n)
	}
}

func TestProbeEmitsNoComponentSeries(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_COMPONENTS", "checkout,search")
	got := probeCapture(t)
	p := frugal.Probe(validProbe())
	p.Count(map[string]string{"outcome": "hit"})
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Name = "lat" })).Observe(3, nil)
	points := probePoints(got.collect(t))
	if len(points) != 2 {
		t.Fatalf("points = %d, want 2 (no per-component duplicates): %+v", len(points), points)
	}
	for _, point := range points {
		assertNoAttr(t, point, frugal.AttrFrugalComponent)
	}
}

func probeSiteHelper(p *frugal.ProbeHandle) {
	p.Count(map[string]string{"outcome": "hit"})
}

func TestProbeStaysOffTheCallSiteBudget(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	t.Setenv("FRUGAL_MAX_CALL_SITES", "1")
	got := probeCapture(t)
	config := mustLoad(t)

	// A probe site neither fills the budget nor degrades to <overflow>.
	p := frugal.Probe(validProbe())
	probeSiteHelper(p)
	probeSiteHelper(p)
	// The one allowed wrapper site is still free for the AI-call walk.
	file, function := frugal.ResolveCallerFunc(config)()
	if file == frugal.CallerOverflow || function == frugal.CallerOverflow {
		t.Errorf("wrapper site resolved to %q/%q, want it registered normally", file, function)
	}
	if frugal.ConsumeCapHitEvent() {
		t.Error("a probe call crossed the call-site cap")
	}
	// And a full budget does not degrade the probe site.
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Name = "second" })).Count(nil)
	points := got.collect(t)
	if n := pointCount(points, "frugal.probe.second"); n != 1 {
		t.Errorf("frugal.probe.second points = %d, want 1", n)
	}
	for _, point := range probePoints(points) {
		if point.attrs[frugal.AttrFrugalCallerFile] == frugal.CallerOverflow ||
			point.attrs[frugal.AttrFrugalCallerFunction] == frugal.CallerOverflow {
			t.Errorf("probe point degraded to <overflow>: %+v", point.attrs)
		}
	}
	site, ok := probeByOutcome(points, probeMetric, "hit")
	if !ok {
		t.Fatal("helper probe point missing")
	}
	if fn, _ := site.attrs[frugal.AttrFrugalCallerFunction].(string); !strings.Contains(fn, "probeSiteHelper") {
		t.Errorf("caller_function = %q, want the helper that called the probe", fn)
	}
}

func TestProbeReusesInstrumentsAcrossHandles(t *testing.T) {
	got := probeEnv(t)
	frugal.Probe(validProbe()).Count(map[string]string{"outcome": "hit"})
	frugal.Probe(validProbe()).Count(map[string]string{"outcome": "hit"})
	point := onlyPoint(t, got.collect(t), probeMetric)
	if point.sum != 2 {
		t.Errorf("sum = %v, want 2", point.sum)
	}
}

func TestProbeDoesNotReuseInstrumentsOfAReplacedProvider(t *testing.T) {
	first := probeEnv(t)
	p := frugal.Probe(validProbe())
	p.Count(map[string]string{"outcome": "hit"})
	_ = first.collect(t)

	second, _ := newCapture(t, mustLoad(t))
	p.Count(map[string]string{"outcome": "hit"})
	point := onlyPoint(t, second.collect(t), probeMetric)
	if point.sum != 1 {
		t.Errorf("sum on the replacement provider = %v, want 1", point.sum)
	}
}

func TestProbeExpiryIsInclusiveThroughTheUTCDay(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	p := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Expires = "2027-01-15" }))
	setProbeNow(time.Date(2027, 1, 15, 23, 59, 59, 0, time.UTC))
	p.Count(map[string]string{"outcome": "hit"})
	setProbeNow(time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC))
	p.Count(map[string]string{"outcome": "hit"})
	p.Observe(1, nil)
	point := onlyPoint(t, got.collect(t), probeMetric)
	if point.sum != 1 {
		t.Errorf("sum = %v, want 1 (only the last call of the expiry day)", point.sum)
	}
	if n := warnCount(logs, "expired"); n != 1 {
		t.Errorf("expired warn-once count = %d, want 1", n)
	}
}

func TestProbeExpiryIsCheckedPerCall(t *testing.T) {
	got := probeEnv(t)
	p := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Expires = "2027-01-15" }))
	p.Count(map[string]string{"outcome": "hit"})
	setProbeNow(time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC))
	p.Count(map[string]string{"outcome": "hit"})
	if point := onlyPoint(t, got.collect(t), probeMetric); point.sum != 1 {
		t.Errorf("sum = %v, want 1", point.sum)
	}
}

func TestProbeExpiryHorizonIs366DaysFromCreation(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	// Today is 2027-01-15; +366 days is 2028-01-16 (2027 is not a leap year).
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Expires = "2028-01-16" })).
		Count(map[string]string{"outcome": "hit"})
	far := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
		o.Name = "too_far"
		o.Expires = "2028-01-17"
	}))
	far.Count(map[string]string{"outcome": "hit"})
	far.Count(map[string]string{"outcome": "hit"})
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
		o.Name = "too_far"
		o.Expires = "2028-01-17"
	})).Count(nil)
	points := probePoints(got.collect(t))
	if len(points) != 1 || points[0].name != probeMetric {
		t.Errorf("points = %+v, want only %s", points, probeMetric)
	}
	if n := warnCount(logs, "at most 366 days"); n != 1 {
		t.Errorf("horizon warn-once count = %d, want 1", n)
	}
}

func TestProbeHorizonUsesTheUTCDayNotTheHour(t *testing.T) {
	got := probeEnv(t)
	setProbeNow(time.Date(2027, 1, 15, 23, 59, 59, 0, time.UTC))
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Expires = "2028-01-16" })).
		Count(map[string]string{"outcome": "hit"})
	if n := pointCount(got.collect(t), probeMetric); n != 1 {
		t.Errorf("points = %d, want 1", n)
	}
}

func TestProbeHorizonUsesUTCForANonUTCClock(t *testing.T) {
	got := probeEnv(t)
	zone := time.FixedZone("far-east", 14*3600)
	// 2027-01-16 08:00 +14:00 is still 2027-01-15 18:00 UTC.
	setProbeNow(time.Date(2027, 1, 16, 8, 0, 0, 0, zone))
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Expires = "2028-01-16" })).
		Count(map[string]string{"outcome": "hit"})
	// The local date (2027-01-16) would allow 2028-01-17; the UTC date does not.
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
		o.Name = "too_far"
		o.Expires = "2028-01-17"
	})).Count(map[string]string{"outcome": "hit"})
	points := probePoints(got.collect(t))
	if len(points) != 1 || points[0].name != probeMetric {
		t.Errorf("points = %+v, want only %s", points, probeMetric)
	}
}

func TestRepeatRatioProbeRejectsAnExpiryPastTheHorizon(t *testing.T) {
	got := probeEnv(t)
	frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) {
		o.Expires = "2030-01-01"
	})).RecordString("x")
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("recorded %+v, want nothing", n)
	}
}

func TestProbeSamplingDropsAndRecords(t *testing.T) {
	got := probeEnv(t)
	draw := 0.9
	frugal.SetProbeClockForTests(func() time.Time { return probeNoon }, func() float64 { return draw })
	p := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.SampleRate = 0.5 }))
	p.Count(map[string]string{"outcome": "hit"})
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Fatalf("sampled-out call recorded %+v", n)
	}
	draw = 0.1
	p.Count(map[string]string{"outcome": "hit"})
	if point := onlyPoint(t, got.collect(t), probeMetric); point.sum != 1 {
		t.Errorf("sum = %v, want 1", point.sum)
	}
}

func TestProbeRateOneNeverDrawsAndHasNoSampleLabel(t *testing.T) {
	for _, rate := range []float64{0, 1} {
		got := probeEnv(t)
		draws := 0
		frugal.SetProbeClockForTests(func() time.Time { return probeNoon }, func() float64 {
			draws++
			return 0.999
		})
		p := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.SampleRate = rate }))
		for i := 0; i < 5; i++ {
			p.Count(map[string]string{"outcome": "hit"})
		}
		point := onlyPoint(t, got.collect(t), probeMetric)
		if point.sum != 5 {
			t.Errorf("rate %v: sum = %v, want 5", rate, point.sum)
		}
		assertNoAttr(t, point, frugal.AttrFrugalSampleRate)
		if draws != 0 {
			t.Errorf("rate %v: random drawn %d times, want 0", rate, draws)
		}
	}
}

func TestProbeSampledPointsCarryTheRateUnscaled(t *testing.T) {
	got := probeEnv(t)
	frugal.SetProbeClockForTests(func() time.Time { return probeNoon }, func() float64 { return 0.05 })
	p := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.SampleRate = 0.1 }))
	p.Count(map[string]string{"outcome": "hit"})
	p.Count(map[string]string{"outcome": "hit"})
	h := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
		o.Name = "latency_ms"
		o.SampleRate = 0.25
	}))
	h.Observe(7, map[string]string{"outcome": "miss"})

	points := got.collect(t)
	counter := onlyPoint(t, points, probeMetric)
	if counter.sum != 2 {
		t.Errorf("counter sum = %v, want 2 (points are not scaled)", counter.sum)
	}
	assertAttrs(t, counter, map[string]any{"frugal.sample_rate": "0.1"})
	assertNoAttr(t, counter, "frugal.probe.sample_rate")
	hist := onlyPoint(t, points, "frugal.probe.latency_ms")
	if hist.sum != 7 || hist.count != 1 {
		t.Errorf("histogram sum/count = %v/%d, want 7/1", hist.sum, hist.count)
	}
	assertAttrs(t, hist, map[string]any{"frugal.sample_rate": "0.25"})
}

func TestProbeSampleRateStringMatchesJavaScript(t *testing.T) {
	cases := map[float64]string{
		0.5:                "0.5",
		0.1:                "0.1",
		0.25:               "0.25",
		0.00001:            "0.00001",
		0.000001:           "0.000001",
		1.0 / 3:            "0.3333333333333333",
		0.9999999999999999: "0.9999999999999999",
		0.000000999:        "9.99e-7",
		1e-7:               "1e-7",
		1.5e-7:             "1.5e-7",
		1.2345e-10:         "1.2345e-10",
		1e-100:             "1e-100",
		5e-324:             "5e-324",
	}
	for rate, want := range cases {
		if got := frugal.FormatSampleRate(rate); got != want {
			t.Errorf("FormatSampleRate(%v) = %q, want %q", rate, got, want)
		}
	}
}

func TestProbeTinySampleRateLabelOnThePoint(t *testing.T) {
	got := probeEnv(t)
	frugal.SetProbeClockForTests(func() time.Time { return probeNoon }, func() float64 { return 0 })
	frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.SampleRate = 1e-7 })).Count(nil)
	assertAttrs(t, onlyPoint(t, got.collect(t), probeMetric), map[string]any{"frugal.sample_rate": "1e-7"})
}

func TestRepeatRatioProbeSamplingLabelsItsPoints(t *testing.T) {
	got := probeEnv(t)
	frugal.SetProbeClockForTests(func() time.Time { return probeNoon }, func() float64 { return 0 })
	frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) {
		o.SampleRate = 0.5
	})).RecordString("k")
	point := onlyPoint(t, got.collect(t), "frugal.probe.rank_items_prompt_repeat")
	assertAttrs(t, point, map[string]any{"frugal.sample_rate": "0.5"})
}

func TestProbeOneKindPerName(t *testing.T) {
	t.Run("counter then observe", func(t *testing.T) {
		got := probeEnv(t)
		logs := record(t)
		p := frugal.Probe(validProbe())
		p.Count(map[string]string{"outcome": "hit"})
		p.Observe(5, map[string]string{"outcome": "hit"})
		frugal.Probe(validProbe()).Observe(6, nil)
		p.Count(map[string]string{"outcome": "hit"})
		point := onlyPoint(t, got.collect(t), probeMetric)
		if point.sum != 2 || point.count != 0 {
			t.Errorf("point = %+v, want a counter of 2", point)
		}
		if n := warnCount(logs, "already a counter"); n != 1 {
			t.Errorf("kind warn-once count = %d, want 1", n)
		}
	})
	t.Run("observe then count", func(t *testing.T) {
		got := probeEnv(t)
		logs := record(t)
		p := frugal.Probe(validProbe())
		p.Observe(5, map[string]string{"outcome": "hit"})
		p.Count(map[string]string{"outcome": "hit"})
		point := onlyPoint(t, got.collect(t), probeMetric)
		if point.sum != 5 || point.count != 1 {
			t.Errorf("point = %+v, want a histogram of one sample", point)
		}
		if n := warnCount(logs, "already a histogram"); n != 1 {
			t.Errorf("kind warn-once count = %d, want 1", n)
		}
	})
	t.Run("repeat ratio claims the counter kind", func(t *testing.T) {
		got := probeEnv(t)
		frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) {
			o.Name = probeName
		})).RecordString("k")
		frugal.Probe(validProbe()).Observe(9, nil)
		point := onlyPoint(t, got.collect(t), probeMetric)
		if point.sum != 1 || point.count != 0 {
			t.Errorf("point = %+v, want the repeat counter only", point)
		}
	})
	t.Run("a dropped call claims nothing", func(t *testing.T) {
		got := probeEnv(t)
		p := frugal.Probe(validProbe())
		p.Count(map[string]string{"extra": "x"})
		p.Count(map[string]string{"outcome": "not-declared"})
		p.CountN(nil, -1)
		p.Observe(5, map[string]string{"outcome": "hit"})
		point := onlyPoint(t, got.collect(t), probeMetric)
		if point.count != 1 {
			t.Errorf("point = %+v, want the histogram to have claimed the name", point)
		}
	})
	t.Run("a sampled-out call claims nothing", func(t *testing.T) {
		got := probeEnv(t)
		frugal.SetProbeClockForTests(func() time.Time { return probeNoon }, func() float64 { return 0.99 })
		frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.SampleRate = 0.5 })).Count(nil)
		frugal.Probe(validProbe()).Observe(5, nil)
		point := onlyPoint(t, got.collect(t), probeMetric)
		if point.count != 1 {
			t.Errorf("point = %+v, want the histogram to have claimed the name", point)
		}
	})
	t.Run("unconfigured and expired calls do not claim", func(t *testing.T) {
		got := probeEnv(t)
		t.Setenv("FRUGAL_DISABLED", "1")
		frugal.Probe(validProbe()).Count(nil)
		t.Setenv("FRUGAL_DISABLED", "")
		frugal.ResetProcessConfigForTests()
		expired := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Expires = "2027-01-15" }))
		setProbeNow(time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC))
		expired.Count(nil)
		setProbeNow(probeNoon)
		frugal.Probe(validProbe()).Observe(4, nil)
		point := onlyPoint(t, got.collect(t), probeMetric)
		if point.count != 1 {
			t.Errorf("point = %+v, want the histogram to have claimed the name", point)
		}
	})
}

func TestProbeNeverPanicsAndCountsAnInternalError(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	frugal.SetProbeFailureHookForTests(func() { panic("meter boom") })
	p := frugal.Probe(validProbe())
	h := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Name = "other_probe" }))
	p.Count(map[string]string{"outcome": "hit"})
	h.Observe(1, nil)
	frugal.RepeatRatioProbe(validRepeat()).RecordString("k")

	points := got.collect(t)
	var errs []capturedPoint
	for _, point := range byName(points, frugal.MetricInternalErrors) {
		if point.attrs[frugal.AttrFrugalInternalErrorStage] == frugal.StageProbe {
			errs = append(errs, point)
		}
	}
	if len(errs) != 1 || errs[0].sum != 3 {
		t.Errorf("probe internal errors = %+v, want one point of 3", errs)
	}
	if n := len(logs.containing("probe emission failed")); n != 1 {
		t.Errorf("failure log count = %d, want 1", n)
	}
	if n := probePoints(points); len(n) != 0 {
		t.Errorf("failed emissions recorded %+v", n)
	}
}

func TestProbeSurvivesBrokenInstruments(t *testing.T) {
	setupEnv(t)
	frugal.SetInstrumentsForTests(&frugal.InstrumentsForTests{})
	// A zero instrument set has no provider, so recording panics; it cannot be
	// shut down by the usual reset, so drop it before the reset runs.
	t.Cleanup(func() { frugal.SetInstrumentsForTests(nil) })
	logs := record(t)
	p := frugal.Probe(validProbe())
	p.Count(map[string]string{"outcome": "hit"})
	p.Observe(1, nil)
	frugal.RepeatRatioProbe(validRepeat()).RecordString("k")
	if n := len(logs.containing("probe emission failed")); n != 1 {
		t.Errorf("failure log count = %d, want 1", n)
	}
}

func TestProbeOptionsNeverPanic(t *testing.T) {
	probeEnv(t)
	frugal.Probe(frugal.ProbeOptions{}).Count(nil)
	frugal.RepeatRatioProbe(frugal.RepeatRatioProbeOptions{}).Record(nil)
}

func TestRepeatRatioProbeHitAndMiss(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	r := frugal.RepeatRatioProbe(validRepeat())
	r.RecordString("super-secret-prompt")
	r.RecordString("super-secret-prompt")
	r.RecordString("other-prompt")
	r.Record([]byte("super-secret-prompt"))

	points := got.collect(t)
	const metric = "frugal.probe.rank_items_prompt_repeat"
	hit, _ := probeByOutcome(points, metric, "hit")
	miss, _ := probeByOutcome(points, metric, "miss")
	if hit.sum != 2 || miss.sum != 2 {
		t.Errorf("hit/miss = %v/%v, want 2/2", hit.sum, miss.sum)
	}
	wire := fmt.Sprint(points) + fmt.Sprint(logs.all())
	if strings.Contains(wire, "super-secret-prompt") || strings.Contains(wire, "other-prompt") {
		t.Error("key material reached a point or the debug channel")
	}
	for _, point := range byName(points, metric) {
		assertAttrs(t, point, map[string]any{"frugal.hypothesis_id": probeHyp})
		if len(point.attrs) != 6 {
			t.Errorf("attributes = %v, want exactly six (no key digest)", point.attrs)
		}
	}
}

func TestRepeatRatioProbeWindowIsSlidingFromTheLastSighting(t *testing.T) {
	got := probeEnv(t)
	r := frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) {
		o.WindowSeconds = 60
	}))
	now := probeNoon
	frugal.SetProbeClockForTests(func() time.Time { return now }, nil)
	r.RecordString("k")
	now = now.Add(30 * time.Second)
	r.RecordString("k")
	// 61s after the first sighting but 31s after the renewing one: a hit only
	// if the window slides.
	now = now.Add(31 * time.Second)
	r.RecordString("k")
	// Exactly on the window edge from the last sighting is a miss.
	now = now.Add(60 * time.Second)
	r.RecordString("k")

	points := got.collect(t)
	const metric = "frugal.probe.rank_items_prompt_repeat"
	hit, _ := probeByOutcome(points, metric, "hit")
	miss, _ := probeByOutcome(points, metric, "miss")
	if hit.sum != 2 || miss.sum != 2 {
		t.Errorf("hit/miss = %v/%v, want 2/2", hit.sum, miss.sum)
	}
}

func TestRepeatRatioProbeHugeWindowIsClamped(t *testing.T) {
	got := probeEnv(t)
	r := frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) {
		o.WindowSeconds = 1e12 // past the int64 nanosecond range
	}))
	r.RecordString("k")
	r.RecordString("k")
	points := got.collect(t)
	const metric = "frugal.probe.rank_items_prompt_repeat"
	hit, _ := probeByOutcome(points, metric, "hit")
	miss, _ := probeByOutcome(points, metric, "miss")
	if hit.sum != 1 || miss.sum != 1 {
		t.Errorf("hit/miss = %v/%v, want 1/1", hit.sum, miss.sum)
	}
}

func TestRepeatRatioProbeMaxKeysEvictsTheOldest(t *testing.T) {
	got := probeEnv(t)
	r := frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) { o.MaxKeys = 2 }))
	for _, key := range []string{"a", "b", "c", "a", "c"} {
		r.RecordString(key)
	}
	points := got.collect(t)
	const metric = "frugal.probe.rank_items_prompt_repeat"
	hit, _ := probeByOutcome(points, metric, "hit")
	miss, _ := probeByOutcome(points, metric, "miss")
	if hit.sum != 1 || miss.sum != 4 {
		t.Errorf("hit/miss = %v/%v, want 1/4", hit.sum, miss.sum)
	}
	if n := frugal.ProbeKeySetSize(r); n != 2 {
		t.Errorf("key set size = %d, want 2", n)
	}
}

func TestRepeatRatioProbeEvictsExpiredEntries(t *testing.T) {
	probeEnv(t)
	r := frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) {
		o.WindowSeconds = 10
		o.MaxKeys = 1000
	}))
	now := probeNoon
	frugal.SetProbeClockForTests(func() time.Time { return now }, nil)
	for _, key := range []string{"a", "b", "c"} {
		r.RecordString(key)
	}
	now = now.Add(11 * time.Second)
	r.RecordString("d")
	if n := frugal.ProbeKeySetSize(r); n != 1 {
		t.Errorf("key set size = %d, want 1 after the window passed", n)
	}
}

func TestRepeatRatioProbeInvalidOptionsGiveANoOp(t *testing.T) {
	got := probeEnv(t)
	cases := map[string]func(*frugal.RepeatRatioProbeOptions){
		"zero window":       func(o *frugal.RepeatRatioProbeOptions) { o.WindowSeconds = 0 },
		"negative window":   func(o *frugal.RepeatRatioProbeOptions) { o.WindowSeconds = -1 },
		"NaN window":        func(o *frugal.RepeatRatioProbeOptions) { o.WindowSeconds = nan() },
		"infinite window":   func(o *frugal.RepeatRatioProbeOptions) { o.WindowSeconds = 1 / zeroFloat() },
		"zero max keys":     func(o *frugal.RepeatRatioProbeOptions) { o.MaxKeys = 0 },
		"negative max keys": func(o *frugal.RepeatRatioProbeOptions) { o.MaxKeys = -3 },
		"max keys too big":  func(o *frugal.RepeatRatioProbeOptions) { o.MaxKeys = 1_000_001 },
		"bad name":          func(o *frugal.RepeatRatioProbeOptions) { o.Name = "BAD" },
		"bad hypothesis":    func(o *frugal.RepeatRatioProbeOptions) { o.HypothesisID = "nope" },
		"bad expiry":        func(o *frugal.RepeatRatioProbeOptions) { o.Expires = "nope" },
		"bad sample rate":   func(o *frugal.RepeatRatioProbeOptions) { o.SampleRate = 2 },
	}
	for label, patch := range cases {
		r := frugal.RepeatRatioProbe(validRepeat(patch))
		if r == nil {
			t.Fatalf("%s: nil handle", label)
		}
		r.RecordString("x")
	}
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("recorded %+v, want nothing", n)
	}
	// The limits themselves are valid.
	frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) { o.MaxKeys = 1_000_000 })).RecordString("x")
	if n := len(probePoints(got.collect(t))); n != 1 {
		t.Errorf("points at the maxKeys limit = %d, want 1", n)
	}
}

func TestRepeatRatioProbeIsANoOpAfterExpiryAndLeavesTheSetAlone(t *testing.T) {
	got := probeEnv(t)
	logs := record(t)
	r := frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) { o.Expires = "2027-01-15" }))
	setProbeNow(time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC))
	r.RecordString("x")
	r.RecordString("x")
	if n := probePoints(got.collect(t)); len(n) != 0 {
		t.Errorf("recorded %+v, want nothing", n)
	}
	if n := frugal.ProbeKeySetSize(r); n != 0 {
		t.Errorf("key set size = %d, want 0 (expired Record must not touch the set)", n)
	}
	if n := warnCount(logs, "expired"); n != 1 {
		t.Errorf("expired warn-once count = %d, want 1", n)
	}
}

func TestRepeatRatioProbeSamplingThinsPointsButTheSetStillUpdates(t *testing.T) {
	got := probeEnv(t)
	draws := []float64{0.9, 0.1}
	frugal.SetProbeClockForTests(func() time.Time { return probeNoon }, func() float64 {
		d := draws[0]
		draws = draws[1:]
		return d
	})
	r := frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) { o.SampleRate = 0.5 }))
	r.RecordString("k")
	r.RecordString("k")
	points := got.collect(t)
	const metric = "frugal.probe.rank_items_prompt_repeat"
	if _, ok := probeByOutcome(points, metric, "miss"); ok {
		t.Error("the sampled-out miss was recorded")
	}
	if hit, ok := probeByOutcome(points, metric, "hit"); !ok || hit.sum != 1 {
		t.Errorf("hit = %+v (found=%v), want one hit from the second call", hit, ok)
	}
}

func TestRepeatRatioProbeIsSafeForConcurrentUse(t *testing.T) {
	probeEnv(t)
	r := frugal.RepeatRatioProbe(validRepeat(func(o *frugal.RepeatRatioProbeOptions) { o.MaxKeys = 10 }))
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				r.RecordString(fmt.Sprintf("key-%d-%d", worker, i%25))
			}
		}()
	}
	wg.Wait()
	if n := frugal.ProbeKeySetSize(r); n > 10 {
		t.Errorf("key set size = %d, want at most 10", n)
	}
}

// TestProbeConcurrentCountObserveAndProviderSwap drives distinct names and one
// shared name (counted by even workers, observed by odd ones) from several
// goroutines while one swaps the provider, and checks that nothing panics and
// each name ends up under exactly one kind.
func TestProbeConcurrentCountObserveAndProviderSwap(t *testing.T) {
	first := probeEnv(t)
	config := mustLoad(t)
	var mu sync.Mutex
	captures := []*capture{first}

	const workers = 8
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			own := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) {
				o.Name = fmt.Sprintf("conc_name_%d", worker)
			}))
			shared := frugal.Probe(validProbe(func(o *frugal.ProbeOptions) { o.Name = "conc_shared" }))
			for i := 0; i < 100; i++ {
				if worker%2 == 0 {
					own.Count(map[string]string{"outcome": "hit"})
				} else {
					own.Observe(float64(i), map[string]string{"outcome": "hit"})
				}
				if worker%2 == 0 {
					shared.Count(map[string]string{"outcome": "miss"})
				} else {
					shared.Observe(float64(i), map[string]string{"outcome": "miss"})
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		next, _ := newCapture(t, config)
		mu.Lock()
		captures = append(captures, next)
		mu.Unlock()
	}()
	wg.Wait()

	kinds := map[string]map[string]bool{}
	for _, c := range captures {
		for _, point := range probePoints(c.collect(t)) {
			kind := "counter"
			if point.count > 0 {
				kind = "histogram"
			}
			if kinds[point.name] == nil {
				kinds[point.name] = map[string]bool{}
			}
			kinds[point.name][kind] = true
		}
	}
	for name, seen := range kinds {
		if len(seen) != 1 {
			t.Errorf("%s recorded under kinds %v, want exactly one", name, seen)
		}
	}
	if len(kinds["frugal.probe.conc_shared"]) == 0 {
		t.Error("the shared name recorded nothing")
	}
}
