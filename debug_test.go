package frugal_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	frugal "github.com/frugalco/frugal-sdk-go"
)

func TestDebugCallbackReceivesEmissions(t *testing.T) {
	resetState(t)
	rec := record(t)

	frugal.EmitLog(frugal.LevelWarn, "structural problem", map[string]any{"k": "v"})

	entries := rec.all()
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want 1", entries)
	}
	if entries[0].level != frugal.LevelWarn || entries[0].message != "structural problem" {
		t.Errorf("entry = %+v, want warn/structural problem", entries[0])
	}
	if entries[0].context["k"] != "v" {
		t.Errorf("context = %v, want it passed through", entries[0].context)
	}
}

func TestDebugBufferReplayOrder(t *testing.T) {
	resetState(t)

	// No callback registered yet — these buffer.
	for i := range 3 {
		frugal.EmitLog(frugal.LevelInfo, fmt.Sprintf("entry-%d", i), nil)
	}
	if got := frugal.DebugBufferLen(); got != 3 {
		t.Fatalf("buffered %d entries, want 3", got)
	}

	rec := record(t)
	entries := rec.all()
	if len(entries) != 3 {
		t.Fatalf("replayed %d entries, want 3", len(entries))
	}
	for i, entry := range entries {
		if want := fmt.Sprintf("entry-%d", i); entry.message != want {
			t.Errorf("entry %d = %q, want %q (replay must preserve order)", i, entry.message, want)
		}
	}
	if got := frugal.DebugBufferLen(); got != 0 {
		t.Errorf("buffer holds %d entries after replay, want 0", got)
	}
}

func TestDebugBufferCapDropsOldest(t *testing.T) {
	resetState(t)

	const overflow = 10
	total := frugal.MaxDebugBuffer + overflow
	for i := range total {
		frugal.EmitLog(frugal.LevelInfo, fmt.Sprintf("entry-%d", i), nil)
	}
	if got := frugal.DebugBufferLen(); got != frugal.MaxDebugBuffer {
		t.Fatalf("buffered %d entries, want the cap of %d", got, frugal.MaxDebugBuffer)
	}

	rec := record(t)
	entries := rec.all()
	if len(entries) != frugal.MaxDebugBuffer {
		t.Fatalf("replayed %d entries, want %d", len(entries), frugal.MaxDebugBuffer)
	}
	// The oldest `overflow` entries were dropped, so replay starts at entry-10.
	if want := fmt.Sprintf("entry-%d", overflow); entries[0].message != want {
		t.Errorf("first replayed entry = %q, want %q", entries[0].message, want)
	}
	if want := fmt.Sprintf("entry-%d", total-1); entries[len(entries)-1].message != want {
		t.Errorf("last replayed entry = %q, want %q", entries[len(entries)-1].message, want)
	}
}

func TestDebugSetNilClearsCallback(t *testing.T) {
	resetState(t)
	rec := record(t)

	frugal.EmitLog(frugal.LevelInfo, "first", nil)
	frugal.SetDebugCallback(nil)
	frugal.EmitLog(frugal.LevelInfo, "second", nil)

	if got := rec.containing("second"); len(got) != 0 {
		t.Errorf("cleared callback still received %v", got)
	}
	// Post-clear emissions buffer again rather than being dropped.
	if got := frugal.DebugBufferLen(); got != 1 {
		t.Errorf("buffered %d entries after clearing, want 1", got)
	}
}

func TestDebugEmitLogOnceDeduplicatesPerKey(t *testing.T) {
	resetState(t)
	rec := record(t)

	for range 3 {
		frugal.EmitLogOnce("cardinality_cap", frugal.LevelWarn, "cap hit", nil)
	}
	frugal.EmitLogOnce("emission_failed", frugal.LevelError, "emission failed", nil)

	if got := rec.containing("cap hit"); len(got) != 1 {
		t.Errorf("cap-hit emissions = %v, want exactly 1", got)
	}
	if got := rec.containing("emission failed"); len(got) != 1 {
		t.Errorf("distinct key emissions = %v, want exactly 1", got)
	}
}

