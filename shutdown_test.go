package frugal_test

// The public Flush / Shutdown wrappers and the opt-in signal handler.
//
// Signal DELIVERY is deliberately not tested: the only signals available are
// SIGTERM and SIGINT, and delivering either to the test process would kill the
// run. The handler's re-raise is what makes that unavoidable, and it is also
// what makes the behavior worth having, so the tests cover installation,
// idempotency, and clean uninstallation instead.

import (
	"context"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// TestShutdownWhenUninitialized is the contract that makes
// `defer frugal.Shutdown(ctx)` safe to write unconditionally in main: an app
// that never made an AI call, or that ran with the SDK disabled, must be able to
// call it anyway.
func TestShutdownWhenUninitialized(t *testing.T) {
	resetState(t)
	ctx := context.Background()

	if err := frugal.Flush(ctx); err != nil {
		t.Errorf("Flush() error = %v, want nil", err)
	}
	if err := frugal.Shutdown(ctx); err != nil {
		t.Errorf("Shutdown() error = %v, want nil", err)
	}
	if err := frugal.Shutdown(ctx); err != nil {
		t.Errorf("second Shutdown() error = %v, want nil", err)
	}
}

func TestShutdownFlushKeepsRecording(t *testing.T) {
	resetState(t)
	captured, built := newCapture(t, testConfig())
	ctx := context.Background()

	frugal.EmitForTests(built, frugal.MetricCalls, 1, nil)
	if err := frugal.Flush(ctx); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	if frugal.CurrentInstruments() == nil {
		t.Fatal("Flush tore the pipeline down; it must only export")
	}

	// Still recording afterwards, which is the whole difference from Shutdown.
	frugal.EmitForTests(built, frugal.MetricCalls, 1, nil)
	if got := onlyPoint(t, captured.collect(t), frugal.MetricCalls).sum; got != 2 {
		t.Errorf("%s sum = %v, want 2", frugal.MetricCalls, got)
	}
}

// TestShutdownDropsInstrumentsAndIsIdempotent checks the public wrapper tears
// the pipeline down and stays safe when called again.
func TestShutdownDropsInstrumentsAndIsIdempotent(t *testing.T) {
	resetState(t)
	config := testConfig()
	config.UseConsoleExporter = true
	t.Cleanup(frugal.ResetInstrumentsForTests)

	if _, err := frugal.GetInstruments(config); err != nil {
		t.Fatalf("GetInstruments() error = %v", err)
	}

	ctx := context.Background()
	if err := frugal.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if frugal.CurrentInstruments() != nil {
		t.Fatal("Shutdown left the instrument singleton in place")
	}
	if err := frugal.Shutdown(ctx); err != nil {
		t.Errorf("second Shutdown() error = %v, want nil", err)
	}
}

// TestShutdownIsSafeWithACanceledContext covers the realistic termination case,
// where whatever context main had is already done.
func TestShutdownIsSafeWithACanceledContext(t *testing.T) {
	resetState(t)
	config := testConfig()
	config.UseConsoleExporter = true
	t.Cleanup(frugal.ResetInstrumentsForTests)

	if _, err := frugal.GetInstruments(config); err != nil {
		t.Fatalf("GetInstruments() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// The error is informational; not panicking and still dropping the
	// singleton is the contract.
	_ = frugal.Shutdown(ctx)
	if frugal.CurrentInstruments() != nil {
		t.Error("Shutdown with a canceled context left the singleton in place")
	}
}

// TestShutdownEnableAutoShutdownIsIdempotent checks the install guard. It counts
// actual installations rather than observing signal handlers, because Go's
// signal package exposes no way to read back what is registered.
func TestShutdownEnableAutoShutdownIsIdempotent(t *testing.T) {
	resetState(t)

	frugal.EnableAutoShutdown()
	if got := frugal.AutoShutdownInstalls(); got != 1 {
		t.Fatalf("installs after one call = %d, want 1", got)
	}

	for range 4 {
		frugal.EnableAutoShutdown()
	}
	if got := frugal.AutoShutdownInstalls(); got != 1 {
		t.Errorf("installs after five calls = %d, want 1", got)
	}

	frugal.ResetAutoShutdownForTests()
	if got := frugal.AutoShutdownInstalls(); got != 0 {
		t.Errorf("installs after reset = %d, want 0", got)
	}

	// Reinstallable after a reset, which is what makes the reset a real
	// uninstall rather than a latch.
	frugal.EnableAutoShutdown()
	if got := frugal.AutoShutdownInstalls(); got != 1 {
		t.Errorf("installs after reinstall = %d, want 1", got)
	}
}

// TestShutdownEnableAutoShutdownWhenUninitialized checks that opting in before
// (or without) any AI call is harmless.
func TestShutdownEnableAutoShutdownWhenUninitialized(t *testing.T) {
	resetState(t)

	frugal.EnableAutoShutdown()

	if err := frugal.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown() after EnableAutoShutdown error = %v, want nil", err)
	}
}
