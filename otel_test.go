package frugal_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// baseAttrs is a minimal stand-in for the per-call attribute set the emission
// layer will assemble in the next milestone.
func baseAttrs() []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String(frugal.AttrGenAISystem, frugal.ProviderOpenAI),
		attribute.String(frugal.AttrGenAIRequestModel, "gpt-4o"),
	}
}

func TestOtelInstrumentScopeAndResource(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig())

	frugal.EmitForTests(built, frugal.MetricCalls, 1, baseAttrs())

	scopes := captured.scopes(t)
	if len(scopes) != 1 {
		t.Fatalf("scopes = %v, want exactly one", scopes)
	}
	if scopes[0].name != "frugal-metrics" {
		t.Errorf("scope name = %q, want %q", scopes[0].name, "frugal-metrics")
	}
	if scopes[0].version != frugal.Version {
		t.Errorf("scope version = %q, want %q", scopes[0].version, frugal.Version)
	}

	resource := captured.resource(t)
	if got := resource["service.name"]; got != "frugal-metrics-test-customer" {
		t.Errorf("service.name = %v, want frugal-metrics-test-customer", got)
	}
	if got := resource[frugal.AttrFrugalProjectID]; got != "test-project" {
		t.Errorf("%s = %v, want test-project", frugal.AttrFrugalProjectID, got)
	}
	if got := resource[frugal.AttrFrugalCustomerID]; got != "test-customer" {
		t.Errorf("%s = %v, want test-customer", frugal.AttrFrugalCustomerID, got)
	}
}

// TestOtelResourceWithoutCustomerID covers the flat service name: server-side
// Frugal identifies the customer from the API key, so a missing customer id is
// expected rather than exceptional.
func TestOtelResourceWithoutCustomerID(t *testing.T) {
	resetState(t)
	config := testConfig()
	config.CustomerID = ""
	captured, built := newCapture(t, config)

	frugal.EmitForTests(built, frugal.MetricCalls, 1, baseAttrs())

	resource := captured.resource(t)
	if got := resource["service.name"]; got != "frugal-metrics" {
		t.Errorf("service.name = %v, want frugal-metrics", got)
	}
	if _, present := resource[frugal.AttrFrugalCustomerID]; present {
		t.Errorf("%s must be omitted when unconfigured", frugal.AttrFrugalCustomerID)
	}
}

// TestOtelDurationHistogramUsesLLMBuckets proves the View reached the
// instrument. OTel's defaults would put every LLM call in one bucket and make
// every call site report the same latency quantiles.
func TestOtelDurationHistogramUsesLLMBuckets(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig())

	frugal.EmitForTests(built, frugal.MetricOperationDuration, 1.25, baseAttrs())

	points := byName(captured.collect(t), frugal.MetricOperationDuration)
	if len(points) != 1 {
		t.Fatalf("points = %d, want 1", len(points))
	}
	if !slices.Equal(points[0].bounds, frugal.DurationBuckets()) {
		t.Errorf("bounds = %v, want %v", points[0].bounds, frugal.DurationBuckets())
	}
	if points[0].sum != 1.25 || points[0].count != 1 {
		t.Errorf("sum/count = %v/%v, want 1.25/1", points[0].sum, points[0].count)
	}
}