func TestDebugOnceKeysSurviveCallbackReplacement(t *testing.T) {
	resetState(t)
	first := record(t)
	frugal.EmitLogOnce("track_setup_failed", frugal.LevelError, "setup failed", nil)
	if got := first.containing("setup failed"); len(got) != 1 {
		t.Fatalf("first callback saw %v, want 1", got)
	}

	// Once-keys persist for the process lifetime, not per callback.
	second := &recorder{}
	frugal.SetDebugCallback(second.callback)
	frugal.EmitLogOnce("track_setup_failed", frugal.LevelError, "setup failed", nil)
	if got := second.containing("setup failed"); len(got) != 0 {
		t.Errorf("second callback saw %v, want nothing (once-key persists)", got)
	}
}

func TestDebugPanickingCallbackIsRecovered(t *testing.T) {
	resetState(t)
	frugal.SetDebugCallback(func(frugal.LogLevel, string, map[string]any) {
		panic("boom")
	})
	t.Cleanup(func() { frugal.SetDebugCallback(nil) })

	// Neither a direct emission nor a once-guarded emission may propagate.
	frugal.EmitLog(frugal.LevelError, "structural problem", nil)
	frugal.EmitLogOnce("emission_failed", frugal.LevelError, "another", nil)
}

func TestDebugPanickingCallbackIsRecoveredDuringReplay(t *testing.T) {
	resetState(t)
	frugal.EmitLog(frugal.LevelWarn, "buffered", nil)

	// Registration replays the buffer; a panic there must not escape either.
	frugal.SetDebugCallback(func(frugal.LogLevel, string, map[string]any) {
		panic("boom")
	})
	frugal.SetDebugCallback(nil)
}

// withinTimeout runs fn and fails the test if it has not returned in time. A
// callback invoked while the debug lock is held would deadlock outright, and
// Go's non-reentrant mutex makes that a real regression risk — this turns the
// hang into a clean failure.
func withinTimeout(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not complete: the callback is being invoked under the debug lock", what)
	}
}

func TestDebugCallbackIsInvokedOutsideTheLock(t *testing.T) {
	resetState(t)

	var reentered int
	frugal.SetDebugCallback(func(_ frugal.LogLevel, message string, _ map[string]any) {
		if message == "outer" {
			reentered++
			// Re-entering the debug channel from inside the callback must not
			// deadlock, and must not recurse forever.
			frugal.EmitLog(frugal.LevelInfo, "inner", nil)
			frugal.EmitLogOnce("reentrant", frugal.LevelInfo, "inner-once", nil)
		}
	})
	t.Cleanup(func() { frugal.SetDebugCallback(nil) })

	withinTimeout(t, "reentrant emitLog", func() {
		frugal.EmitLog(frugal.LevelWarn, "outer", nil)
	})
	if reentered != 1 {
		t.Errorf("callback re-entered %d times, want 1", reentered)
	}
}

func TestDebugReplayIsInvokedOutsideTheLock(t *testing.T) {
	resetState(t)
	frugal.EmitLog(frugal.LevelWarn, "buffered", nil)

	rec := &recorder{}
	withinTimeout(t, "reentrant replay", func() {
		frugal.SetDebugCallback(func(level frugal.LogLevel, message string, context map[string]any) {
			rec.callback(level, message, context)
			if message == "buffered" {
				frugal.EmitLog(frugal.LevelInfo, "from-replay", nil)
			}
		})
	})
	t.Cleanup(func() { frugal.SetDebugCallback(nil) })

	if got := rec.containing("from-replay"); len(got) != 1 {
		t.Errorf("re-entrant replay emissions = %v, want 1", got)
	}
}

func TestDebugConcurrentEmitAndSetCallback(t *testing.T) {
	resetState(t)
	rec := &recorder{}

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 25 {
				frugal.EmitLog(frugal.LevelInfo, fmt.Sprintf("e-%d-%d", i, j), nil)
				frugal.EmitLogOnce(fmt.Sprintf("key-%d", i), frugal.LevelWarn, "once", nil)
			}
		}()
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				frugal.SetDebugCallback(rec.callback)
				frugal.SetDebugCallback(nil)
			}
		}()
	}
	wg.Wait()
	frugal.SetDebugCallback(nil)

	// Each of the 16 goroutines' once-keys may fire at most once.
	if got := len(rec.containing("once")); got > 16 {
		t.Errorf("once-guarded emissions = %d, want at most 16", got)
	}
}
