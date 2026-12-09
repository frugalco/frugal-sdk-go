package frugal_test

// Metric-capture harness.
//
// The Go analogue of the Node SDK's CapturingExporter and the Python SDK's
// InMemoryMetricReader: a ManualReader is installed in place of the periodic
// reader, so a test collects on demand and reads points back synchronously with
// no exporter, no goroutine, and no timing.

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// capturedPoint is one flattened metric data point. Counters populate sum only;
// histograms also populate count and bounds.
type capturedPoint struct {
	name   string
	attrs  map[string]any
	sum    float64
	count  uint64
	bounds []float64
}

// capture owns the ManualReader the instruments under test write into.
type capture struct {
	reader *sdkmetric.ManualReader
}

// newCapture builds real instruments over a ManualReader and installs them as
// the SDK's singleton, so code paths that reach for the current instruments
// (safeCall, for one) see them. Everything is torn down after the test.
func newCapture(t *testing.T, config *frugal.Config) (*capture, *frugal.InstrumentsForTests) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	built, err := frugal.BuildFromReader(config, reader)
	if err != nil {
		t.Fatalf("BuildFromReader() error = %v", err)
	}
	frugal.SetInstrumentsForTests(built)
	t.Cleanup(frugal.ResetInstrumentsForTests)
	return &capture{reader: reader}, built
}

// collect flattens everything recorded so far into comparable points.
func (c *capture) collect(t *testing.T) []capturedPoint {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := c.reader.Collect(context.Background(), &data); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var points []capturedPoint
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			points = append(points, flattenMetric(metric)...)
		}
	}
	return points
}

// scopes returns the instrumentation scopes present in the collected data.
func (c *capture) scopes(t *testing.T) []instrumentation {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := c.reader.Collect(context.Background(), &data); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var out []instrumentation
	for _, scope := range data.ScopeMetrics {
		out = append(out, instrumentation{name: scope.Scope.Name, version: scope.Scope.Version})
	}
	return out
}

// resource returns the resource attributes shared by every collected point.
func (c *capture) resource(t *testing.T) map[string]any {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := c.reader.Collect(context.Background(), &data); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := make(map[string]any)
	for _, kv := range data.Resource.Attributes() {
		out[string(kv.Key)] = kv.Value.AsInterface()
	}
	return out
}

type instrumentation struct {
	name    string
	version string
}

// flattenMetric turns one metric's aggregation into capturedPoints, covering the
// four aggregation shapes the SDK's instruments can produce.
func flattenMetric(metric metricdata.Metrics) []capturedPoint {
	var points []capturedPoint
	switch data := metric.Data.(type) {
	case metricdata.Sum[int64]:
		for _, dp := range data.DataPoints {
			points = append(points, capturedPoint{
				name: metric.Name, attrs: attrsOf(dp.Attributes), sum: float64(dp.Value),
			})
		}
	case metricdata.Sum[float64]:
		for _, dp := range data.DataPoints {
			points = append(points, capturedPoint{
				name: metric.Name, attrs: attrsOf(dp.Attributes), sum: dp.Value,
			})
		}
	case metricdata.Histogram[int64]:
		for _, dp := range data.DataPoints {
			points = append(points, capturedPoint{
				name: metric.Name, attrs: attrsOf(dp.Attributes),
				sum: float64(dp.Sum), count: dp.Count, bounds: dp.Bounds,
			})
		}
	case metricdata.Histogram[float64]:
		for _, dp := range data.DataPoints {
			points = append(points, capturedPoint{
				name: metric.Name, attrs: attrsOf(dp.Attributes),
				sum: dp.Sum, count: dp.Count, bounds: dp.Bounds,
			})
		}
	}
	return points
}

// attrsOf converts an attribute set into a plain map for easy assertions.
func attrsOf(set attribute.Set) map[string]any {
	out := make(map[string]any)
	iter := set.Iter()
	for iter.Next() {
		kv := iter.Attribute()
		out[string(kv.Key)] = kv.Value.AsInterface()
	}
	return out
}

