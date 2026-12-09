package frugal_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// otelOverflowAttr is the attribute OTel stamps on the single merged series it
// creates once an instrument exceeds its cardinality limit.
const otelOverflowAttr = "otel.metric.overflow"

// otelDefaultCardinalityLimit is OTel Go's built-in per-instrument limit, the
// one FRUGAL_MAX_SERIES_PER_INSTRUMENT exists to lift.
const otelDefaultCardinalityLimit = 2000

// emitDistinctCalls records n frugal.gen_ai.calls points, each with a distinct
// attribute set.
func emitDistinctCalls(built *frugal.InstrumentsForTests, n int) {
	for index := range n {
		frugal.EmitForTests(built, frugal.MetricCalls, 1, []attribute.KeyValue{
			attribute.String(frugal.AttrFrugalCallerFunction, fmt.Sprintf("site%d", index)),
		})
	}
}

// overflowPoints returns the points OTel merged into its overflow series.
func overflowPoints(points []capturedPoint) []capturedPoint {
	var out []capturedPoint
	for _, point := range points {
		if _, ok := point.attrs[otelOverflowAttr]; ok {
			out = append(out, point)
		}
	}
	return out
}

func TestMaxSeriesPerInstrument(t *testing.T) {
	// The headline fix: at the SDK default, a busy service well past OTel's
	// own 2000 limit keeps every attribute set instead of collapsing into one
	// label-less overflow series.
	t.Run("DefaultLiftsOTelLimit", func(t *testing.T) {
		resetState(t)
		config := testConfig()
		config.MaxSeriesPerInstrument = frugal.DefaultMaxSeriesPerInstrument
		captured, built := newCapture(t, config)

		const distinct = otelDefaultCardinalityLimit + 500
		emitDistinctCalls(built, distinct)

		points := byName(captured.collect(t), frugal.MetricCalls)
		if got := overflowPoints(points); len(got) != 0 {
			t.Fatalf("found %d %s points at the default limit, want none", len(got), otelOverflowAttr)
		}
		if len(points) != distinct {
			t.Errorf("calls points = %d, want %d (one per distinct attribute set)", len(points), distinct)
		}
	})

	t.Run("DefaultIsLoadedFromConfig", func(t *testing.T) {
		setupEnv(t)
		if got := mustLoad(t).MaxSeriesPerInstrument; got != frugal.DefaultMaxSeriesPerInstrument {
			t.Errorf("MaxSeriesPerInstrument = %d, want %d", got, frugal.DefaultMaxSeriesPerInstrument)
		}
		if frugal.DefaultMaxSeriesPerInstrument != 50000 {
			t.Errorf("DefaultMaxSeriesPerInstrument = %d, want 50000 (sibling parity)",
				frugal.DefaultMaxSeriesPerInstrument)
		}
	})

	t.Run("EnvOverride", func(t *testing.T) {
		setupEnv(t)
		t.Setenv("FRUGAL_MAX_SERIES_PER_INSTRUMENT", "1234")
		if got := mustLoad(t).MaxSeriesPerInstrument; got != 1234 {
			t.Errorf("MaxSeriesPerInstrument = %d, want 1234", got)
		}
	})

	t.Run("ZeroIsUnlimited", func(t *testing.T) {
		setupEnv(t)
		rec := record(t)
		t.Setenv("FRUGAL_MAX_SERIES_PER_INSTRUMENT", "0")
		config := mustLoad(t)
		if config.MaxSeriesPerInstrument != 0 {
			t.Fatalf("MaxSeriesPerInstrument = %d, want 0", config.MaxSeriesPerInstrument)
		}
		if got := rec.containing("could not parse"); len(got) != 0 {
			t.Errorf("0 warned %q, want silence", got)
		}

		captured, built := newCapture(t, config)
		const distinct = otelDefaultCardinalityLimit + 500
		emitDistinctCalls(built, distinct)

		points := byName(captured.collect(t), frugal.MetricCalls)
		if got := overflowPoints(points); len(got) != 0 {
			t.Fatalf("found %d %s points with no limit, want none", len(got), otelOverflowAttr)
		}
		if len(points) != distinct {
			t.Errorf("calls points = %d, want %d", len(points), distinct)
		}
	})

	t.Run("SmallValueOverflows", func(t *testing.T) {
		resetState(t)
		config := testConfig()
		config.MaxSeriesPerInstrument = 5
		captured, built := newCapture(t, config)

		emitDistinctCalls(built, 20)

		points := byName(captured.collect(t), frugal.MetricCalls)
		overflow := overflowPoints(points)
		if len(overflow) != 1 {
			t.Fatalf("overflow points = %d, want 1", len(overflow))
		}
		// OTel keeps limit-1 real sets and reserves the last slot for overflow.
		if len(points) != config.MaxSeriesPerInstrument {
			t.Errorf("calls points = %d, want %d", len(points), config.MaxSeriesPerInstrument)
		}
		var total float64
		for _, point := range points {
			total += point.sum
		}
		if total != 20 {
			t.Errorf("summed calls = %v, want 20 (overflow must not lose counts)", total)
		}
	})
}

