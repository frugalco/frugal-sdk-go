// Probes: metrics an agent adds to test a cost hypothesis.
//
// A probe is a counter / histogram named frugal.probe.<name> with bounded
// labels (declared values only), the call site, a hypothesis id and an expiry.
// Content never leaves the process: labels take only values from the declared
// set, numbers are numbers, and repeat-ratio key material is hashed in-process
// and never exported or logged.
//
// Safe by construction, like every other entry point: invalid options give a
// no-op probe, and no internal failure ever propagates to the host.
//
// Probes are created straight from the SDK's own meter provider, so they emit
// no per-component duplicate series, and they resolve their call site without
// the FRUGAL_MAX_CALL_SITES budget (they neither use it up nor register in it).

package frugal

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// ProbeOptions configures a probe created with Probe.
type ProbeOptions struct {
	// Name is the metric suffix: frugal.probe.<Name>. It matches
	// ^[a-z0-9_]{1,60}$.
	Name string
	// HypothesisID is the hypothesis this probe tests. It matches
	// ^hyp_[0-9a-f]{10}$.
	HypothesisID string
	// Expires is an ISO date (YYYY-MM-DD). The probe records through the end of
	// that UTC day (inclusive); every later call is a no-op. It may be at most
	// 366 days after today (UTC, at creation); a later date gives a no-op probe.
	Expires string
	// Labels maps each declared label key to its allowed values. A call may only
	// use declared keys and declared values.
	Labels map[string][]string
	// SampleRate is the probability in (0, 1] that a call records. The zero
	// value means unset and records every call (rate 1); a negative, NaN or
	// greater-than-1 rate is invalid and gives a no-op probe.
	SampleRate float64
}

// RepeatRatioProbeOptions configures a probe created with RepeatRatioProbe.
type RepeatRatioProbeOptions struct {
	// Name, HypothesisID and Expires are as in ProbeOptions.
	Name         string
	HypothesisID string
	Expires      string
	// WindowSeconds: a key seen again within this many seconds of its last
	// sighting is a hit. It must be positive and finite.
	WindowSeconds float64
	// MaxKeys bounds the distinct hashed keys held in memory, in [1, 1000000].
	MaxKeys int
	// SampleRate is as in ProbeOptions: zero means unset (rate 1).
	SampleRate float64
}

// ProbeHandle records counter and histogram points for one probe. A nil handle
// and the handle of a probe created with invalid options are safe no-ops.
type ProbeHandle struct {
	core *probeCore
}

// RepeatRatioHandle records repeat-ratio points for one probe. A nil handle and
// the handle of a probe created with invalid options are safe no-ops.
type RepeatRatioHandle struct {
	core *probeCore
	keys *timedKeySet
}

const (
	maxProbeLabelKeys      = 8
	maxProbeValuesPerLabel = 50
	maxProbeValueLength    = 64
	maxProbeKeysLimit      = 1_000_000
	maxProbeExpiryDays     = 366

	probeOutcomeLabel = "outcome"
	probeOutcomeHit   = "hit"
	probeOutcomeMiss  = "miss"

	probeKeyBytes = 16
)

var (
	probeNameRE      = regexp.MustCompile(`^[a-z0-9_]{1,60}$`)
	probeHypothesis  = regexp.MustCompile(`^hyp_[0-9a-f]{10}$`)
	probeDateRE      = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	probeLabelKeyRE  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	probeCounterDesc = "Hypothesis probe counter."
	probeHistDesc    = "Hypothesis probe histogram."
)

type probeKind string

const (
	probeCounter   probeKind = "counter"
	probeHistogram probeKind = "histogram"
)

// --- test hooks (not part of the public API) ---------------------------------

type probeClock struct {
	now    func() time.Time
	random func() float64
}

var (
	realProbeClock = probeClock{now: time.Now, random: rand.Float64}
	probeClockMu   sync.RWMutex
	currentClock   = realProbeClock

	// probeFailureHook, when non-nil, runs just before a point is recorded so
	// tests can make emission fail or panic. Production never assigns it.
	probeFailureHook func()
)

func probeClockNow() time.Time {
	probeClockMu.RLock()
	defer probeClockMu.RUnlock()
	return currentClock.now()
}

func probeClockRandom() float64 {
	probeClockMu.RLock()
	defer probeClockMu.RUnlock()
	return currentClock.random()
}

