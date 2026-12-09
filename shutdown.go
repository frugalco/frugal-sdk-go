// Flushing and tearing down the metrics pipeline.
//
// Metrics leave the process on a periodic reader, so anything recorded since the
// last export tick is lost if the process exits without flushing. Go has no
// atexit hook, which makes this the one part of the SDK the host application
// must call explicitly. The documented pattern is a single deferred call at the
// top of main:
//
//	func main() {
//	    ctx := context.Background()
//	    defer frugal.Shutdown(ctx)
//	    ...
//	}
//
// EnableAutoShutdown covers the case where main never returns because the
// process is signaled instead.

package frugal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// Flush forces an immediate export of everything recorded so far, leaving the
// SDK recording afterwards.
//
// It is safe to call when the SDK is disabled or was never initialized, in which
// case it does nothing and returns nil. The returned error is informational —
// telemetry that fails to export is not a reason to fail a request — and Flush
// never panics.
func Flush(ctx context.Context) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = recoveredError(recovered)
		}
	}()
	return flushMetrics(ctx)
}

// Shutdown flushes the final batch of metrics and tears the pipeline down.
//
// It is idempotent, safe when the SDK is disabled or was never initialized, and
// never panics. Recording after a shutdown is not an error: the pipeline is
// rebuilt lazily on the next call, which is what makes Shutdown safe to defer in
// main without auditing every code path that might still emit.
func Shutdown(ctx context.Context) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = recoveredError(recovered)
		}
	}()
	// Flush first, then tear down, mirroring the Node and Python SDKs. The
	// provider's own shutdown also performs a final collection, so this is
	// belt-and-braces rather than strictly required.
	flushErr := flushMetrics(ctx)
	shutdownErr := shutdownMetrics(ctx)
	return errors.Join(flushErr, shutdownErr)
}

// recoveredError converts a recovered panic into a returned error, so a failure
// inside the metrics pipeline surfaces as a value the caller may ignore rather
// than as a crash.
func recoveredError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return fmt.Errorf("frugal-metrics: recovered panic during shutdown: %w", err)
	}
	return fmt.Errorf("frugal-metrics: recovered panic during shutdown: %v", recovered)
}

// Auto-shutdown state. autoShutdownSignals is both the notification channel and
// the installed flag: non-nil means the handler is installed.
var (
	autoShutdownMu       sync.Mutex
	autoShutdownSignals  chan os.Signal
	autoShutdownInstalls int
	autoShutdownDone     bool
)

// EnableAutoShutdown makes SIGTERM and SIGINT flush and tear down the metrics
// pipeline before the process dies. It is opt-in and idempotent: calling it more
// than once installs nothing further.
//
// On a signal the SDK shuts down once, stops listening, and then re-raises the
// same signal at the process, so the default disposition still terminates it.
// The handler therefore delays termination by one flush; it never prevents it.
//
// Applications that already handle signals should NOT call this — install your
// own handler and call Shutdown from it, so shutdown ordering stays yours.
func EnableAutoShutdown() {
	autoShutdownMu.Lock()
	if autoShutdownSignals != nil {
		autoShutdownMu.Unlock()
		return
	}
	signals := make(chan os.Signal, 1)
	autoShutdownSignals = signals
	autoShutdownInstalls++
	autoShutdownMu.Unlock()

	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go awaitShutdownSignal(signals)
}

// awaitShutdownSignal runs the shutdown-then-re-raise sequence for the first
// signal received. It returns without acting when the channel is closed, which
// is how the test reset hook retires it.
func awaitShutdownSignal(signals chan os.Signal) {
	received, ok := <-signals
	if !ok {
		return
	}
	runAutoShutdownOnce()
	// Stop listening BEFORE re-raising, so the re-raised signal reaches the
	// default disposition instead of coming back to this handler.
	signal.Stop(signals)
	reraiseSignal(received)
}

// runAutoShutdownOnce shuts the pipeline down at most once per process. The
// latch is permanent: the only caller re-raises a terminating signal
// immediately afterwards, so there is no second window to arm for.
func runAutoShutdownOnce() {
	autoShutdownMu.Lock()
	if autoShutdownDone {
		autoShutdownMu.Unlock()
		return
	}
	autoShutdownDone = true
	autoShutdownMu.Unlock()

	_ = Shutdown(context.Background())
}

// reraiseSignal re-delivers a signal to this process so its default disposition
// runs. os.Process.Signal is used rather than syscall.Kill because it compiles
// on every platform while doing exactly kill(2) on Unix.
func reraiseSignal(received os.Signal) {
	process, err := os.FindProcess(os.Getpid())
	if err != nil {
		return
	}
	_ = process.Signal(received)
}

// resetAutoShutdownForTests uninstalls the signal handler and re-arms the
// install guard. Notification is stopped before the channel is closed, so the
// runtime can never deliver on a closed channel.
func resetAutoShutdownForTests() {
	autoShutdownMu.Lock()
	signals := autoShutdownSignals
	autoShutdownSignals = nil
	autoShutdownInstalls = 0
	autoShutdownDone = false
	autoShutdownMu.Unlock()

	if signals != nil {
		signal.Stop(signals)
		close(signals)
	}
}

// autoShutdownInstallsForTests reports how many times a handler was actually
// installed, which is how the idempotency test distinguishes "returned early"
// from "installed again".
func autoShutdownInstallsForTests() int {
	autoShutdownMu.Lock()
	defer autoShutdownMu.Unlock()
	return autoShutdownInstalls
}