// overflowSeriesLimit is small enough to overflow quickly while still leaving
// internal_errors room for one point per overflowing instrument (OTel keeps
// limit-1 real attribute sets).
const overflowSeriesLimit = 3

// overflowingInstruments builds instruments over a ManualReader with a tiny
// series limit and drives frugal.gen_ai.calls and the duration histogram past
// it. Nothing is installed as the SDK singleton.
func overflowingInstruments(t *testing.T) (*sdkmetric.ManualReader, *frugal.InstrumentsForTests) {
	t.Helper()
	config := testConfig()
	config.MaxSeriesPerInstrument = overflowSeriesLimit
	reader := sdkmetric.NewManualReader()
	built, err := frugal.BuildFromReader(config, reader)
	if err != nil {
		t.Fatalf("BuildFromReader() error = %v", err)
	}
	t.Cleanup(func() { _ = reader.Shutdown(context.Background()) })

	emitDistinctCalls(built, 2*overflowSeriesLimit)
	for index := range 2 * overflowSeriesLimit {
		frugal.EmitForTests(built, frugal.MetricOperationDuration, 0.5, []attribute.KeyValue{
			attribute.String(frugal.AttrFrugalCallerFunction, fmt.Sprintf("site%d", index)),
		})
	}
	return reader, built
}

// collectRaw collects the reader's current data without flattening it.
func collectRaw(t *testing.T, reader *sdkmetric.ManualReader) *metricdata.ResourceMetrics {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	return &data
}

// collectFlat collects and flattens the reader's current data.
func collectFlat(t *testing.T, reader *sdkmetric.ManualReader) []capturedPoint {
	t.Helper()
	return (&capture{reader: reader}).collect(t)
}

// overflowHits returns the internal_errors points for the overflow stage,
// keyed by the instrument they name.
func overflowHits(points []capturedPoint) map[string]capturedPoint {
	out := make(map[string]capturedPoint)
	for _, point := range byName(points, frugal.MetricInternalErrors) {
		if point.attrs[frugal.AttrFrugalInternalErrorStage] != frugal.StageOTelCardinalityOverflow {
			continue
		}
		name, _ := point.attrs[frugal.AttrFrugalInstrument].(string)
		out[name] = point
	}
	return out
}

func TestOverflowDetectionScan(t *testing.T) {
	overflow := attribute.NewSet(attribute.Bool("otel.metric.overflow", true))
	plain := attribute.NewSet(attribute.String("k", "v"))
	data := &metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{
		{Metrics: []metricdata.Metrics{
			{Name: "sum", Data: metricdata.Sum[int64]{DataPoints: []metricdata.DataPoint[int64]{
				{Attributes: plain}, {Attributes: overflow},
			}}},
			{Name: "clean", Data: metricdata.Sum[float64]{DataPoints: []metricdata.DataPoint[float64]{
				{Attributes: plain},
			}}},
			{Name: "gauge", Data: metricdata.Gauge[float64]{DataPoints: []metricdata.DataPoint[float64]{
				{Attributes: overflow},
			}}},
		}},
		{Metrics: []metricdata.Metrics{
			{Name: "hist", Data: metricdata.Histogram[int64]{DataPoints: []metricdata.HistogramDataPoint[int64]{
				{Attributes: overflow},
			}}},
			{Name: "exp", Data: metricdata.ExponentialHistogram[float64]{
				DataPoints: []metricdata.ExponentialHistogramDataPoint[float64]{{Attributes: overflow}},
			}},
			// A repeat of an already-found name is reported once.
			{Name: "sum", Data: metricdata.Gauge[int64]{DataPoints: []metricdata.DataPoint[int64]{
				{Attributes: overflow},
			}}},
			{Name: "summary", Data: metricdata.Summary{}},
			{Name: "nil-data"},
		}},
	}}

	want := []string{"sum", "gauge", "hist", "exp"}
	if got := frugal.ScanForOverflow(data); !slices.Equal(got, want) {
		t.Errorf("ScanForOverflow = %v, want %v", got, want)
	}
	if got := frugal.ScanForOverflow(nil); len(got) != 0 {
		t.Errorf("ScanForOverflow(nil) = %v, want none", got)
	}
	if got := frugal.ScanForOverflow(&metricdata.ResourceMetrics{}); len(got) != 0 {
		t.Errorf("ScanForOverflow(empty) = %v, want none", got)
	}
}