// setProbeClockForTests overrides the wall clock and/or the sampling
// randomness; a nil function keeps the real one.
func setProbeClockForTests(now func() time.Time, random func() float64) {
	clock := realProbeClock
	if now != nil {
		clock.now = now
	}
	if random != nil {
		clock.random = random
	}
	probeClockMu.Lock()
	currentClock = clock
	probeClockMu.Unlock()
}

// resetProbesForTests restores the real clock and drops the cached instruments,
// the kind claims and the failure hook.
func resetProbesForTests() {
	probeClockMu.Lock()
	currentClock = realProbeClock
	probeClockMu.Unlock()

	probeCacheMu.Lock()
	probeCache = nil
	probeCacheMu.Unlock()

	probeKindMu.Lock()
	clear(probeKinds)
	probeKindMu.Unlock()

	probeFailureHook = nil
}

// --- lazy instruments --------------------------------------------------------

type probeInstrumentSet struct {
	provider   *sdkmetric.MeterProvider
	counters   map[string]metric.Float64Counter
	histograms map[string]metric.Float64Histogram
}

var (
	probeCacheMu sync.Mutex
	// probeCache holds the instruments of ONE provider: a test (or a shutdown
	// plus rebuild) that swaps the provider replaces the set, so an instrument
	// bound to the old provider is never reused and the cache stays bounded.
	probeCache *probeInstrumentSet
)

func probeMeter(provider *sdkmetric.MeterProvider) metric.Meter {
	return provider.Meter(instrumentationName, metric.WithInstrumentationVersion(Version))
}

// probeSet returns the cache for provider; the caller holds probeCacheMu.
func probeSet(provider *sdkmetric.MeterProvider) *probeInstrumentSet {
	if probeCache == nil || probeCache.provider != provider {
		probeCache = &probeInstrumentSet{
			provider:   provider,
			counters:   make(map[string]metric.Float64Counter),
			histograms: make(map[string]metric.Float64Histogram),
		}
	}
	return probeCache
}

func probeCounterFor(provider *sdkmetric.MeterProvider, name string) (metric.Float64Counter, error) {
	probeCacheMu.Lock()
	defer probeCacheMu.Unlock()
	set := probeSet(provider)
	if existing, ok := set.counters[name]; ok {
		return existing, nil
	}
	created, err := probeMeter(provider).Float64Counter(name,
		metric.WithUnit(UnitEvent), metric.WithDescription(probeCounterDesc))
	if err != nil {
		return nil, err
	}
	set.counters[name] = created
	return created, nil
}

func probeHistogramFor(provider *sdkmetric.MeterProvider, name string) (metric.Float64Histogram, error) {
	probeCacheMu.Lock()
	defer probeCacheMu.Unlock()
	set := probeSet(provider)
	if existing, ok := set.histograms[name]; ok {
		return existing, nil
	}
	created, err := probeMeter(provider).Float64Histogram(name,
		metric.WithDescription(probeHistDesc))
	if err != nil {
		return nil, err
	}
	set.histograms[name] = created
	return created, nil
}

// One instrument kind per probe name per process: the first call that records
// (one that passed the config, expiry, label, value and sampling checks)
// claims the kind; a later call of the other kind is dropped. A dropped or
// sampled-out call claims nothing.
var (
	probeKindMu sync.Mutex
	probeKinds  = make(map[string]probeKind)
)

// probeKindOf returns the kind that owns name, if any, without claiming it.
func probeKindOf(name string) (probeKind, bool) {
	probeKindMu.Lock()
	defer probeKindMu.Unlock()
	claimed, ok := probeKinds[name]
	return claimed, ok
}

// claimProbeKind returns the kind that owns name after this call: kind itself
// for the first caller or a repeat of the same kind, the earlier kind otherwise.
func claimProbeKind(name string, kind probeKind) probeKind {
	probeKindMu.Lock()
	defer probeKindMu.Unlock()
	if claimed, ok := probeKinds[name]; ok {
		return claimed
	}
	probeKinds[name] = kind
	return kind
}

// --- validation --------------------------------------------------------------

