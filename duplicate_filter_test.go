package frugal_test

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// filterSig builds a signature whose two position words are the seed.
func filterSig(seed string) string {
	base := seed + strings.Repeat("0", 16)
	return base[:16] + strings.Repeat("0", 48)
}

// hashSig is a realistic signature: distinct hex words per seed, like a SHA-256
// digest.
func hashSig(seed int) string {
	sum := sha256.Sum256([]byte(strconv.Itoa(seed)))
	return hex.EncodeToString(sum[:])
}

func makeFilter(generations int, window time.Duration) *frugal.BloomFilterForTests {
	return frugal.NewBloomFilterForTests(1000, 0.01, generations, window)
}

func seen(t *testing.T, f *frugal.BloomFilterForTests, signature string, atMs int64) string {
	t.Helper()
	state, err := f.SeenBeforeAt(signature, atMs)
	if err != nil {
		t.Fatalf("SeenBeforeAt: %v", err)
	}
	return state
}

func TestDuplicateFilterFirstThenRepeat(t *testing.T) {
	f := makeFilter(2, time.Hour)
	s := filterSig("abcd1234abcd1234")
	for i, want := range []string{frugal.DupFirstSeen, frugal.DupRepeatSeen, frugal.DupRepeatSeen} {
		if got := seen(t, f, s, 0); got != want {
			t.Errorf("call %d = %q, want %q", i, got, want)
		}
	}
}

func TestDuplicateFilterDistinctSignaturesAreIndependent(t *testing.T) {
	f := makeFilter(2, time.Hour)
	if got := seen(t, f, filterSig("1111"), 0); got != frugal.DupFirstSeen {
		t.Errorf("1111 = %q", got)
	}
	if got := seen(t, f, filterSig("2222"), 0); got != frugal.DupFirstSeen {
		t.Errorf("2222 = %q", got)
	}
	if got := seen(t, f, filterSig("1111"), 0); got != frugal.DupRepeatSeen {
		t.Errorf("1111 again = %q", got)
	}
}

func TestDuplicateFilterForgetsAfterTheFullWindow(t *testing.T) {
	f := makeFilter(2, 100*time.Second)
	s := filterSig("deadbeefdeadbeef")
	steps := []struct {
		atMs int64
		want string
	}{{0, frugal.DupFirstSeen}, {40_000, frugal.DupRepeatSeen}, {130_000, frugal.DupFirstSeen}}
	for _, step := range steps {
		if got := seen(t, f, s, step.atMs); got != step.want {
			t.Errorf("at %dms = %q, want %q", step.atMs, got, step.want)
		}
	}
}

func TestDuplicateFilterRemembersAcrossOneRotation(t *testing.T) {
	f := makeFilter(2, 100*time.Second)
	s := filterSig("cafecafecafecafe")
	seen(t, f, s, 0)
	if got := seen(t, f, s, 60_000); got != frugal.DupRepeatSeen {
		t.Errorf("after one rotation = %q, want repeat_seen", got)
	}
}

func TestDuplicateFilterClearResetsState(t *testing.T) {
	f := makeFilter(2, time.Hour)
	s := filterSig("feedfeedfeedfeed")
	seen(t, f, s, 0)
	f.Clear()
	if got := seen(t, f, s, 0); got != frugal.DupFirstSeen {
		t.Errorf("after Clear = %q, want first_seen", got)
	}
}

func TestDuplicateFilterIdleGapLongerThanWindowKeepsFreshInserts(t *testing.T) {
	f := makeFilter(2, 100*time.Second)
	s := filterSig("abcdef0123456789")
	if got := seen(t, f, s, 0); got != frugal.DupFirstSeen {
		t.Errorf("t=0 = %q", got)
	}
	if got := seen(t, f, s, 400_000); got != frugal.DupFirstSeen {
		t.Errorf("after idle gap = %q, want first_seen", got)
	}
	if got := seen(t, f, s, 400_001); got != frugal.DupRepeatSeen {
		t.Errorf("right after the fresh insert = %q, want repeat_seen", got)
	}
}