func TestOverflowDetectionReportsOncePerInstrumentWithIdentity(t *testing.T) {
	resetState(t)
	rec := record(t)
	reader, built := overflowingInstruments(t)
	frugal.SetInstrumentsForTests(built)

	exporter := frugal.WrapExporterWithIdentityForTests(&fakeExporter{}, "test-project", "test-customer")
	for range 3 {
		if err := exporter.Export(context.Background(), collectRaw(t, reader)); err != nil {
			t.Fatalf("Export() error = %v", err)
		}
	}

	hits := overflowHits(collectFlat(t, reader))
	if len(hits) != 2 {
		t.Fatalf("overflow points = %v, want one each for calls and duration", hits)
	}
	for _, name := range []string{frugal.MetricCalls, frugal.MetricOperationDuration} {
		hit, ok := hits[name]
		if !ok {
			t.Errorf("no overflow point for %s", name)
			continue
		}
		if hit.sum != 1 {
			t.Errorf("%s overflow count = %v, want 1 across three exports", name, hit.sum)
		}
		assertAttrs(t, hit, map[string]any{
			frugal.AttrFrugalProjectID:  "test-project",
			frugal.AttrFrugalCustomerID: "test-customer",
		})
		assertNoAttr(t, hit, frugal.AttrFrugalCustomLabel)
		assertNoAttr(t, hit, frugal.AttrFrugalInternalErrorType)

		var logs []logEntry
		for _, entry := range rec.all() {
			if entry.message == frugal.OverflowMessage(name) {
				logs = append(logs, entry)
			}
		}
		if len(logs) != 1 {
			t.Errorf("%s overflow logs = %d, want 1", name, len(logs))
			continue
		}
		if logs[0].level != frugal.LevelError || logs[0].context[frugal.AttrFrugalInstrument] != name {
			t.Errorf("%s overflow log = %+v, want an error with %s=%s", name, logs[0], frugal.AttrFrugalInstrument, name)
		}
	}

	const nodeMessage = "OTel per-instrument cardinality limit exceeded on frugal.gen_ai.calls: " +
		"further attribute sets are merged into a single {otel.metric.overflow: true} series " +
		"with every other label dropped. Raise FRUGAL_MAX_SERIES_PER_INSTRUMENT, " +
		"or lower FRUGAL_MAX_CALL_SITES / FRUGAL_MAX_MODELS."
	if got := frugal.OverflowMessage(frugal.MetricCalls); got != nodeMessage {
		t.Errorf("OverflowMessage = %q, want the Node SDK text %q", got, nodeMessage)
	}
}

func TestOverflowDetectionWithoutIdentityOmitsIt(t *testing.T) {
	resetState(t)
	reader, built := overflowingInstruments(t)
	frugal.SetInstrumentsForTests(built)

	exporter := frugal.WrapExporterForHealth(&fakeExporter{})
	if err := exporter.Export(context.Background(), collectRaw(t, reader)); err != nil {
		t.Fatalf("Export() error = %v", err)
	}

	hit, ok := overflowHits(collectFlat(t, reader))[frugal.MetricCalls]
	if !ok {
		t.Fatal("no overflow point for calls")
	}
	assertNoAttr(t, hit, frugal.AttrFrugalProjectID)
	assertNoAttr(t, hit, frugal.AttrFrugalCustomerID)
}