// probeCore is the validated, immutable state of one probe.
type probeCore struct {
	name         string
	metric       string
	hypothesisID string
	// expiresBefore is the exclusive upper bound: the first instant after the
	// expiry UTC day.
	expiresBefore time.Time
	declared      map[string]map[string]struct{}
	sampleRate    float64
	// sampleRateLabel is the frugal.sample_rate value; empty when the probe is
	// unsampled (rate 1).
	sampleRateLabel string
}

func safeProbeName(raw string) string {
	runes := []rune(raw)
	if len(runes) > 60 {
		runes = runes[:60]
	}
	return string(runes)
}

func rejectProbeOptions(rawName, reason string) {
	name := safeProbeName(rawName)
	emitLogOnce("probe_invalid:"+name+":"+reason, LevelWarn,
		"probe "+name+" ignored: "+reason+"; the probe is a no-op", nil)
}

// parseProbeExpiry returns the first instant after the UTC expiry day, and the
// expiry day itself, or ok=false when raw is not a real YYYY-MM-DD date.
// Years 0001-0099 are rejected, as the Node and Python SDKs reject them.
func parseProbeExpiry(raw string) (before time.Time, day time.Time, ok bool) {
	if !probeDateRE.MatchString(raw) {
		return time.Time{}, time.Time{}, false
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil || parsed.Year() < 100 {
		return time.Time{}, time.Time{}, false
	}
	return parsed.AddDate(0, 0, 1), parsed, true
}

// jsLength is the string's length in UTF-16 code units, the unit the Node SDK
// measures label values in.
func jsLength(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// parseProbeLabelSpec validates the declared labels, returning a reason string
// when they are invalid.
func parseProbeLabelSpec(raw map[string][]string) (map[string]map[string]struct{}, string) {
	out := make(map[string]map[string]struct{}, len(raw))
	if len(raw) > maxProbeLabelKeys {
		return nil, fmt.Sprintf("at most %d label keys are allowed", maxProbeLabelKeys)
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		values := raw[key]
		if !probeLabelKeyRE.MatchString(key) {
			return nil, "label keys must match /^[a-z][a-z0-9_]{0,39}$/"
		}
		if len(values) == 0 {
			return nil, "each label needs a non-empty array of allowed values"
		}
		if len(values) > maxProbeValuesPerLabel {
			return nil, fmt.Sprintf("at most %d allowed values per label", maxProbeValuesPerLabel)
		}
		set := make(map[string]struct{}, len(values))
		for _, value := range values {
			if value == "" || jsLength(value) > maxProbeValueLength {
				return nil, fmt.Sprintf(
					"allowed label values must be non-empty strings of at most %d characters",
					maxProbeValueLength)
			}
			set[value] = struct{}{}
		}
		out[key] = set
	}
	return out, ""
}

// formatSampleRate renders a rate in (0, 1) exactly as JavaScript's
// String(rate) does, so every SDK emits the same frugal.sample_rate bytes:
// plain decimal down to 1e-6, then exponent form with no "+" and no leading
// zeros on the exponent ("1e-7", "1.5e-7").
func formatSampleRate(rate float64) string {
	if rate >= 1e-6 {
		return strconv.FormatFloat(rate, 'f', -1, 64)
	}
	text := strconv.FormatFloat(rate, 'e', -1, 64)
	mantissa, exponent, found := strings.Cut(text, "e")
	if !found {
		return text
	}
	sign := ""
	switch {
	case strings.HasPrefix(exponent, "-"):
		sign = "-"
		exponent = exponent[1:]
	case strings.HasPrefix(exponent, "+"):
		exponent = exponent[1:]
	}
	exponent = strings.TrimLeft(exponent, "0")
	if exponent == "" {
		exponent = "0"
	}
	return mantissa + "e" + sign + exponent
}

// buildProbeCore validates the options shared by both probe kinds. It returns
// nil after a warn-once rejection.
func buildProbeCore(name, hypothesisID, expires string, rate float64, labels map[string][]string) *probeCore {
	if !probeNameRE.MatchString(name) {
		rejectProbeOptions(name, "name must match /^[a-z0-9_]{1,60}$/")
		return nil
	}
	if !probeHypothesis.MatchString(hypothesisID) {
		rejectProbeOptions(name, "hypothesisId must match /^hyp_[0-9a-f]{10}$/")
		return nil
	}
	expiresBefore, expiryDay, ok := parseProbeExpiry(expires)
	if !ok {
		rejectProbeOptions(name, "expires must be an ISO date (YYYY-MM-DD)")
		return nil
	}
	now := probeClockNow().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if expiryDay.After(today.AddDate(0, 0, maxProbeExpiryDays)) {
		rejectProbeOptions(name,
			fmt.Sprintf("expires must be at most %d days after today (UTC)", maxProbeExpiryDays))
		return nil
	}
	if rate == 0 {
		rate = 1
	} else if !(rate > 0 && rate <= 1) {
		rejectProbeOptions(name, "sampleRate must be in (0, 1]")
		return nil
	}
	declared, reason := parseProbeLabelSpec(labels)
	if reason != "" {
		rejectProbeOptions(name, reason)
		return nil
	}
	core := &probeCore{
		name:          name,
		metric:        MetricProbePrefix + name,
		hypothesisID:  hypothesisID,
		expiresBefore: expiresBefore,
		declared:      declared,
		sampleRate:    rate,
	}
	if rate < 1 {
		core.sampleRateLabel = formatSampleRate(rate)
	}
	return core
}

// --- emission ----------------------------------------------------------------

// checkLabels validates call labels against the declared set; ok=false
// means the call is dropped.
func (c *probeCore) checkLabels(labels map[string]string) ([]attribute.KeyValue, bool) {
	if len(labels) == 0 {
		return nil, true
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	attrs := make([]attribute.KeyValue, 0, len(keys))
	for _, key := range keys {
		allowed, declared := c.declared[key]
		if !declared {
			emitLogOnce("probe_label:"+c.name+":key", LevelWarn,
				"probe "+c.name+": a label key is not declared; call dropped", nil)
			return nil, false
		}
		value := labels[key]
		if _, ok := allowed[value]; !ok {
			emitLogOnce("probe_label:"+c.name+":value", LevelWarn,
				fmt.Sprintf("probe %s: a value for label %q is outside the declared set; call dropped",
					c.name, key), nil)
			return nil, false
		}
		attrs = append(attrs, attribute.String(AttrFrugalProbeLabelPrefix+key, value))
	}
	return attrs, true
}

// emit runs the emission pipeline for one call. It never panics: a failure is
// reported on the debug channel and as an internal_errors point.
func (c *probeCore) emit(kind probeKind, value float64, labels map[string]string) {
	c.emitWith(processConfig(), kind, value, labels)
}

// emitWith is emit with an already loaded config (nil records nothing).
func (c *probeCore) emitWith(config *Config, kind probeKind, value float64, labels map[string]string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			reportProbeFailure(config, recovered)
		}
	}()

	if config == nil {
		return
	}
	if !probeClockNow().Before(c.expiresBefore) {
		emitLogOnce("probe_expired:"+c.name, LevelWarn,
			fmt.Sprintf("probe %s (%s) expired; further calls are no-ops", c.name, c.hypothesisID), nil)
		return
	}
	if claimed, ok := probeKindOf(c.name); ok && claimed != kind {
		warnProbeKind(c.name, claimed, kind)
		return
	}
	labelAttrs, ok := c.checkLabels(labels)
	if !ok {
		return
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		emitLogOnce("probe_value:"+c.name, LevelWarn,
			fmt.Sprintf("probe %s: value must be a finite number; call dropped", c.name), nil)
		return
	}
	if kind == probeCounter && value < 0 {
		emitLogOnce("probe_value:"+c.name, LevelWarn,
			fmt.Sprintf("probe %s: a counter value must not be negative; call dropped", c.name), nil)
		return
	}
	if c.sampleRate < 1 && probeClockRandom() >= c.sampleRate {
		return
	}
	// A call that reaches here records, so it claims the kind; another
	// goroutine may have claimed the other kind since the early check.
	if claimed := claimProbeKind(c.name, kind); claimed != kind {
		warnProbeKind(c.name, claimed, kind)
		return
	}
	// Uncapped: probe sites neither use up nor register in the process-wide
	// gen-AI call-site budget.
	caller := resolveCallerUncapped(config)

	attrs := make([]attribute.KeyValue, 0, 6+len(labelAttrs))
	attrs = append(attrs,
		attribute.String(AttrFrugalHypothesisID, c.hypothesisID),
		attribute.String(AttrFrugalProjectID, config.ProjectID),
		attribute.String(AttrFrugalCallerFile, caller.file),
		attribute.String(AttrFrugalCallerFunction, caller.function),
	)
	attrs = append(attrs, labelAttrs...)
	if config.CustomerID != "" {
		attrs = append(attrs, attribute.String(AttrFrugalCustomerID, config.CustomerID))
	}
	// Points stay unscaled; the reader scales totals by this label.
	if c.sampleRateLabel != "" {
		attrs = append(attrs, attribute.String(AttrFrugalSampleRate, c.sampleRateLabel))
	}

	if hook := probeFailureHook; hook != nil {
		hook()
	}

	// Probes bypass component fan-out on purpose: they are created straight
	// from the SDK's own meter provider, so no per-component duplicate series.
	built, err := getInstruments(config)
	if err != nil {
		// getInstruments already reported the build failure once.
		return
	}
	ctx := context.Background()
	if kind == probeCounter {
		counter, err := probeCounterFor(built.provider, c.metric)
		if err != nil {
			reportProbeFailure(config, err)
			return
		}
		counter.Add(ctx, value, metric.WithAttributes(attrs...))
		return
	}
	histogram, err := probeHistogramFor(built.provider, c.metric)
	if err != nil {
		reportProbeFailure(config, err)
		return
	}
	histogram.Record(ctx, value, metric.WithAttributes(attrs...))
}

func warnProbeKind(name string, claimed, kind probeKind) {
	emitLogOnce("probe_kind:"+name, LevelWarn,
		fmt.Sprintf("probe %s is already a %s; %s calls under the same name are dropped",
			name, claimed, kind), nil)
}

// reportProbeFailure records a probe emission failure on the debug channel and,
// when the SDK is already initialized, as a
// frugal.gen_ai.internal_errors{stage=probe} point. Like
// reportEmissionFailure it never forces initialization and cannot panic.
func reportProbeFailure(config *Config, recovered any) {
	defer func() {
		_ = recover()
	}()
	failureType := fmt.Sprintf("%T", recovered)
	emitLogOnce("probe_failed", LevelError, "probe emission failed: "+failureType, nil)
	if config == nil {
		return
	}
	current := currentInstruments()
	if current == nil {
		return
	}
	current.internalErrors.Add(context.Background(), 1,
		internalErrorAttrs(config, StageProbe, failureType, ""))
}

// --- public API --------------------------------------------------------------

// Probe creates a probe. Invalid options return a no-op probe and a warn-once
// debug message; the host never sees a panic. Create a probe once (a package
// variable), not per request. Probe is a no-op while the SDK is unconfigured or
// disabled.
func Probe(opts ProbeOptions) (handle *ProbeHandle) {
	defer func() {
		if recover() != nil {
			handle = &ProbeHandle{}
		}
	}()
	return &ProbeHandle{core: buildProbeCore(opts.Name, opts.HypothesisID, opts.Expires, opts.SampleRate, opts.Labels)}
}

// Count adds 1 to the probe's counter. labels may only use declared keys and
// declared values; any other key or value drops the whole call.
func (p *ProbeHandle) Count(labels map[string]string) {
	p.CountN(labels, 1)
}

// CountN adds value to the probe's counter. The value must be finite and not
// negative; it need not be an integer.
func (p *ProbeHandle) CountN(labels map[string]string, value float64) {
	if p == nil || p.core == nil {
		return
	}
	p.core.emit(probeCounter, value, labels)
}

// Observe records a histogram sample. The value must be finite.
func (p *ProbeHandle) Observe(value float64, labels map[string]string) {
	if p == nil || p.core == nil {
		return
	}
	p.core.emit(probeHistogram, value, labels)
}

// timedKeySet is a time-windowed, size-bounded set of hashed keys. The list is
// in recency order (a refreshed key moves to the back), so eviction only ever
// looks at the front. It is safe for concurrent use.
type timedKeySet struct {
	mu      sync.Mutex
	window  time.Duration
	maxKeys int
	order   *list.List
	index   map[[probeKeyBytes]byte]*list.Element
}

type timedKey struct {
	key    [probeKeyBytes]byte
	seenAt time.Time
}

func newTimedKeySet(window time.Duration, maxKeys int) *timedKeySet {
	return &timedKeySet{
		window:  window,
		maxKeys: maxKeys,
		order:   list.New(),
		index:   make(map[[probeKeyBytes]byte]*list.Element),
	}
}

// touch reports whether key was last seen within the window, and refreshes it
// either way. The sighting time is read under s.mu, so concurrent touches
// keep seenAt and the list order monotonic.
func (s *timedKeySet) touch(key [probeKeyBytes]byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := probeClockNow()
	hit := false
	if element, ok := s.index[key]; ok {
		entry, _ := element.Value.(*timedKey)
		hit = now.Sub(entry.seenAt) < s.window
		entry.seenAt = now
		s.order.MoveToBack(element)
	} else {
		s.index[key] = s.order.PushBack(&timedKey{key: key, seenAt: now})
	}
	s.evict(now)
	return hit
}

func (s *timedKeySet) size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.order.Len()
}