func TestDuplicateFilterSingleGenerationClearsEachWindow(t *testing.T) {
	f := makeFilter(1, 100*time.Second)
	s := filterSig("fedcba9876543210")
	steps := []struct {
		atMs int64
		want string
	}{{0, frugal.DupFirstSeen}, {99_999, frugal.DupRepeatSeen}, {200_000, frugal.DupFirstSeen}}
	for _, step := range steps {
		if got := seen(t, f, s, step.atMs); got != step.want {
			t.Errorf("at %dms = %q, want %q", step.atMs, got, step.want)
		}
	}
}

func TestDuplicateFilterMoreThanTwoGenerations(t *testing.T) {
	f := makeFilter(4, 100*time.Second)
	s := filterSig("0123456789abcdef")
	if got := seen(t, f, s, 0); got != frugal.DupFirstSeen {
		t.Errorf("t=0 = %q", got)
	}
	// Within the minimum retention (window x 3/4 = 75s) it is remembered.
	if got := seen(t, f, s, 74_000); got != frugal.DupRepeatSeen {
		t.Errorf("t=74s = %q, want repeat_seen", got)
	}
	// Long after the window, and after the 74s re-insert aged out, it is gone.
	if got := seen(t, f, s, 250_000); got != frugal.DupFirstSeen {
		t.Errorf("t=250s = %q, want first_seen", got)
	}
}

func TestDuplicateFilterWindowBand(t *testing.T) {
	// With G generations a signature is kept for at least window*(G-1)/G and at
	// most window; the band is what makes rotation an approximate TTL.
	const window = 100 * time.Second
	for _, generations := range []int{2, 4, 5} {
		minKeep := window * time.Duration(generations-1) / time.Duration(generations)
		s := filterSig("a1b2c3d4e5f60718")

		f := makeFilter(generations, window)
		seen(t, f, s, 0)
		if got := seen(t, f, s, minKeep.Milliseconds()-1); got != frugal.DupRepeatSeen {
			t.Errorf("G=%d: forgotten before the minimum retention %v", generations, minKeep)
		}

		g := makeFilter(generations, window)
		seen(t, g, s, 0)
		if got := seen(t, g, s, window.Milliseconds()+window.Milliseconds()/int64(generations)); got != frugal.DupFirstSeen {
			t.Errorf("G=%d: still remembered after the full window", generations)
		}
	}
}

func TestDuplicateFilterRealClock(t *testing.T) {
	f := makeFilter(2, time.Hour)
	s := filterSig("00ff00ff00ff00ff")
	first, err := f.SeenBefore(s)
	if err != nil || first != frugal.DupFirstSeen {
		t.Fatalf("first = %q/%v", first, err)
	}
	if second, _ := f.SeenBefore(s); second != frugal.DupRepeatSeen {
		t.Errorf("second = %q, want repeat_seen", second)
	}
}

func TestDuplicateFilterMalformedSignatureDegrades(t *testing.T) {
	f := makeFilter(2, time.Hour)
	// A malformed signature reads as zero position words, so every malformed
	// signature shares one slot: the first is new, the rest read as repeats. The
	// point is that classification degrades instead of failing.
	if got := seen(t, f, "", 0); got != frugal.DupFirstSeen {
		t.Errorf("empty first = %q", got)
	}
	for _, s := range []string{"", "xyz", "not-hex-at-all-not-hex-at-all"} {
		if got := seen(t, f, s, 0); got != frugal.DupRepeatSeen {
			t.Errorf("%q = %q, want repeat_seen", s, got)
		}
	}
}

func saturationWarnings(r *recorder) []string { return r.containing("duplicate filter is") }

func TestDuplicateFilterSaturationWarnsOnceAndRearmsAfterClear(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	r := record(t)
	f := frugal.NewBloomFilterForTests(100, 0.01, 2, time.Hour)
	// Way past capacity: by the first occupancy check (every 1024 inserts) the
	// union fill is far beyond 50%.
	for i := 0; i < 1500; i++ {
		seen(t, f, hashSig(i), 0)
	}
	warnings := saturationWarnings(r)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %d, want 1: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "FRUGAL_DUPLICATE_CAPACITY") {
		t.Errorf("warning %q does not name FRUGAL_DUPLICATE_CAPACITY", warnings[0])
	}

	// Still saturated, but the warning does not repeat.
	for i := 1500; i < 3000; i++ {
		seen(t, f, hashSig(i), 0)
	}
	if got := len(saturationWarnings(r)); got != 1 {
		t.Errorf("warnings after more inserts = %d, want 1", got)
	}

	// Clear re-arms the warning for the next fill.
	f.Clear()
	for i := 0; i < 1500; i++ {
		seen(t, f, hashSig(i), 0)
	}
	if got := len(saturationWarnings(r)); got != 2 {
		t.Errorf("warnings after Clear and refill = %d, want 2", got)
	}
}