func TestOverflowDetectionDefersUntilCounterExists(t *testing.T) {
	resetState(t)
	rec := record(t)
	reader, built := overflowingInstruments(t)
	exporter := frugal.WrapExporterWithIdentityForTests(&fakeExporter{}, "test-project", "")

	// No instruments installed yet: the line is logged, the point is deferred.
	if frugal.CurrentInstruments() != nil {
		t.Fatal("instruments unexpectedly installed")
	}
	if err := exporter.Export(context.Background(), collectRaw(t, reader)); err != nil {
		t.Fatalf("Export() error = %v", err)
	}
	if hits := overflowHits(collectFlat(t, reader)); len(hits) != 0 {
		t.Fatalf("overflow points before the counter existed = %v, want none", hits)
	}
	if logs := rec.containing("cardinality limit exceeded on " + frugal.MetricCalls + ":"); len(logs) != 1 {
		t.Fatalf("calls overflow logs after the first export = %d, want 1", len(logs))
	}

	frugal.SetInstrumentsForTests(built)
	for range 2 {
		if err := exporter.Export(context.Background(), collectRaw(t, reader)); err != nil {
			t.Fatalf("Export() error = %v", err)
		}
	}

	hit, ok := overflowHits(collectFlat(t, reader))[frugal.MetricCalls]
	if !ok || hit.sum != 1 {
		t.Fatalf("calls overflow point = %+v (found %v), want one point of 1", hit, ok)
	}
	if logs := rec.containing("cardinality limit exceeded on " + frugal.MetricCalls + ":"); len(logs) != 1 {
		t.Errorf("calls overflow logs = %d, want 1 (logging is not deferred)", len(logs))
	}
}

func TestOverflowDetectionLeavesExportResultUnchanged(t *testing.T) {
	resetState(t)
	reader, built := overflowingInstruments(t)
	frugal.SetInstrumentsForTests(built)

	inner := &fakeExporter{results: []error{errExport, nil}}
	exporter := frugal.WrapExporterForHealth(inner)

	if err := exporter.Export(context.Background(), collectRaw(t, reader)); err != errExport {
		t.Errorf("first Export() error = %v, want the delegate's %v unchanged", err, errExport)
	}
	if err := exporter.Export(context.Background(), collectRaw(t, reader)); err != nil {
		t.Errorf("second Export() error = %v, want nil", err)
	}
	if inner.calls != 2 {
		t.Errorf("delegate Export calls = %d, want 2", inner.calls)
	}
}

func TestOverflowDetectionPanicGuard(t *testing.T) {
	resetState(t)
	reader, built := overflowingInstruments(t)
	frugal.SetInstrumentsForTests(frugal.PanickingInternalErrorsForTests(built))

	inner := &fakeExporter{results: []error{errExport}}
	exporter := frugal.WrapExporterForHealth(inner)

	var err error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("Export() panicked: %v", recovered)
			}
		}()
		err = exporter.Export(context.Background(), collectRaw(t, reader))
	}()
	if !errors.Is(err, errExport) || inner.calls != 1 {
		t.Fatalf("Export() = %v with %d delegate calls, want the delegate's error after 1 call", err, inner.calls)
	}

	// The panicking add must not have consumed the one-shot: with a working
	// counter, the next export lands the point.
	frugal.SetInstrumentsForTests(built)
	if err := exporter.Export(context.Background(), collectRaw(t, reader)); err != nil {
		t.Fatalf("Export() error = %v", err)
	}
	if _, ok := overflowHits(collectFlat(t, reader))[frugal.MetricCalls]; !ok {
		t.Error("no overflow point after the counter recovered; a panicking add consumed the one-shot")
	}
}

func TestOverflowDetectionNilDataStillDelegates(t *testing.T) {
	resetState(t)
	inner := &fakeExporter{}
	exporter := frugal.WrapExporterForHealth(inner)
	if err := exporter.Export(context.Background(), nil); err != nil {
		t.Errorf("Export(nil) error = %v", err)
	}
	if inner.calls != 1 {
		t.Errorf("delegate Export calls = %d, want 1", inner.calls)
	}
}