// evict drops entries from the front while the set is over maxKeys or the
// oldest entry is outside the window. The caller holds s.mu.
func (s *timedKeySet) evict(now time.Time) {
	for {
		front := s.order.Front()
		if front == nil {
			return
		}
		entry, _ := front.Value.(*timedKey)
		if s.order.Len() <= s.maxKeys && now.Sub(entry.seenAt) < s.window {
			return
		}
		s.order.Remove(front)
		delete(s.index, entry.key)
	}
}

// RepeatRatioProbe creates a repeat-ratio probe: Record hashes key material
// in-process and counts frugal.probe.outcome=hit|miss on the counter
// frugal.probe.<Name>, a hit when the same key was seen within WindowSeconds of
// its last sighting. The hash set is bounded by MaxKeys (oldest evicted first),
// lives in the handle (create it once, not per request) and is per process:
// repeats across processes or pods are not seen. Sampling thins only the
// counted points; the key set always updates.
func RepeatRatioProbe(opts RepeatRatioProbeOptions) (handle *RepeatRatioHandle) {
	defer func() {
		if recover() != nil {
			handle = &RepeatRatioHandle{}
		}
	}()
	declared := map[string][]string{probeOutcomeLabel: {probeOutcomeHit, probeOutcomeMiss}}
	core := buildProbeCore(opts.Name, opts.HypothesisID, opts.Expires, opts.SampleRate, declared)
	if core == nil {
		return &RepeatRatioHandle{}
	}
	if !(opts.WindowSeconds > 0) || math.IsInf(opts.WindowSeconds, 0) {
		rejectProbeOptions(core.name, "windowSeconds must be a positive number")
		return &RepeatRatioHandle{}
	}
	if opts.MaxKeys < 1 || opts.MaxKeys > maxProbeKeysLimit {
		rejectProbeOptions(core.name,
			fmt.Sprintf("maxKeys must be an integer in [1, %d]", maxProbeKeysLimit))
		return &RepeatRatioHandle{}
	}
	window := time.Duration(math.MaxInt64)
	if seconds := opts.WindowSeconds * float64(time.Second); seconds < float64(math.MaxInt64) {
		window = time.Duration(seconds)
	}
	return &RepeatRatioHandle{core: core, keys: newTimedKeySet(window, opts.MaxKeys)}
}

// RecordString is Record for string key material.
func (r *RepeatRatioHandle) RecordString(keyMaterial string) {
	r.Record([]byte(keyMaterial))
}

// Record hashes keyMaterial in-process (the first 16 bytes of its SHA-256) and
// counts frugal.probe.outcome=hit|miss. The material is never exported or
// logged.
func (r *RepeatRatioHandle) Record(keyMaterial []byte) {
	if r == nil || r.core == nil || r.keys == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	config := processConfig()
	if config == nil {
		return
	}
	if !probeClockNow().Before(r.core.expiresBefore) {
		// emit owns the expiry no-op and its warn-once message.
		r.core.emitWith(config, probeCounter, 1, map[string]string{probeOutcomeLabel: probeOutcomeMiss})
		return
	}
	digest := sha256.Sum256(keyMaterial)
	var key [probeKeyBytes]byte
	copy(key[:], digest[:probeKeyBytes])
	outcome := probeOutcomeMiss
	if r.keys.touch(key) {
		outcome = probeOutcomeHit
	}
	r.core.emitWith(config, probeCounter, 1, map[string]string{probeOutcomeLabel: outcome})
}