func TestDuplicateFilterNoWarningAtHealthyOccupancy(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	r := record(t)
	f := frugal.NewBloomFilterForTests(100_000, 0.01, 2, time.Hour)
	for i := 0; i < 2000; i++ {
		seen(t, f, hashSig(i), 0)
	}
	if got := len(saturationWarnings(r)); got != 0 {
		t.Errorf("warnings = %d, want 0", got)
	}
}

func TestDuplicateFilterAllocationFailureLatches(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	r := record(t)
	// An absurd capacity makes the bit-array allocation fail. Config clamps keep
	// this out of production; the filter still must not retry per call.
	f := frugal.NewBloomFilterForTests(math.MaxInt/16, 0.01, 2, time.Hour)
	s := filterSig("abcd1234abcd1234")
	if state, err := f.SeenBeforeAt(s, 0); err == nil || state != "" {
		t.Fatalf("first call = %q/%v, want an error", state, err)
	}
	for _, atMs := range []int64{0, 1} {
		if state, err := f.SeenBeforeAt(s, atMs); err != nil || state != "" {
			t.Errorf("later call = %q/%v, want empty and no error", state, err)
		}
	}
	if got := len(r.containing("duplicate filter allocation failed")); got != 1 {
		t.Errorf("allocation diagnostics = %d, want 1", got)
	}
}

func TestDuplicateFilterSizingParameters(t *testing.T) {
	tests := []struct {
		name     string
		capacity int
		fpRate   float64
		wantBits uint64
		wantK    int
	}{
		{"defaults", 1000, 0.01, 9586, 7},
		{"fp rate clamped up to 1e-6", 1000, 0, 28756, 20},
		{"fp rate clamped down to 0.5", 1000, 0.9, 1443, 1},
		{"capacity floor of one", 0, 0.01, 10, 7},
		{"negative capacity", -5, 0.5, 8, 6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bits, k := frugal.BloomParamsForTests(tt.capacity, tt.fpRate)
			if bits != tt.wantBits || k != tt.wantK {
				t.Errorf("bloomParams(%d, %v) = (%d, %d), want (%d, %d)",
					tt.capacity, tt.fpRate, bits, k, tt.wantBits, tt.wantK)
			}
		})
	}
	t.Run("higher capacity and lower fp rate cost more bits", func(t *testing.T) {
		small, _ := frugal.BloomParamsForTests(1000, 0.01)
		bigger, _ := frugal.BloomParamsForTests(10_000, 0.01)
		stricter, _ := frugal.BloomParamsForTests(1000, 0.0001)
		if bigger <= small || stricter <= small {
			t.Errorf("bits: small=%d bigger=%d stricter=%d", small, bigger, stricter)
		}
	})
}