// TestOtelExplicitBucketViewsApply proves each explicit-bucket View reached
// its instrument, and that no View leaks onto another histogram: each one
// carries exactly its own boundaries.
func TestOtelExplicitBucketViewsApply(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig())

	cases := []struct {
		name  string
		value float64
		want  []float64
	}{
		{frugal.MetricOperationDuration, 1.25, frugal.OperationDurationBoundaries[:]},
		{frugal.MetricAgentTurns, 3, frugal.AgentTurnBuckets()},
		{frugal.MetricOutputCapUtilization, 0.97, frugal.OutputCapUtilizationBoundaries[:]},
		{frugal.MetricTokenUsage, 150000, frugal.TokenUsageBoundaries[:]},
	}
	for _, tc := range cases {
		frugal.EmitForTests(built, tc.name, tc.value, baseAttrs())
	}

	points := captured.collect(t)
	for _, tc := range cases {
		point := onlyPoint(t, points, tc.name)
		if !slices.Equal(point.bounds, tc.want) {
			t.Errorf("%s bounds = %v, want %v", tc.name, point.bounds, tc.want)
		}
	}
	if !slices.Equal(frugal.OutputCapUtilizationBuckets(), frugal.OutputCapUtilizationBoundaries[:]) ||
		!slices.Equal(frugal.TokenUsageBuckets(), frugal.TokenUsageBoundaries[:]) ||
		!slices.Equal(frugal.DurationBuckets(), frugal.OperationDurationBoundaries[:]) {
		t.Error("a view's boundaries drifted from the exported semconv arrays")
	}
	// History depth keeps OTel's default aggregation, as in the Node SDK.
	frugal.EmitForTests(built, frugal.MetricHistoryDepth, 4, baseAttrs())
	depth := onlyPoint(t, captured.collect(t), frugal.MetricHistoryDepth)
	for _, tc := range cases {
		if slices.Equal(depth.bounds, tc.want) {
			t.Errorf("history depth picked up the %s boundaries", tc.name)
		}
	}
}

// TestOtelBucketViewsOnRealCalls checks the token-usage and cap-utilization
// views reach the points a real StartAICall records.
func TestOtelBucketViewsOnRealCalls(t *testing.T) {
	captured := trackEnv(t)

	frugal.StartAICall(frugal.CallInfo{MaxTokens: 100}).End(
		frugal.WithInputTokens(150000),
		frugal.WithOutputTokens(97),
	)

	points := captured.collect(t)
	if got := tokenPoint(t, points, frugal.TokenInput).bounds; !slices.Equal(got, frugal.TokenUsageBoundaries[:]) {
		t.Errorf("token usage bounds = %v", got)
	}
	if got := onlyPoint(t, points, frugal.MetricOutputCapUtilization).bounds; !slices.Equal(got, frugal.OutputCapUtilizationBoundaries[:]) {
		t.Errorf("cap utilization bounds = %v", got)
	}
}

// TestFanoutEmitsBaseSeriesPlusOnePerComponent locks the shape the platform
// queries: the base series carries NO component label, so the project total is
// readable without double counting the per-component series.
func TestFanoutEmitsBaseSeriesPlusOnePerComponent(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig("ai-handler", "reco"))

	frugal.EmitForTests(built, frugal.MetricCalls, 1, baseAttrs())

	points := byName(captured.collect(t), frugal.MetricCalls)
	if len(points) != 3 {
		t.Fatalf("points = %d, want 3 (base + 2 components)", len(points))
	}
	components := componentsOf(points)
	slices.Sort(components)
	if want := []string{"", "ai-handler", "reco"}; !slices.Equal(components, want) {
		t.Errorf("components = %v, want %v", components, want)
	}
	for _, point := range points {
		if point.sum != 1 {
			t.Errorf("component %v: sum = %v, want 1", point.attrs[frugal.AttrFrugalComponent], point.sum)
		}
		if got := point.attrs[frugal.AttrGenAIRequestModel]; got != "gpt-4o" {
			t.Errorf("fan-out dropped a base attribute: %s = %v",
				frugal.AttrGenAIRequestModel, got)
		}
	}
}

// TestFanoutAppliesToHistogramsToo covers the histogram half of the fan-out.
func TestFanoutAppliesToHistogramsToo(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig("ai-handler"))

	frugal.EmitForTests(built, frugal.MetricOperationDuration, 0.5, baseAttrs())

	points := byName(captured.collect(t), frugal.MetricOperationDuration)
	if len(points) != 2 {
		t.Fatalf("points = %d, want 2 (base + 1 component)", len(points))
	}
	for _, point := range points {
		if point.count != 1 || point.sum != 0.5 {
			t.Errorf("point %v: sum/count = %v/%v, want 0.5/1", point.attrs, point.sum, point.count)
		}
	}
}

