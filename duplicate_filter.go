// Time-and-size-limited (generational, rotating) Bloom filter backing the
// duplicate-request signal. It is process-local: it shares the Node and Python
// SDKs' defaults and bit-position derivation so the SDKs' duplicate statistics
// are comparable, not because signatures ever cross processes.
//
// A Bloom filter gives set membership with no false negatives (a true repeat is
// never missed, so duplicates are never under-counted) and a bounded, tunable
// false-positive rate, in fixed memory and O(k) per operation.
//
// Rotation is the time limit. There are G generations of bit arrays, one of them
// active. Every window/G the active index advances and the newly active
// generation is cleared, dropping the oldest signatures. Membership tests the
// union of all generations; inserts hit only the active one. A signature is
// therefore remembered for up to the window and then forgotten. Capacity is the
// expected number of distinct signatures across the whole window.
//
// Go calls are concurrent (the siblings are single-threaded or lock only the
// Python one), so all mutable state, including the rotation clock and the
// saturation counter, is guarded by one mutex.

package frugal

import (
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// saturationCheckInterval is how many insertions pass between occupancy
	// measurements; counting set bits is O(m/8), so amortizing keeps it cheap.
	saturationCheckInterval = 1024
	// saturationFillThreshold is the union occupancy at which the false-positive
	// rate is degraded enough to warn.
	saturationFillThreshold = 0.5
	// minRotateInterval floors the rotation step.
	minRotateInterval = time.Millisecond
)

// bloomParams sizes a Bloom filter for capacity expected insertions at
// false-positive rate fpRate: m = ceil(-N ln p / (ln 2)^2) bits and
// k = round(m / N * ln 2) hash positions.
func bloomParams(capacity int, fpRate float64) (m uint64, k int) {
	n := math.Max(1, float64(capacity))
	p := math.Min(math.Max(fpRate, 1e-6), 0.5)
	ln2 := math.Ln2
	bits := math.Max(8, math.Ceil(-n*math.Log(p)/(ln2*ln2)))
	hashes := math.Max(1, math.Round(bits/n*ln2))
	return uint64(bits), int(hashes)
}

// bloomOptions are the filter's tunables. A zero or negative value (a hand-built
// Config that never set the field) falls back to the Default* constants, so a
// zero-valued configuration still yields a working filter.
type bloomOptions struct {
	capacity    int
	fpRate      float64
	generations int
	window      time.Duration
}

func (o bloomOptions) withDefaults() bloomOptions {
	if o.capacity <= 0 {
		o.capacity = DefaultDuplicateCapacity
	}
	if !(o.fpRate > 0) {
		o.fpRate = DefaultDuplicateFPRate
	}
	if o.generations <= 0 {
		o.generations = DefaultDuplicateGenerations
	}
	if o.window <= 0 {
		o.window = DefaultDuplicateWindow
	}
	return o
}

// rotatingBloomFilter is the generational duplicate filter. The zero value is
// not usable; build one with newRotatingBloomFilter.
type rotatingBloomFilter struct {
	m           uint64
	k           int
	generations int
	rotate      time.Duration
	bytesPerGen uint64

	// base anchors the monotonic clock: time.Since(base) carries Go's monotonic
	// reading, so rotation neither freezes nor jumps when the wall clock steps.
	base time.Time

	mu               sync.Mutex
	bits             [][]byte
	activeIndex      int
	genStart         time.Duration
	disabled         bool
	insertsSince     int
	saturationWarned bool
}

func newRotatingBloomFilter(opts bloomOptions) *rotatingBloomFilter {
	opts = opts.withDefaults()
	m, k := bloomParams(opts.capacity, opts.fpRate)
	rotate := opts.window / time.Duration(opts.generations)
	if rotate < minRotateInterval {
		rotate = minRotateInterval
	}
	return &rotatingBloomFilter{
		m:           m,
		k:           k,
		generations: opts.generations,
		rotate:      rotate,
		bytesPerGen: (m + 7) / 8,
		base:        time.Now(),
	}
}

// seenBefore classifies a signature (hex, normally a SHA-256 digest) against the
// filter and inserts it, reading the monotonic clock. It returns DupFirstSeen or
// DupRepeatSeen, or "" when the filter is disabled by a failed allocation. The
// first call whose lazy allocation fails returns an error (after latching the
// disabled state), so the caller can record one internal error; later calls
// return "" silently.
func (f *rotatingBloomFilter) seenBefore(signature string) (string, error) {
	return f.seenBeforeAt(signature, time.Since(f.base))
}

// seenBeforeAt is seenBefore with an injectable clock: elapsed is the time since
// the filter's creation.
func (f *rotatingBloomFilter) seenBeforeAt(signature string, elapsed time.Duration) (string, error) {
	state, warnFill, err := f.classify(f.positions(signature), elapsed)
	if err != nil {
		emitLogOnce("duplicate_filter_alloc_failed", LevelError, fmt.Sprintf(
			"duplicate filter allocation failed (%d × %d bytes); duplicate detection disabled for this process. "+
				"Lower FRUGAL_DUPLICATE_CAPACITY / FRUGAL_DUPLICATE_GENERATIONS.",
			f.generations, f.bytesPerGen), nil)
		return "", err
	}
	if warnFill >= 0 {
		emitLog(LevelWarn, fmt.Sprintf(
			"duplicate filter is %s%% full — false-positive rate is degraded and repeat_seen counts are inflated. "+
				"Raise FRUGAL_DUPLICATE_CAPACITY above the number of distinct requests per window.",
			strconv.FormatFloat(math.Round(warnFill*100), 'f', -1, 64)), nil)
	}
	return state, nil
}