// A hand-built Config literal leaves the duplicate fields at zero. Sizing and
// rotation must fall back to the Default* values instead of dividing by zero,
// allocating nothing, or rotating on every call.
func TestDuplicateFilterZeroValuedConfigUsesDefaults(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)

	zero := &frugal.Config{DuplicateDetection: true}
	f := frugal.SharedDuplicateFilterForTests(zero)
	if f == nil {
		t.Fatal("a zero-valued config with detection on produced no filter")
	}
	want := frugal.NewBloomFilterForTests(
		frugal.DefaultDuplicateCapacity, frugal.DefaultDuplicateFPRate,
		frugal.DefaultDuplicateGenerations, frugal.DefaultDuplicateWindow)
	wantBits, wantK, wantGens, wantRotate := want.Params()
	gotBits, gotK, gotGens, gotRotate := f.Params()
	if gotBits != wantBits || gotK != wantK || gotGens != wantGens || gotRotate != wantRotate {
		t.Errorf("params = (%d,%d,%d,%v), want the defaults (%d,%d,%d,%v)",
			gotBits, gotK, gotGens, gotRotate, wantBits, wantK, wantGens, wantRotate)
	}
	if wantRotate != frugal.DefaultDuplicateWindow/frugal.DefaultDuplicateGenerations {
		t.Errorf("default rotation = %v", wantRotate)
	}

	s := hashSig(1)
	if got := seen(t, f, s, 0); got != frugal.DupFirstSeen {
		t.Errorf("first = %q", got)
	}
	if got := seen(t, f, s, 1000); got != frugal.DupRepeatSeen {
		t.Errorf("second = %q, want repeat_seen (no rotation on a zero window)", got)
	}
	if got := seen(t, f, s, 10*time.Hour.Milliseconds()); got != frugal.DupFirstSeen {
		t.Errorf("after ten hours = %q, want first_seen", got)
	}

	t.Run("each zero or negative argument is defaulted on its own", func(t *testing.T) {
		for name, filter := range map[string]*frugal.BloomFilterForTests{
			"capacity":    frugal.NewBloomFilterForTests(0, 0.01, 2, time.Hour),
			"fp rate":     frugal.NewBloomFilterForTests(10_000, 0, 2, time.Hour),
			"generations": frugal.NewBloomFilterForTests(10_000, 0.01, 0, time.Hour),
			"window":      frugal.NewBloomFilterForTests(10_000, 0.01, 2, 0),
			"negatives":   frugal.NewBloomFilterForTests(-1, -1, -1, -time.Second),
		} {
			bits, k, gens, rotate := filter.Params()
			if bits != wantBits || k != wantK || gens != wantGens || rotate != wantRotate {
				t.Errorf("%s: params = (%d,%d,%d,%v), want the defaults", name, bits, k, gens, rotate)
			}
			if got := seen(t, filter, hashSig(7), 0); got != frugal.DupFirstSeen {
				t.Errorf("%s: first = %q", name, got)
			}
			if got := seen(t, filter, hashSig(7), 1); got != frugal.DupRepeatSeen {
				t.Errorf("%s: second = %q", name, got)
			}
		}
	})
}

func TestDuplicateFilterSharedKillSwitchAndSingleton(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	enabled := &frugal.Config{
		DuplicateDetection: true, DuplicateWindow: time.Hour, DuplicateCapacity: 1000,
		DuplicateFPRate: 0.01, DuplicateGenerations: 2,
	}
	disabled := *enabled
	disabled.DuplicateDetection = false

	if frugal.SharedDuplicateFilterForTests(&disabled) != nil {
		t.Error("the kill switch must yield no filter")
	}
	if frugal.SharedDuplicateFilterForTests(nil) != nil {
		t.Error("a nil config must yield no filter")
	}
	a := frugal.SharedDuplicateFilterForTests(enabled)
	b := frugal.SharedDuplicateFilterForTests(enabled)
	if a == nil || !a.Same(b) {
		t.Error("the shared filter is not a singleton")
	}
	frugal.ResetPromptStateForTests()
	if c := frugal.SharedDuplicateFilterForTests(enabled); c.Same(a) {
		t.Error("reset did not drop the shared filter")
	}
}

func TestDuplicateFilterConcurrent(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	const (
		workers   = 32
		perWorker = 300
	)
	f := frugal.NewBloomFilterForTests(100_000, 0.01, 4, time.Hour)
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if _, err := f.SeenBeforeAt(hashSig(w*perWorker+i), int64(i)); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	// The shared singleton may be reset and reread while it is in use.
	config := &frugal.Config{DuplicateDetection: true}
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				shared := frugal.SharedDuplicateFilterForTests(config)
				if _, err := shared.SeenBefore(hashSig(i)); err != nil {
					errs <- err
					return
				}
				if i%50 == 0 {
					frugal.ResetPromptStateForTests()
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent call failed: %v", err)
	}
	// A Bloom filter has no false negatives: every inserted signature is found.
	for i := 0; i < workers*perWorker; i++ {
		if got := seen(t, f, hashSig(i), perWorker); got != frugal.DupRepeatSeen {
			t.Fatalf("signature %d reads %q after concurrent inserts, want repeat_seen", i, got)
		}
	}
}

func TestDuplicateFilterClearConcurrentWithSeenBefore(t *testing.T) {
	f := frugal.NewBloomFilterForTests(1000, 0.01, 2, time.Hour)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				if _, err := f.SeenBefore(hashSig(g*1000 + i)); err != nil {
					t.Errorf("SeenBefore: %v", err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			f.Clear()
		}
	}()
	wg.Wait()
}