// TestFanoutExcludesInternalErrors keeps the SDK's self-observability counter a
// process-level diagnostic: fanning it out would multiply one instrumentation
// bug across every configured component.
func TestFanoutExcludesInternalErrors(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig("ai-handler", "reco"))

	frugal.EmitForTests(built, frugal.MetricInternalErrors, 1, []attribute.KeyValue{
		attribute.String(frugal.AttrFrugalInternalErrorStage, frugal.StageEmission),
	})

	points := byName(captured.collect(t), frugal.MetricInternalErrors)
	if len(points) != 1 {
		t.Fatalf("points = %d, want exactly 1 (no fan-out)", len(points))
	}
	if _, present := points[0].attrs[frugal.AttrFrugalComponent]; present {
		t.Errorf("internal_errors carried %s", frugal.AttrFrugalComponent)
	}
}

// TestFanoutDisabledWithoutComponents is the default deployment shape.
func TestFanoutDisabledWithoutComponents(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig())

	frugal.EmitForTests(built, frugal.MetricCalls, 1, baseAttrs())
	frugal.EmitForTests(built, frugal.MetricErrors, 1, baseAttrs())

	for _, name := range []string{frugal.MetricCalls, frugal.MetricErrors} {
		points := byName(captured.collect(t), name)
		if len(points) != 1 {
			t.Errorf("%s: points = %d, want 1", name, len(points))
		}
	}
}

// errExport is the failure a fake exporter returns.
var errExport = errors.New("upstream refused the batch")

// fakeExporter returns a scripted sequence of results, so the health wrapper's
// edge detection can be driven deterministically.
type fakeExporter struct {
	results []error
	calls   int
}

func (f *fakeExporter) Temporality(kind sdkmetric.InstrumentKind) metricdata.Temporality {
	return sdkmetric.DefaultTemporalitySelector(kind)
}

func (f *fakeExporter) Aggregation(kind sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(kind)
}

func (f *fakeExporter) Export(context.Context, *metricdata.ResourceMetrics) error {
	if f.calls >= len(f.results) {
		f.calls++
		return nil
	}
	result := f.results[f.calls]
	f.calls++
	return result
}

func (f *fakeExporter) ForceFlush(context.Context) error { return nil }
func (f *fakeExporter) Shutdown(context.Context) error   { return nil }

// TestHealthWrapperEmitsOnFailureEdgeAndRearms locks the de-duplication rule: a
// diagnostic on the FIRST failure of a run, silence for the rest of that run,
// and re-arming on the next success. A retrying reader would otherwise either
// spam once per export tick or stay silent forever.
func TestHealthWrapperEmitsOnFailureEdgeAndRearms(t *testing.T) {
	resetState(t)
	recorded := record(t)

	inner := &fakeExporter{results: []error{errExport, errExport, nil, errExport}}
	exporter := frugal.WrapExporterForHealth(inner)
	ctx := context.Background()
	data := &metricdata.ResourceMetrics{}

	for index, wantErr := range []bool{true, true, false, true} {
		err := exporter.Export(ctx, data)
		if gotErr := err != nil; gotErr != wantErr {
			t.Fatalf("export %d: error = %v, want error = %v", index, err, wantErr)
		}
	}

	failures := recorded.containing("metric export failing")
	if len(failures) != 2 {
		t.Errorf("diagnostics = %d (%v), want 2 (one per failure run)", len(failures), failures)
	}
	for _, entry := range recorded.all() {
		if entry.message == "metric export failing" && entry.level != frugal.LevelError {
			t.Errorf("level = %q, want %q", entry.level, frugal.LevelError)
		}
	}
}

// TestHealthWrapperStaysSilentWhileHealthy is the negative case.
func TestHealthWrapperStaysSilentWhileHealthy(t *testing.T) {
	resetState(t)
	recorded := record(t)

	exporter := frugal.WrapExporterForHealth(&fakeExporter{})
	for range 5 {
		if err := exporter.Export(context.Background(), &metricdata.ResourceMetrics{}); err != nil {
			t.Fatalf("Export() error = %v", err)
		}
	}

	if failures := recorded.containing("metric export failing"); len(failures) != 0 {
		t.Errorf("diagnostics = %v, want none", failures)
	}
}

