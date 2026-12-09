package frugal_test

// The once-per-process configuration contract: the entry points read the
// environment on their first call, keep the result (nil included) until the
// process exits, and LoadConfig itself stays a fresh, uncached parser.

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// trackOnce makes and ends one tracked call.
func trackOnce(t *testing.T) {
	t.Helper()
	frugal.StartAICall(frugal.CallInfo{
		Provider: frugal.ProviderAnthropic,
		Model:    "claude-x",
	}).End(frugal.WithInputTokens(1), frugal.WithOutputTokens(1))
}

// callsSum is the total of the calls counter recorded so far.
func callsSum(t *testing.T, captured *capture) float64 {
	t.Helper()
	var total float64
	for _, point := range byName(captured.collect(t), frugal.MetricCalls) {
		total += point.sum
	}
	return total
}

func TestConfigOnceDisabledAfterFirstCallStillEmits(t *testing.T) {
	captured := trackEnv(t)
	trackOnce(t)

	t.Setenv("FRUGAL_DISABLED", "1")
	trackOnce(t)

	if got := callsSum(t, captured); got != 2 {
		t.Errorf("calls recorded = %v, want 2 (FRUGAL_DISABLED is restart-only)", got)
	}
}

func TestConfigOnceDisabledAtFirstCallStaysNoOp(t *testing.T) {
	captured := trackEnv(t)
	t.Setenv("FRUGAL_DISABLED", "1")
	trackOnce(t)

	t.Setenv("FRUGAL_DISABLED", "")
	trackOnce(t)

	if got := callsSum(t, captured); got != 0 {
		t.Errorf("calls recorded = %v, want 0 (the nil result is kept)", got)
	}
	if frugal.ProcessConfigForTests() != nil {
		t.Error("ProcessConfigForTests() != nil, want the cached nil")
	}
}

func TestConfigOnceUnconfiguredAtFirstCallStaysNoOp(t *testing.T) {
	captured := trackEnv(t)
	rec := record(t)
	t.Setenv("FRUGAL_PROJECT_ID", "")
	t.Setenv("FRUGAL_API_KEY", "")
	trackOnce(t)

	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	trackOnce(t)
	trackOnce(t)

	if got := callsSum(t, captured); got != 0 {
		t.Errorf("calls recorded = %v, want 0 (stays a no-op until restart)", got)
	}
	if got := rec.containing("missing required env vars"); len(got) != 1 {
		t.Errorf("missing-required warnings = %v, want exactly 1", got)
	}
}

func TestConfigOnceLabelsFixedAfterFirstCall(t *testing.T) {
	captured := trackEnv(t)
	trackOnce(t)

	t.Setenv("FRUGAL_PROJECT_ID", "other-project")
	t.Setenv("FRUGAL_CUSTOMER_ID", "other-customer")
	trackOnce(t)

	points := byName(captured.collect(t), frugal.MetricCalls)
	if len(points) != 1 {
		t.Fatalf("calls points = %d, want 1 series (%+v)", len(points), points)
	}
	assertAttrs(t, points[0], map[string]any{
		frugal.AttrFrugalProjectID:  "test-project",
		frugal.AttrFrugalCustomerID: "test-customer",
	})
	if points[0].sum != 2 {
		t.Errorf("calls sum = %v, want 2", points[0].sum)
	}
}

func TestConfigOnceResetMakesNextCallReread(t *testing.T) {
	trackEnv(t)
	first := frugal.ProcessConfigForTests()
	if first == nil || first.ProjectID != "test-project" {
		t.Fatalf("first config = %+v, want project test-project", first)
	}

	t.Setenv("FRUGAL_PROJECT_ID", "other-project")
	if got := frugal.ProcessConfigForTests(); got != first {
		t.Fatal("config changed without a reset")
	}

	frugal.ResetProcessConfigForTests()
	second := frugal.ProcessConfigForTests()
	if second == nil || second.ProjectID != "other-project" {
		t.Errorf("config after reset = %+v, want project other-project", second)
	}
	if second == first {
		t.Error("config after reset is the old pointer, want a fresh parse")
	}
}