// byName filters captured points to a single metric name.
func byName(points []capturedPoint, name string) []capturedPoint {
	var out []capturedPoint
	for _, point := range points {
		if point.name == name {
			out = append(out, point)
		}
	}
	return out
}

// pointCount reports how many points were recorded for a metric name.
func pointCount(points []capturedPoint, name string) int {
	return len(byName(points, name))
}

// onlyPoint returns the single point recorded for a metric name, failing when
// there is not exactly one. Most assertions want this rather than byName: "one
// point, with these attributes" is the actual contract.
func onlyPoint(t *testing.T, points []capturedPoint, name string) capturedPoint {
	t.Helper()
	matching := byName(points, name)
	if len(matching) != 1 {
		t.Fatalf("points for %s = %d, want 1 (%+v)", name, len(matching), matching)
	}
	return matching[0]
}

// tokenPoint returns the gen_ai.client.token.usage point for one token type.
func tokenPoint(t *testing.T, points []capturedPoint, tokenType string) capturedPoint {
	t.Helper()
	for _, point := range byName(points, frugal.MetricTokenUsage) {
		if point.attrs[frugal.AttrGenAITokenType] == tokenType {
			return point
		}
	}
	t.Fatalf("no %s point with %s=%q", frugal.MetricTokenUsage, frugal.AttrGenAITokenType, tokenType)
	return capturedPoint{}
}

// assertAttrs checks that a point carries every expected attribute value.
func assertAttrs(t *testing.T, point capturedPoint, want map[string]any) {
	t.Helper()
	for key, expected := range want {
		actual, ok := point.attrs[key]
		if !ok {
			t.Errorf("%s: attribute %s missing (have %+v)", point.name, key, point.attrs)
			continue
		}
		if actual != expected {
			t.Errorf("%s: attribute %s = %v, want %v", point.name, key, actual, expected)
		}
	}
}

// assertNoAttr checks that a point does not carry an attribute at all.
func assertNoAttr(t *testing.T, point capturedPoint, key string) {
	t.Helper()
	if value, ok := point.attrs[key]; ok {
		t.Errorf("%s: attribute %s = %v, want absent", point.name, key, value)
	}
}

// assertNoPoints checks that a metric recorded nothing.
func assertNoPoints(t *testing.T, points []capturedPoint, name string) {
	t.Helper()
	if got := byName(points, name); len(got) != 0 {
		t.Errorf("points for %s = %+v, want none", name, got)
	}
}

// componentsOf lists the frugal.component value of each point, using "" for the
// base series that carries no component label.
func componentsOf(points []capturedPoint) []string {
	out := make([]string, 0, len(points))
	for _, point := range points {
		value, ok := point.attrs[frugal.AttrFrugalComponent]
		if !ok {
			out = append(out, "")
			continue
		}
		text, _ := value.(string)
		out = append(out, text)
	}
	return out
}

// testConfig is the canonical in-memory configuration for metric tests. It skips
// the environment entirely: env resolution has its own suite, and building the
// struct directly keeps these tests focused on emission behavior.
func testConfig(components ...string) *frugal.Config {
	return &frugal.Config{
		CustomerID:     "test-customer",
		ProjectID:      "test-project",
		Components:     components,
		ExportInterval: frugal.DefaultExportInterval,

		PromptAnalysisSampleRate: frugal.DefaultPromptAnalysisSampleRate,
		DuplicateDetection:       true,
		DuplicateWindow:          frugal.DefaultDuplicateWindow,
		DuplicateCapacity:        frugal.DefaultDuplicateCapacity,
		DuplicateFPRate:          frugal.DefaultDuplicateFPRate,
		DuplicateGenerations:     frugal.DefaultDuplicateGenerations,
	}
}

// repoRoot returns the SDK repo root as the compiler recorded it. `go test` runs
// with the package directory as the working directory, so this is both the
// default repo root and the prefix the caller attribution must strip.
func repoRoot(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getting working directory: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatalf("resolving working directory: %v", err)
	}
	return resolved
}
