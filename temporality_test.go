package frugal_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	frugal "github.com/frugalco/frugal-sdk-go"
)

const temporalityPreferenceEnv = "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"

// temporalityByKind is the pinned contract: monotonic instruments export delta,
// everything else stays cumulative.
var temporalityByKind = map[sdkmetric.InstrumentKind]metricdata.Temporality{
	sdkmetric.InstrumentKindCounter:                 metricdata.DeltaTemporality,
	sdkmetric.InstrumentKindHistogram:               metricdata.DeltaTemporality,
	sdkmetric.InstrumentKindObservableCounter:       metricdata.DeltaTemporality,
	sdkmetric.InstrumentKindUpDownCounter:           metricdata.CumulativeTemporality,
	sdkmetric.InstrumentKindObservableUpDownCounter: metricdata.CumulativeTemporality,
	sdkmetric.InstrumentKindObservableGauge:         metricdata.CumulativeTemporality,
	sdkmetric.InstrumentKindGauge:                   metricdata.CumulativeTemporality,
}

func TestExportTemporalitySelector(t *testing.T) {
	for kind, want := range temporalityByKind {
		if got := frugal.FrugalTemporality(kind); got != want {
			t.Errorf("FrugalTemporality(%v) = %v, want %v", kind, got, want)
		}
	}
}

// TestExportTemporalityProductionPath checks the exporter the real build path
// constructs, in both OTLP and console modes, and that the host's
// OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE cannot change it.
func TestExportTemporalityProductionPath(t *testing.T) {
	for _, preference := range []string{"", "cumulative", "delta", "lowmemory"} {
		for _, console := range []bool{false, true} {
			name := "otlp"
			if console {
				name = "console"
			}
			t.Run(name+"/preference="+preference, func(t *testing.T) {
				resetState(t)
				if preference != "" {
					t.Setenv(temporalityPreferenceEnv, preference)
				}
				config := testConfig()
				config.OTLPEndpoint = "http://localhost:4318/opentelemetry/v1/metrics"
				config.UseConsoleExporter = console
				exporter, err := frugal.BuildExporter(context.Background(), config)
				if err != nil {
					t.Fatalf("BuildExporter() error = %v", err)
				}
				t.Cleanup(func() { _ = exporter.Shutdown(context.Background()) })
				for kind, want := range temporalityByKind {
					if got := exporter.Temporality(kind); got != want {
						t.Errorf("Temporality(%v) = %v, want %v", kind, got, want)
					}
				}
			})
		}
	}
}

func TestExportTemporalityResourceAttribute(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig())
	frugal.EmitForTests(built, frugal.MetricCalls, 1, baseAttrs())
	if got := captured.resource(t)[frugal.AttrFrugalTemporality]; got != "delta" {
		t.Errorf("%s = %v, want delta", frugal.AttrFrugalTemporality, got)
	}
	if frugal.AttrFrugalTemporality != "frugal.temporality" {
		t.Errorf("AttrFrugalTemporality = %q", frugal.AttrFrugalTemporality)
	}
}

// exportedPoint is a plain copy of one data point, taken inside Export because
// the periodic reader recycles the ResourceMetrics buffer after each export.
type exportedPoint struct {
	temporality metricdata.Temporality
	value       int64
	buckets     []uint64
	count       uint64
	sum         float64
}

type captureExporter struct {
	mu      sync.Mutex
	exports []map[string]exportedPoint
}

func (c *captureExporter) Temporality(kind sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.CumulativeTemporality
}

func (c *captureExporter) Aggregation(kind sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(kind)
}

func (c *captureExporter) Export(_ context.Context, rm *metricdata.ResourceMetrics) error {
	points := map[string]exportedPoint{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					points[m.Name] = exportedPoint{temporality: data.Temporality, value: dp.Value}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					points[m.Name] = exportedPoint{
						temporality: data.Temporality,
						buckets:     append([]uint64(nil), dp.BucketCounts...),
						count:       dp.Count,
						sum:         dp.Sum,
					}
				}
			}
		}
	}
	c.mu.Lock()
	c.exports = append(c.exports, points)
	c.mu.Unlock()
	return nil
}

func (c *captureExporter) ForceFlush(context.Context) error { return nil }
func (c *captureExporter) Shutdown(context.Context) error   { return nil }

// TestExportTemporalityDeltaEndToEnd drives a real periodic reader behind the
// production wrapper: each export carries only its own interval, and an idle
// series is absent from the next one.
func TestExportTemporalityDeltaEndToEnd(t *testing.T) {
	resetState(t)
	inner := &captureExporter{}
	exporter := frugal.WrapExporterForHealth(inner)
	reader := sdkmetric.NewPeriodicReader(exporter, sdkmetric.WithInterval(time.Hour))
	built, err := frugal.BuildFromReader(testConfig(), reader)
	if err != nil {
		t.Fatalf("BuildFromReader() error = %v", err)
	}
	t.Cleanup(func() { _ = reader.Shutdown(context.Background()) })
	ctx := context.Background()
	attrs := []attribute.KeyValue{attribute.String(frugal.AttrGenAISystem, frugal.ProviderOpenAI)}

	frugal.EmitForTests(built, frugal.MetricCalls, 2, attrs)
	frugal.EmitForTests(built, frugal.MetricAgentTurns, 3, attrs)
	frugal.EmitForTests(built, frugal.MetricAgentTurns, 3, attrs)
	if err := reader.ForceFlush(ctx); err != nil {
		t.Fatalf("first ForceFlush() error = %v", err)
	}

	frugal.EmitForTests(built, frugal.MetricCalls, 3, attrs)
	frugal.EmitForTests(built, frugal.MetricAgentTurns, 40, attrs)
	if err := reader.ForceFlush(ctx); err != nil {
		t.Fatalf("second ForceFlush() error = %v", err)
	}

	if err := reader.ForceFlush(ctx); err != nil {
		t.Fatalf("third ForceFlush() error = %v", err)
	}

	inner.mu.Lock()
	defer inner.mu.Unlock()
	if len(inner.exports) != 3 {
		t.Fatalf("exports = %d, want 3", len(inner.exports))
	}

	second := inner.exports[1]
	calls, ok := second[frugal.MetricCalls]
	if !ok {
		t.Fatalf("second export has no %s point", frugal.MetricCalls)
	}
	if calls.temporality != metricdata.DeltaTemporality || calls.value != 3 {
		t.Errorf("second calls point = %+v, want delta value 3", calls)
	}

	turns := second[frugal.MetricAgentTurns]
	if turns.temporality != metricdata.DeltaTemporality {
		t.Errorf("agent turns temporality = %v, want delta", turns.temporality)
	}
	var total uint64
	for _, count := range turns.buckets {
		total += count
	}
	if total != 1 {
		t.Errorf("second-export agent turns observations = %d, want 1 (only the second batch)", total)
	}

	if turns.count != 1 || turns.sum != 40 {
		t.Errorf("second-export agent turns count/sum = %d/%v, want 1/40", turns.count, turns.sum)
	}

	if _, present := inner.exports[2][frugal.MetricCalls]; present {
		t.Errorf("idle %s series was exported again in the third flush", frugal.MetricCalls)
	}
}