// TestHealthWrapperDelegates checks the pass-through half of the wrapper:
// aggregation is delegated, temporality is pinned to the Frugal selector.
func TestHealthWrapperDelegates(t *testing.T) {
	resetState(t)
	inner := &fakeExporter{}
	exporter := frugal.WrapExporterForHealth(inner)

	kind := sdkmetric.InstrumentKindCounter
	// Temporality is the one thing it must NOT delegate: the wrapper pins the
	// Frugal selector (delta for counters) over the inner exporter's cumulative.
	if inner.Temporality(kind) == frugal.FrugalTemporality(kind) {
		t.Fatalf("fixture invalid: inner temporality already equals the pinned one")
	}
	if got, want := exporter.Temporality(kind), frugal.FrugalTemporality(kind); got != want {
		t.Errorf("Temporality = %v, want pinned %v", got, want)
	}
	if got, want := exporter.Aggregation(kind), inner.Aggregation(kind); got != want {
		t.Errorf("Aggregation = %v, want %v", got, want)
	}
	if err := exporter.ForceFlush(context.Background()); err != nil {
		t.Errorf("ForceFlush() error = %v", err)
	}
	if err := exporter.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown() error = %v", err)
	}
}

// TestOtelConsoleExporterFallback covers the explicit "print metrics instead of
// shipping them" request FRUGAL_METRICS_EXPORTER=console expresses.
func TestOtelConsoleExporterFallback(t *testing.T) {
	resetState(t)
	recorded := record(t)

	config := testConfig()
	config.UseConsoleExporter = true

	exporter, err := frugal.BuildExporter(context.Background(), config)
	if err != nil {
		t.Fatalf("BuildExporter() error = %v", err)
	}
	if exporter == nil {
		t.Fatal("BuildExporter() = nil")
	}
	t.Cleanup(func() { _ = exporter.Shutdown(context.Background()) })

	if notices := recorded.containing("console exporter"); len(notices) != 1 {
		t.Errorf("console-exporter notices = %v, want exactly one", notices)
	}
}

// TestOtelExporterUsesConfiguredEndpoint builds the real OTLP exporter. Nothing
// is sent — the exporter connects lazily — but a malformed endpoint or header
// map would fail here.
func TestOtelExporterUsesConfiguredEndpoint(t *testing.T) {
	resetState(t)

	config := testConfig()
	config.OTLPEndpoint = frugal.DefaultOTLPEndpoint
	config.OTLPHeaderMap = map[string]string{"Authorization": "Bearer test-key"}

	exporter, err := frugal.BuildExporter(context.Background(), config)
	if err != nil {
		t.Fatalf("BuildExporter() error = %v", err)
	}
	t.Cleanup(func() { _ = exporter.Shutdown(context.Background()) })
}

// TestOtelShutdownDropsInstrumentsAndRebuilds covers the lazy-singleton
// lifecycle: one build while cached, nothing left after shutdown, and a fresh
// build on the next use.
func TestOtelShutdownDropsInstrumentsAndRebuilds(t *testing.T) {
	resetState(t)
	config := testConfig()
	config.UseConsoleExporter = true
	t.Cleanup(frugal.ResetInstrumentsForTests)

	first, err := frugal.GetInstruments(config)
	if err != nil {
		t.Fatalf("GetInstruments() error = %v", err)
	}
	again, err := frugal.GetInstruments(config)
	if err != nil {
		t.Fatalf("GetInstruments() error = %v", err)
	}
	if first != again {
		t.Error("GetInstruments rebuilt instead of returning the cached instruments")
	}

	if err := frugal.ShutdownMetrics(context.Background()); err != nil {
		t.Fatalf("ShutdownMetrics() error = %v", err)
	}
	if frugal.CurrentInstruments() != nil {
		t.Fatal("shutdown left the instrument singleton in place")
	}

	rebuilt, err := frugal.GetInstruments(config)
	if err != nil {
		t.Fatalf("GetInstruments() after shutdown error = %v", err)
	}
	if rebuilt == first {
		t.Error("GetInstruments returned the shut-down instruments")
	}
}