// classify does the locked part of seenBeforeAt; the deferred unlock keeps the
// mutex released even if a step panics. warnFill is the union occupancy when the
// saturation warning is due, else -1.
func (f *rotatingBloomFilter) classify(positions []uint64, elapsed time.Duration) (state string, warnFill float64, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.disabled {
		return "", -1, nil
	}
	if f.bits == nil {
		bits, err := f.allocate()
		if err != nil {
			f.disabled = true
			return "", -1, err
		}
		f.bits = bits
		f.genStart = elapsed
	}
	f.advance(elapsed)

	present := true
	for _, pos := range positions {
		byteIndex, mask := pos>>3, byte(1)<<(pos&7)
		set := false
		for g := range f.bits {
			if f.bits[g][byteIndex]&mask != 0 {
				set = true
				break
			}
		}
		if !set {
			present = false
			break
		}
	}
	active := f.bits[f.activeIndex]
	for _, pos := range positions {
		active[pos>>3] |= byte(1) << (pos & 7)
	}

	warnFill = -1.0
	f.insertsSince++
	if f.insertsSince >= saturationCheckInterval {
		f.insertsSince = 0
		if !f.saturationWarned {
			if fill := f.unionFill(); fill >= saturationFillThreshold {
				f.saturationWarned = true
				warnFill = fill
			}
		}
	}
	if present {
		return DupRepeatSeen, warnFill, nil
	}
	return DupFirstSeen, warnFill, nil
}

// allocate builds the bit arrays, converting an allocation panic (an absurd
// size) into an error. The caller holds the mutex.
func (f *rotatingBloomFilter) allocate() (bits [][]byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			bits, err = nil, fmt.Errorf("duplicate filter allocation failed: %v", recovered)
		}
	}()
	bits = make([][]byte, f.generations)
	for g := range bits {
		bits[g] = make([]byte, f.bytesPerGen)
	}
	return bits, nil
}

// clear drops all state, re-arming the saturation warning and the allocation
// latch.
func (f *rotatingBloomFilter) clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bits = nil
	f.activeIndex = 0
	f.genStart = 0
	f.insertsSince = 0
	f.saturationWarned = false
	f.disabled = false
}

// advance rotates for each elapsed slot, clearing each newly active generation.
// The caller holds the mutex and has allocated the bits.
func (f *rotatingBloomFilter) advance(elapsed time.Duration) {
	since := elapsed - f.genStart
	if since < f.rotate {
		return
	}
	steps := int64(since / f.rotate)
	clears := min(int64(f.generations), steps)
	for s := int64(0); s < clears; s++ {
		f.activeIndex = (f.activeIndex + 1) % f.generations
		clear(f.bits[f.activeIndex])
	}
	f.genStart += time.Duration(steps) * f.rotate
}

// unionFill is the set-bit fraction of the union of all generations, the
// quantity membership actually tests. The caller holds the mutex.
func (f *rotatingBloomFilter) unionFill() float64 {
	var set uint64
	for index := uint64(0); index < f.bytesPerGen; index++ {
		var union byte
		for g := range f.bits {
			union |= f.bits[g][index]
		}
		set += uint64(popcount8(union))
	}
	return float64(set) / float64(f.m)
}

func popcount8(b byte) int {
	n := 0
	for ; b != 0; b &= b - 1 {
		n++
	}
	return n
}

// positions derives the k bit positions from the signature by double hashing
// (Kirsch-Mitzenmacher): h1 and h2 are the first and second big-endian 32-bit
// words of the digest, read from its hex form, and bit i is (h1 + i*h2) mod m.
// h2|1 avoids a degenerate even stride. A malformed signature reads as zero
// words, so classification degrades instead of failing.
func (f *rotatingBloomFilter) positions(signature string) []uint64 {
	h1 := uint64(hexWord(signature, 0))
	h2 := uint64(hexWord(signature, 8) | 1)
	out := make([]uint64, f.k)
	for i := range out {
		out[i] = (h1 + uint64(i)*h2) % f.m
	}
	return out
}

// hexWord parses the 8 hex characters of signature starting at from as an
// unsigned 32-bit word; a short or non-hex slice is 0.
func hexWord(signature string, from int) uint32 {
	if len(signature) < from+8 {
		return 0
	}
	word, err := strconv.ParseUint(signature[from:from+8], 16, 32)
	if err != nil {
		return 0
	}
	return uint32(word)
}

var (
	sharedDuplicateFilter   atomic.Pointer[rotatingBloomFilter]
	sharedDuplicateFilterMu sync.Mutex
)

// getSharedDuplicateFilter returns the process-wide filter, or nil when
// duplicate detection is off (nothing is constructed then). The filter is sized
// from config on first use; a later config is ignored.
func getSharedDuplicateFilter(config *Config) *rotatingBloomFilter {
	if config == nil || !config.DuplicateDetection {
		return nil
	}
	if existing := sharedDuplicateFilter.Load(); existing != nil {
		return existing
	}
	sharedDuplicateFilterMu.Lock()
	defer sharedDuplicateFilterMu.Unlock()
	if existing := sharedDuplicateFilter.Load(); existing != nil {
		return existing
	}
	created := newRotatingBloomFilter(bloomOptions{
		capacity:    config.DuplicateCapacity,
		fpRate:      config.DuplicateFPRate,
		generations: config.DuplicateGenerations,
		window:      config.DuplicateWindow,
	})
	sharedDuplicateFilter.Store(created)
	return created
}

// resetSharedDuplicateFilter drops the shared filter. A goroutine already
// holding the old one keeps using it safely; the next lookup builds a new one.
func resetSharedDuplicateFilter() {
	sharedDuplicateFilterMu.Lock()
	defer sharedDuplicateFilterMu.Unlock()
	sharedDuplicateFilter.Store(nil)
}