func TestConfigOnceLoaderRunsOnce(t *testing.T) {
	captured := trackEnv(t)
	var loads atomic.Int32
	frugal.SetLoadConfigForTests(func() *frugal.Config {
		loads.Add(1)
		return frugal.LoadConfig()
	})

	for i := 0; i < 5; i++ {
		trackOnce(t)
	}
	frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderAnthropic, Model: "claude-x"}).Fail(errBoomForOnce)

	if got := loads.Load(); got != 1 {
		t.Errorf("loader ran %d times, want 1", got)
	}
	if got := callsSum(t, captured); got != 6 {
		t.Errorf("calls recorded = %v, want 6", got)
	}
}

type onceBoom struct{}

func (onceBoom) Error() string { return "boom" }

var errBoomForOnce error = onceBoom{}

func TestConfigOnceDebugCallbackMayTrackDuringFirstLoad(t *testing.T) {
	captured := trackEnv(t)
	// A malformed tunable makes the parser emit a diagnostic synchronously
	// while the first load is still in progress.
	t.Setenv("FRUGAL_MAX_MODELS", "12abc")

	var loaded []*frugal.Config
	frugal.SetLoadConfigForTests(func() *frugal.Config {
		cfg := frugal.LoadConfig()
		loaded = append(loaded, cfg)
		return cfg
	})
	var reentered atomic.Int32
	frugal.SetDebugCallback(func(frugal.LogLevel, string, map[string]any) {
		if reentered.Add(1) == 1 {
			trackOnce(t)
		}
	})
	t.Cleanup(func() { frugal.SetDebugCallback(nil) })

	trackOnce(t)

	if reentered.Load() == 0 {
		t.Fatal("the debug callback never ran during the first load")
	}
	stored := frugal.ProcessConfigForTests()
	if stored == nil {
		t.Fatal("stored config = nil, want the first loaded config")
	}
	if len(loaded) != 2 {
		t.Fatalf("loader ran %d times, want 2 (outer and re-entrant)", len(loaded))
	}
	if stored != loaded[0] {
		t.Error("stored config is not the first load to complete (the re-entrant one)")
	}
	trackOnce(t)
	if again := frugal.ProcessConfigForTests(); again != stored {
		t.Error("stored config changed after the first load")
	}
	if got := callsSum(t, captured); got != 3 {
		t.Errorf("calls recorded = %v, want 3", got)
	}
}

func TestConfigOnceConcurrentFirstCallsShareOneConfig(t *testing.T) {
	trackEnv(t)

	const workers = 32
	var loads atomic.Int32
	var inLoader, done sync.WaitGroup
	inLoader.Add(workers)
	done.Add(workers)
	frugal.SetLoadConfigForTests(func() *frugal.Config {
		loads.Add(1)
		inLoader.Done()
		inLoader.Wait()
		return frugal.LoadConfig()
	})
	seen := make([]*frugal.Config, workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer done.Done()
			seen[i] = frugal.ProcessConfigForTests()
		}()
	}
	done.Wait()

	if got := loads.Load(); got != workers {
		t.Errorf("loader ran %d times, want %d", got, workers)
	}
	if seen[0] == nil {
		t.Fatal("config = nil, want a loaded config")
	}
	for i, got := range seen {
		if got != seen[0] {
			t.Errorf("goroutine %d saw %p, want %p", i, got, seen[0])
		}
	}
}

func TestConfigOnceShutdownKeepsConfig(t *testing.T) {
	trackEnv(t)
	trackOnce(t)
	first := frugal.ProcessConfigForTests()
	if first == nil {
		t.Fatal("config = nil after the first call, want a loaded config")
	}

	if err := frugal.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() = %v, want nil", err)
	}
	t.Setenv("FRUGAL_DISABLED", "1")

	if got := frugal.ProcessConfigForTests(); got != first {
		t.Errorf("config after Shutdown = %p, want the kept %p", got, first)
	}
}

func TestConfigOnceLoadConfigStaysFresh(t *testing.T) {
	trackEnv(t)

	first := frugal.LoadConfig()
	second := frugal.LoadConfig()
	if first == nil || second == nil {
		t.Fatal("LoadConfig() = nil, want a config")
	}
	if first == second {
		t.Error("LoadConfig() returned the same pointer twice, want a fresh Config per call")
	}
	if cached := frugal.ProcessConfigForTests(); cached == first || cached == second {
		t.Error("the process-wide config is a LoadConfig result handed to a caller")
	}
}