// TestOtelFlushAndShutdownWhenUninitialized covers the no-op contract: an app
// that never made an AI call can still defer Shutdown safely.
func TestOtelFlushAndShutdownWhenUninitialized(t *testing.T) {
	resetState(t)

	if err := frugal.FlushMetrics(context.Background()); err != nil {
		t.Errorf("FlushMetrics() error = %v", err)
	}
	if err := frugal.ShutdownMetrics(context.Background()); err != nil {
		t.Errorf("ShutdownMetrics() error = %v", err)
	}
	if err := frugal.ShutdownMetrics(context.Background()); err != nil {
		t.Errorf("second ShutdownMetrics() error = %v", err)
	}
}

// TestOtelFlushExportsRecordedPoints checks the flush path against a real
// reader.
func TestOtelFlushExportsRecordedPoints(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig())

	frugal.EmitForTests(built, frugal.MetricCalls, 1, baseAttrs())
	if err := frugal.FlushMetrics(context.Background()); err != nil {
		t.Fatalf("FlushMetrics() error = %v", err)
	}

	if points := byName(captured.collect(t), frugal.MetricCalls); len(points) != 1 {
		t.Errorf("points = %d, want 1", len(points))
	}
}

// TestOtelSafeCallRecordsPanicAsInternalError covers safe.go's whole contract:
// the panic is swallowed, reported once on the debug channel, and turned into an
// internal_errors point tagged with the emission stage.
func TestOtelSafeCallRecordsPanicAsInternalError(t *testing.T) {
	resetState(t)
	recorded := record(t)
	config := testConfig()
	captured, _ := newCapture(t, config)

	frugal.SafeCall(config, func() { panic(errors.New("emission blew up")) })

	points := byName(captured.collect(t), frugal.MetricInternalErrors)
	if len(points) != 1 {
		t.Fatalf("internal_errors points = %d, want 1", len(points))
	}
	if got := points[0].attrs[frugal.AttrFrugalInternalErrorStage]; got != frugal.StageEmission {
		t.Errorf("%s = %v, want %q", frugal.AttrFrugalInternalErrorStage, got, frugal.StageEmission)
	}
	// Project-scoped queries filter on the point labels, so the emission stage
	// carries the identity like every other stage.
	assertAttrs(t, points[0], map[string]any{
		frugal.AttrFrugalProjectID:  "test-project",
		frugal.AttrFrugalCustomerID: "test-customer",
	})
	assertNoAttr(t, points[0], frugal.AttrFrugalCustomLabel)
	if got := points[0].attrs[frugal.AttrFrugalInternalErrorType]; got != "*errors.errorString" {
		t.Errorf("%s = %v, want the Go type of the recovered value",
			frugal.AttrFrugalInternalErrorType, got)
	}

	failures := recorded.containing("metric emission failed")
	if len(failures) != 1 {
		t.Fatalf("diagnostics = %v, want exactly one", failures)
	}

	// The once-key means a second failure stays quiet on the debug channel but
	// still counts on the metric.
	frugal.SafeCall(config, func() { panic("a string this time") })
	if failures := recorded.containing("metric emission failed"); len(failures) != 1 {
		t.Errorf("diagnostics = %v, want the once-key to suppress the second", failures)
	}
	points = byName(captured.collect(t), frugal.MetricInternalErrors)
	if len(points) != 2 {
		t.Errorf("internal_errors series = %d, want 2 (one per recovered type)", len(points))
	}
}

// TestOtelSafeCallWithoutInstruments proves the failure path never forces the
// meter provider up: a broken emission in a process that never initialized must
// not turn into an exporting one.
func TestOtelSafeCallWithoutInstruments(t *testing.T) {
	resetState(t)
	recorded := record(t)

	frugal.SafeCall(testConfig(), func() { panic("no instruments yet") })

	if frugal.CurrentInstruments() != nil {
		t.Error("the failure path initialized the meter provider")
	}
	if failures := recorded.containing("metric emission failed"); len(failures) != 1 {
		t.Errorf("diagnostics = %v, want exactly one", failures)
	}
}

// TestOtelSafeCallDoesNotPropagatePanic is the promise the whole SDK rests on.
func TestOtelSafeCallDoesNotPropagatePanic(t *testing.T) {
	resetState(t)
	ran := false

	frugal.SafeCall(nil, func() { panic("boom") })
	frugal.SafeCall(nil, func() { ran = true })

	if !ran {
		t.Error("SafeCall stopped running functions after a panic")
	}
}
