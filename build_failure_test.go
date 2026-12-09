package frugal_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// errBuild is the failure the scripted build returns.
var errBuild = errors.New("exporter refused to build")

// failingBuild installs a build step that always fails, returning a counter of
// how many times it ran.
func failingBuild(t *testing.T) *atomic.Int32 {
	t.Helper()
	var builds atomic.Int32
	frugal.SetBuildInstrumentsForTests(func(*frugal.Config) (*frugal.InstrumentsForTests, error) {
		builds.Add(1)
		return nil, errBuild
	})
	t.Cleanup(func() { frugal.SetBuildInstrumentsForTests(nil) })
	return &builds
}

func TestBuildFailureCachedAcrossCalls(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	builds := failingBuild(t)
	config := mustLoad(t)

	for range 5 {
		if _, err := frugal.GetInstruments(config); !errors.Is(err, errBuild) {
			t.Fatalf("GetInstruments() error = %v, want the cached %v", err, errBuild)
		}
	}
	if got := builds.Load(); got != 1 {
		t.Errorf("builds = %d, want 1 (a failure must not be retried per call)", got)
	}
	if got := rec.containing("failed to initialize metrics"); len(got) != 1 {
		t.Errorf("init-failure logs = %q, want exactly 1", got)
	}
}

func TestBuildFailureCachedForStartAICall(t *testing.T) {
	setupEnv(t)
	builds := failingBuild(t)

	for range 10 {
		call := frugal.StartAICall(frugal.CallInfo{Model: "gpt-4o"})
		call.End(frugal.WithInputTokens(1))
	}
	if got := builds.Load(); got != 1 {
		t.Errorf("builds across 10 calls = %d, want 1", got)
	}
}

func TestBuildFailureCachedUntilShutdown(t *testing.T) {
	setupEnv(t)
	builds := failingBuild(t)
	config := mustLoad(t)

	if _, err := frugal.GetInstruments(config); err == nil {
		t.Fatal("GetInstruments() succeeded, want the scripted failure")
	}
	if err := frugal.ShutdownMetrics(context.Background()); err != nil {
		t.Fatalf("ShutdownMetrics() error = %v", err)
	}

	// After shutdown the build is attempted again, and a now-working build
	// is used.
	reader := sdkmetric.NewManualReader()
	frugal.SetBuildInstrumentsForTests(func(c *frugal.Config) (*frugal.InstrumentsForTests, error) {
		builds.Add(1)
		return frugal.BuildFromReader(c, reader)
	})
	built, err := frugal.GetInstruments(config)
	if err != nil || built == nil {
		t.Fatalf("GetInstruments() after shutdown = (%v, %v), want a fresh build", built, err)
	}
	if got := builds.Load(); got != 2 {
		t.Errorf("builds = %d, want 2 (one failure, one rebuild after shutdown)", got)
	}
}

func TestBuildFailureCachedClearedByReset(t *testing.T) {
	setupEnv(t)
	builds := failingBuild(t)
	config := mustLoad(t)

	_, _ = frugal.GetInstruments(config)
	frugal.ResetInstrumentsForTests()
	_, _ = frugal.GetInstruments(config)
	if got := builds.Load(); got != 2 {
		t.Errorf("builds = %d, want 2 (the reset clears the cached failure)", got)
	}
}

func TestBuildFailureCachedConcurrently(t *testing.T) {
	setupEnv(t)
	builds := failingBuild(t)
	config := mustLoad(t)

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if _, err := frugal.GetInstruments(config); !errors.Is(err, errBuild) {
					t.Errorf("GetInstruments() error = %v, want %v", err, errBuild)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := builds.Load(); got != 1 {
		t.Errorf("builds under concurrency = %d, want 1", got)
	}
}
