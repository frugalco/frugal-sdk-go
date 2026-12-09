// OpenTelemetry meter provider, exporters, and the instruments the SDK emits to.
//
// The provider is built lazily on first use and is deliberately PRIVATE: the SDK
// never calls otel.SetMeterProvider, so a host application that has already
// configured its own global provider is left untouched.
//
// Five behaviors in this file exist purely to keep instrumentation honest in
// production:
//
//   - Every instrument gets the FRUGAL_MAX_SERIES_PER_INSTRUMENT cardinality
//     limit instead of OTel's 2000, and the exporter wrapper reports each
//     instrument that still overflows it.
//   - Export temporality is pinned in code (frugalTemporality): Counter,
//     Histogram and ObservableCounter are DELTA, everything else CUMULATIVE,
//     and neither the host's environment nor the wrapped exporter can steer it.
//   - The duration, agent-turn, output-cap-utilization and token-usage
//     histograms get explicit bucket boundaries through Views. OTel's defaults
//     are tuned for millisecond-scale RPCs and would collapse each of those
//     distributions into one or two buckets.
//   - Every exporter is health-wrapped, so a wrong endpoint or a bad token
//     surfaces as one debug error instead of its dropped intervals going
//     unnoticed.
//   - When FRUGAL_COMPONENTS is set, instruments fan out: each emission produces
//     the canonical project-level series plus one extra series per component.
//
// A failed build is cached like a successful one, so it is not retried on every
// call. Shutting down drops the cached instruments (or failure), so a later
// call rebuilds lazily.

package frugal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutmetric"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
)

// durationBuckets returns the explicit bucket boundaries for the operation
// duration histogram, in seconds.
//
// OTel's default boundaries (0, 5, 10, 25, 50, 75, 100, 250, 500, …) are tuned
// for long-running operations. LLM calls almost always finish in 0.05s-30s, so
// the defaults drop every sample into the (0, 5] bucket and
// histogram_quantile() then reports the same P50/P95 for every call site. These
// boundaries give visible P50/P95/P99 spread for realistic LLM workloads.
//
// A fresh slice is returned on every call because the aggregation takes
// ownership of the one it is given.
func durationBuckets() []float64 {
	return slices.Clone(OperationDurationBoundaries[:])
}

// outputCapUtilizationBuckets returns the explicit boundaries for the
// output-cap-utilization histogram. It is a 0..1 ratio, so OTel's defaults
// would put every sample in the first bucket; the edges are dense near 1.0.
// The top bucket (0.99, 1.0] holds both near-cap and at-cap calls (see
// OutputCapUtilizationBoundaries). Fresh slice per call.
func outputCapUtilizationBuckets() []float64 {
	return slices.Clone(OutputCapUtilizationBoundaries[:])
}

// tokenUsageBuckets returns the explicit boundaries for the token-usage
// histogram. Token counts span 1 to millions; the edges include the
// long-context pricing thresholds (100K, 200K, 272K) so the share of calls
// above them reads straight off the buckets. Fresh slice per call.
func tokenUsageBuckets() []float64 {
	return slices.Clone(TokenUsageBoundaries[:])
}

// explicitBucketView registers explicit histogram bucket boundaries for one
// instrument.
func explicitBucketView(name string, boundaries []float64) sdkmetric.Option {
	return sdkmetric.WithView(sdkmetric.NewView(
		sdkmetric.Instrument{Name: name},
		sdkmetric.Stream{
			Aggregation: sdkmetric.AggregationExplicitBucketHistogram{Boundaries: boundaries},
		},
	))
}

// agentTurnBuckets returns the explicit bucket boundaries for the agent-turn
// histogram.
//
// Same reasoning as durationBuckets: OTel's default boundaries are tuned for
// durations, not integer turn counts, so a real agent run (typically 1-30
// turns, occasionally more on long tool loops) would collapse into one or two
// buckets. The set matches the Node and Python SDKs. A fresh slice is returned
// on every call because the aggregation takes ownership of it.
func agentTurnBuckets() []float64 {
	return []float64{1, 2, 3, 4, 5, 6, 8, 10, 12, 15, 20, 25, 30, 40, 50, 75, 100}
}

// counter is the SDK-internal view of a monotonic counter. Both the plain and
// the component fan-out implementations satisfy it, so the emission layer is
// written once and never has to know whether fan-out is configured.
//
// Attributes are passed as a slice rather than as metric.RecordOption values so
// the fan-out implementation can cheaply append the component attribute.
type counter interface {
	Add(ctx context.Context, value int64, attrs []attribute.KeyValue)
}

// histogram is the SDK-internal view of a histogram, the counterpart of counter.
//
// All histograms are float64 even where the underlying quantity is a token
// count. This keeps one code path for fan-out and matches the Node and Python
// SDKs, whose generic histograms are double-valued on the wire.
type histogram interface {
	Record(ctx context.Context, value float64, attrs []attribute.KeyValue)
}

// baseCounter is the non-fanning implementation of counter.
type baseCounter struct{ inner metric.Int64Counter }

// Add records value against the single project-level series.
func (c baseCounter) Add(ctx context.Context, value int64, attrs []attribute.KeyValue) {
	c.inner.Add(ctx, value, metric.WithAttributes(attrs...))
}

// baseHistogram is the non-fanning implementation of histogram.
type baseHistogram struct{ inner metric.Float64Histogram }

// Record records value against the single project-level series.
func (h baseHistogram) Record(ctx context.Context, value float64, attrs []attribute.KeyValue) {
	h.inner.Record(ctx, value, metric.WithAttributes(attrs...))
}

// fanoutCounter emits the base series plus one series per configured component.
type fanoutCounter struct {
	inner      metric.Int64Counter
	components []attribute.KeyValue
}

// Add records value once without a component label — the canonical
// project-level series — then once per component. The project total is
// therefore queryable without double counting.
func (c fanoutCounter) Add(ctx context.Context, value int64, attrs []attribute.KeyValue) {
	c.inner.Add(ctx, value, metric.WithAttributes(attrs...))
	for _, component := range c.components {
		c.inner.Add(ctx, value, metric.WithAttributes(withComponent(attrs, component)...))
	}
}

// fanoutHistogram is the histogram counterpart of fanoutCounter.
type fanoutHistogram struct {
	inner      metric.Float64Histogram
	components []attribute.KeyValue
}

// Record records value against the base series and then once per component.
func (h fanoutHistogram) Record(ctx context.Context, value float64, attrs []attribute.KeyValue) {
	h.inner.Record(ctx, value, metric.WithAttributes(attrs...))
	for _, component := range h.components {
		h.inner.Record(ctx, value, metric.WithAttributes(withComponent(attrs, component)...))
	}
}

// withComponent returns a NEW slice holding attrs plus the component label.
//
// The copy is mandatory, not defensive: metric.WithAttributes hands the slice to
// attribute.NewSet, which sorts and de-duplicates IN PLACE. Reusing one scratch
// slice across components would let the previous emission's sort scramble the
// slot the component attribute is written into.
func withComponent(attrs []attribute.KeyValue, component attribute.KeyValue) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(attrs)+1)
	out = append(out, attrs...)
	return append(out, component)
}

// instruments is the set of metric instruments the SDK emits to, together with
// the provider that owns them.
type instruments struct {
	provider          *sdkmetric.MeterProvider
	operationDuration histogram
	tokenUsage        histogram
	calls             counter
	cacheReadTokens   histogram
	cacheWriteTokens  histogram
	// cacheWriteTokensByTTL is a counter, not a histogram, so the existing
	// cache_write_tokens histogram keeps its one-record-per-call _count.
	cacheWriteTokensByTTL counter
	reasoningTokens       histogram
	errors                counter
	internalErrors        counter
	outputCapUtilization  histogram
	agentTurns            histogram
	historyDepth          histogram
	// The prompt-analyzer instruments, all on the default aggregation.
	fewShotCount         histogram
	fewShotTokens        histogram
	noiseRatio           histogram
	structuredOutputHint counter
	cachePrefixStable    counter
	duplicateRequests    counter
}

var (
	// instrumentsMu serializes construction so exactly one provider is built.
	instrumentsMu sync.Mutex
	// loadedInstruments is the lazily built singleton. It is an atomic pointer
	// rather than a plain field because the fast path reads it without taking
	// instrumentsMu, and plain double-checked locking is a data race in Go.
	loadedInstruments atomic.Pointer[instruments]
	// cachedBuildFailure remembers a failed build exactly like a success is
	// remembered. The configuration that failed will fail the same way on every
	// retry, and each retry would construct a provider and an exporter only to
	// tear them down again, once per customer call. It is atomic for the same
	// lock-free fast path as loadedInstruments, and cleared by shutdownMetrics
	// and the test resets.
	cachedBuildFailure atomic.Pointer[buildFailure]
	// buildInstrumentsFunc is buildInstruments, indirected only so the test
	// suite can make the build fail; no environment does so reliably.
	buildInstrumentsFunc = buildInstruments
)

// buildFailure wraps a cached build error for atomic storage.
type buildFailure struct{ err error }

// getInstruments returns the cached instruments, building the meter provider on
// first use. A build failure is reported once through the debug channel, cached,
// and returned to every later call without rebuilding, until shutdownMetrics
// clears it.
func getInstruments(config *Config) (*instruments, error) {
	if cached := loadedInstruments.Load(); cached != nil {
		return cached, nil
	}
	if failure := cachedBuildFailure.Load(); failure != nil {
		return nil, failure.err
	}
	instrumentsMu.Lock()
	defer instrumentsMu.Unlock()
	if cached := loadedInstruments.Load(); cached != nil {
		return cached, nil
	}
	if failure := cachedBuildFailure.Load(); failure != nil {
		return nil, failure.err
	}
	built, err := buildInstrumentsFunc(config)
	if err != nil {
		cachedBuildFailure.Store(&buildFailure{err: err})
		emitLog(LevelError, "failed to initialize metrics: "+err.Error(), nil)
		return nil, err
	}
	loadedInstruments.Store(built)
	return built, nil
}

// currentInstruments returns the built instruments, or nil when the SDK has not
// initialized them yet. Failure paths use it so that reporting a failure can
// never itself force initialization.
func currentInstruments() *instruments {
	return loadedInstruments.Load()
}

// buildInstruments constructs the exporter, the periodic reader, and the
// provider behind it.
func buildInstruments(config *Config) (*instruments, error) {
	exporter, err := buildExporter(context.Background(), config)
	if err != nil {
		return nil, err
	}
	reader := sdkmetric.NewPeriodicReader(exporter, sdkmetric.WithInterval(config.ExportInterval))
	return buildFromReader(config, reader)
}

// buildFromReader builds the provider and instruments on top of an already
// constructed reader. Splitting it out from buildInstruments is what lets tests
// substitute a ManualReader and read points back synchronously.
func buildFromReader(config *Config, reader sdkmetric.Reader) (*instruments, error) {
	res, err := buildResource(config)
	if err != nil {
		return nil, err
	}
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
		// Provider-wide, NOT per-View: a per-View limit covers only the
		// instruments that View matches, so an instrument added later would
		// silently sit at OTel's default of 2000 attribute sets and start
		// merging series into {otel.metric.overflow=true}. The explicit option
		// also takes precedence over OTEL_GO_X_CARDINALITY_LIMIT.
		//
		// Zero passes straight through: OTel Go treats a limit <= 0 as "no
		// limit", so FRUGAL_MAX_SERIES_PER_INSTRUMENT=0 is truly unlimited here.
		// (The Node SDK has no off switch and maps 0 to 1,000,000 instead.)
		sdkmetric.WithCardinalityLimit(config.MaxSeriesPerInstrument),
		explicitBucketView(MetricOperationDuration, durationBuckets()),
		explicitBucketView(MetricAgentTurns, agentTurnBuckets()),
		explicitBucketView(MetricOutputCapUtilization, outputCapUtilizationBuckets()),
		explicitBucketView(MetricTokenUsage, tokenUsageBuckets()),
	)
	meter := provider.Meter(instrumentationName, metric.WithInstrumentationVersion(Version))

	builder := &instrumentBuilder{meter: meter, components: componentAttrs(config.Components)}
	built := &instruments{
		provider: provider,
		operationDuration: builder.histogram(MetricOperationDuration, UnitSeconds,
			"Duration of AI client operations.", fanOut),
		tokenUsage: builder.histogram(MetricTokenUsage, UnitToken,
			"Token usage reported by the provider.", fanOut),
		calls: builder.counter(MetricCalls, UnitCall,
			"Count of AI client operation calls.", fanOut),
		cacheReadTokens: builder.histogram(MetricCacheReadTokens, UnitToken,
			"Tokens served from provider prompt cache.", fanOut),
		cacheWriteTokens: builder.histogram(MetricCacheWriteTokens, UnitToken,
			"Tokens written to provider prompt cache.", fanOut),
		cacheWriteTokensByTTL: builder.counter(MetricCacheWriteTokensByTTL, UnitToken,
			"Tokens written to provider prompt cache, split by cache TTL "+
				"(unknown when the provider reports no TTL breakdown).", fanOut),
		reasoningTokens: builder.histogram(MetricReasoningTokens, UnitToken,
			"Reasoning / extended thinking tokens billed at output rate.", fanOut),
		errors: builder.counter(MetricErrors, UnitError,
			"Count of errors raised by AI client operations.", fanOut),
		// internal_errors is a process-level diagnostic about the SDK itself,
		// not about the customer's traffic, so it is deliberately NOT fanned
		// out across components.
		internalErrors: builder.counter(MetricInternalErrors, UnitError,
			"Count of frugal-metrics internal failures (instrumentation bugs).", noFanOut),
		outputCapUtilization: builder.histogram(MetricOutputCapUtilization, UnitRatio,
			"Ratio of output_tokens to the request's max_tokens cap (0 to 1).", fanOut),
		agentTurns: builder.histogram(MetricAgentTurns, UnitTurn,
			"Model-response turns completed by an agent invocation.", fanOut),
		// Default aggregation, as in the Node SDK: no explicit-bucket view.
		historyDepth: builder.histogram(MetricHistoryDepth, UnitMessage,
			"Number of messages in the request payload.", fanOut),
		fewShotCount: builder.histogram(MetricFewShotCount, UnitExample,
			"Count of consecutive user/assistant pairs preceding the final user message "+
				"in single-turn calls.", fanOut),
		fewShotTokens: builder.histogram(MetricFewShotTokens, UnitToken,
			"Approximate token size of the few-shot example block "+
				"(the user/assistant pairs counted by few_shot_count).", fanOut),
		noiseRatio: builder.histogram(MetricNoiseRatio, UnitRatio,
			"Ratio of noise characters (HTML tags, base64 runs, large whitespace) "+
				"to total input characters.", fanOut),
		structuredOutputHint: builder.counter(MetricStructuredOutputHint, UnitCall,
			"Count of calls whose prompt asks for structured output in prose "+
				"without using tools or response_format.", fanOut),
		cachePrefixStable: builder.counter(MetricCachePrefixStable, UnitCall,
			"Per-call-site comparison of a request block's hash to the previous call. "+
				"Stable=true when the hash matches.", fanOut),
		duplicateRequests: builder.counter(MetricDuplicateRequests, UnitCall,
			"Per-call request-duplication state (first_seen | repeat_seen) "+
				"from a time-windowed signature filter.", fanOut),
	}
	if builder.err != nil {
		// Do not leak a half-built provider (and its reader goroutine).
		_ = provider.Shutdown(context.Background())
		return nil, builder.err
	}
	return built, nil
}

// Readability constants for instrumentBuilder's fan-out argument.
const (
	fanOut   = true
	noFanOut = false
)

// componentAttrs precomputes the frugal.component attribute for each configured
// component so fan-out emissions never rebuild them.
func componentAttrs(components []string) []attribute.KeyValue {
	if len(components) == 0 {
		return nil
	}
	attrs := make([]attribute.KeyValue, 0, len(components))
	for _, component := range components {
		attrs = append(attrs, attribute.String(AttrFrugalComponent, component))
	}
	return attrs
}

// buildResource assembles the OTel resource shared by every emitted point.
//
// service.name takes the customer suffix when one is configured and otherwise
// stays flat: server-side, VMAuth injects the tenant label from the bearer
// token, so a missing customer id is not a problem.
func buildResource(config *Config) (*resource.Resource, error) {
	serviceName := "frugal-metrics"
	if config.CustomerID != "" {
		serviceName = "frugal-metrics-" + config.CustomerID
	}
	attrs := []attribute.KeyValue{
		attribute.String("service.name", serviceName),
		attribute.String(AttrFrugalProjectID, config.ProjectID),
		attribute.String(AttrFrugalTemporality, "delta"),
	}
	if config.CustomerID != "" {
		attrs = append(attrs, attribute.String(AttrFrugalCustomerID, config.CustomerID))
	}
	return resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(resource.Default().SchemaURL(), attrs...),
	)
}

// instrumentBuilder creates instruments, accumulating any construction errors so
// the caller can report them all at once instead of failing on the first.
type instrumentBuilder struct {
	meter      metric.Meter
	components []attribute.KeyValue
	err        error
}

// counter builds an int64 counter, wrapping it for component fan-out when asked.
func (b *instrumentBuilder) counter(name, unit, description string, fanOutSeries bool) counter {
	inner, err := b.meter.Int64Counter(name,
		metric.WithUnit(unit), metric.WithDescription(description))
	if err != nil {
		b.err = errors.Join(b.err, fmt.Errorf("building counter %s: %w", name, err))
		return nil
	}
	if !fanOutSeries || len(b.components) == 0 {
		return baseCounter{inner: inner}
	}
	return fanoutCounter{inner: inner, components: b.components}
}

// histogram builds a float64 histogram, wrapping it for component fan-out when
// asked.
func (b *instrumentBuilder) histogram(name, unit, description string, fanOutSeries bool) histogram {
	inner, err := b.meter.Float64Histogram(name,
		metric.WithUnit(unit), metric.WithDescription(description))
	if err != nil {
		b.err = errors.Join(b.err, fmt.Errorf("building histogram %s: %w", name, err))
		return nil
	}
	if !fanOutSeries || len(b.components) == 0 {
		return baseHistogram{inner: inner}
	}
	return fanoutHistogram{inner: inner, components: b.components}
}

// buildExporter returns the configured exporter, already health-wrapped.
//
// The console (stdout) exporter is chosen only by an explicit opt-in,
// FRUGAL_METRICS_EXPORTER=console (see Config.UseConsoleExporter); the endpoint
// and headers are ignored in that mode.
func buildExporter(ctx context.Context, config *Config) (sdkmetric.Exporter, error) {
	if config.UseConsoleExporter {
		emitLog(LevelInfo, "FRUGAL_METRICS_EXPORTER=console; using console exporter", nil)
		inner, err := stdoutmetric.New(stdoutmetric.WithTemporalitySelector(frugalTemporality))
		if err != nil {
			return nil, fmt.Errorf("building console exporter: %w", err)
		}
		return wrapExporterForHealth(inner, identityOf(config)), nil
	}
	// WithEndpointURL, never WithEndpoint: the configured URL already carries
	// its full path (…/opentelemetry/v1/metrics). WithEndpoint treats its
	// argument as host-only and re-appends /v1/metrics, silently producing a
	// doubled path that the backend rejects.
	inner, err := otlpmetrichttp.New(ctx,
		otlpmetrichttp.WithEndpointURL(config.OTLPEndpoint),
		otlpmetrichttp.WithHeaders(config.OTLPHeaderMap),
		otlpmetrichttp.WithTemporalitySelector(frugalTemporality),
	)
	if err != nil {
		return nil, fmt.Errorf("building OTLP exporter: %w", err)
	}
	return wrapExporterForHealth(inner, identityOf(config)), nil
}

// otelMetricOverflow is the attribute OTel's metrics SDK stamps on the single
// merged series it creates once an instrument exceeds its cardinality limit.
// It is OTel's own wire key, not a Frugal convention, so it lives here beside
// the only code that reads it rather than in semconv.go.
const otelMetricOverflow attribute.Key = "otel.metric.overflow"

// overflowMessage is the diagnostic logged the first time an instrument is seen
// overflowing, shared byte-for-byte with the Node SDK.
func overflowMessage(instrument string) string {
	return "OTel per-instrument cardinality limit exceeded on " + instrument +
		": further attribute sets are merged into a single {" + string(otelMetricOverflow) +
		": true} series with every other label dropped. Raise FRUGAL_MAX_SERIES_PER_INSTRUMENT, " +
		"or lower FRUGAL_MAX_CALL_SITES / FRUGAL_MAX_MODELS."
}

// exporterIdentity is the attribution identity stamped on the diagnostics the
// exporter wrapper emits. The wrapper is built before any instrument exists and
// cannot reach a Config later, so the identity is captured at construction.
type exporterIdentity struct {
	projectID  string
	customerID string
}

// identityOf extracts the exporter identity from a configuration.
func identityOf(config *Config) exporterIdentity {
	return exporterIdentity{projectID: config.ProjectID, customerID: config.CustomerID}
}

// healthCheckingExporter wraps an inner exporter. It pins export temporality to
// frugalTemporality, ignoring the inner exporter's own preference, and adds two
// diagnostics that never alter the exported data.
//
// Export failures: a failed export is not replayed. Under delta temporality
// its interval is lost, and the periodic reader just moves on to the next
// tick, so without this a wrong endpoint, an expired token, or a down backend
// is completely invisible to the customer. The diagnostic is emitted on the
// FIRST failure after a success (the 0->1 edge) and re-arms on the next
// success, so a flapping backend produces one alert per failure run rather
// than one per export tick. This is why the signal does NOT use the debug
// once-keys: it must be repeatable.
//
// Cardinality overflow: each export is scanned for points OTel merged into its
// overflow series, and each affected instrument is reported once (see
// noteOverflow).
type healthCheckingExporter struct {
	inner    sdkmetric.Exporter
	identity exporterIdentity

	mu                  sync.Mutex
	consecutiveFailures int
	// logged and counted are per wrapper, so the "already reported" memory
	// lives and dies with the reader it was built for. Two sets, not one: the
	// wrapper exists before any instrument does, so the first export can find
	// no internal_errors counter to add to. logged retires the debug line as
	// soon as it fires; counted is written only once the counter add returned.
	// Both are bounded by the number of instruments.
	logged  map[string]struct{}
	counted map[string]struct{}
}

// wrapExporterForHealth wraps an exporter so its temporality is pinned to
// frugalTemporality, persistent export failures emit one de-duplicated error,
// and overflowing instruments are reported once each, stamped with identity.
func wrapExporterForHealth(inner sdkmetric.Exporter, identity exporterIdentity) sdkmetric.Exporter {
	return &healthCheckingExporter{
		inner:    inner,
		identity: identity,
		logged:   make(map[string]struct{}),
		counted:  make(map[string]struct{}),
	}
}

// scanForOverflow returns the names of the instruments in data that carry a
// data point in OTel's overflow series, de-duplicated and in order.
//
// It is pure and panic-guarded: it runs on every export tick against data the
// SDK does not own, so any surprise yields whatever was collected so far
// rather than a panic on the export path. An aggregation type it does not know
// is skipped.
func scanForOverflow(data *metricdata.ResourceMetrics) (found []string) {
	defer func() { _ = recover() }()
	if data == nil {
		return nil
	}
	seen := make(map[string]struct{})
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if _, dup := seen[metric.Name]; dup {
				continue
			}
			if hasOverflowPoint(metric.Data) {
				seen[metric.Name] = struct{}{}
				found = append(found, metric.Name)
			}
		}
	}
	return found
}

// hasOverflowPoint reports whether any data point of an aggregation carries
// the otel.metric.overflow attribute.
func hasOverflowPoint(data metricdata.Aggregation) bool {
	switch typed := data.(type) {
	case metricdata.Sum[int64]:
		return anyOverflow(typed.DataPoints, func(p metricdata.DataPoint[int64]) attribute.Set { return p.Attributes })
	case metricdata.Sum[float64]:
		return anyOverflow(typed.DataPoints, func(p metricdata.DataPoint[float64]) attribute.Set { return p.Attributes })
	case metricdata.Gauge[int64]:
		return anyOverflow(typed.DataPoints, func(p metricdata.DataPoint[int64]) attribute.Set { return p.Attributes })
	case metricdata.Gauge[float64]:
		return anyOverflow(typed.DataPoints, func(p metricdata.DataPoint[float64]) attribute.Set { return p.Attributes })
	case metricdata.Histogram[int64]:
		return anyOverflow(typed.DataPoints, func(p metricdata.HistogramDataPoint[int64]) attribute.Set { return p.Attributes })
	case metricdata.Histogram[float64]:
		return anyOverflow(typed.DataPoints, func(p metricdata.HistogramDataPoint[float64]) attribute.Set { return p.Attributes })
	case metricdata.ExponentialHistogram[int64]:
		return anyOverflow(typed.DataPoints,
			func(p metricdata.ExponentialHistogramDataPoint[int64]) attribute.Set { return p.Attributes })
	case metricdata.ExponentialHistogram[float64]:
		return anyOverflow(typed.DataPoints,
			func(p metricdata.ExponentialHistogramDataPoint[float64]) attribute.Set { return p.Attributes })
	default:
		return false
	}
}

// anyOverflow reports whether any point's attribute set holds the overflow key.
func anyOverflow[P any](points []P, attrsOf func(P) attribute.Set) bool {
	for _, point := range points {
		set := attrsOf(point)
		if set.HasValue(otelMetricOverflow) {
			return true
		}
	}
	return false
}

// noteOverflow reports each overflowing instrument in data: one debug error
// the first time it is seen, and one
// frugal.gen_ai.internal_errors{stage=otel_cardinality_overflow} point carrying
// the instrument name and the project/customer identity.
//
// The point is added only when instruments exist; until then the name stays
// uncounted so a later export still lands it, and it is marked counted only
// after the add returned, so a panicking counter cannot consume the one-shot.
// The add lands in the NEXT collection, so this never recurses. It is
// diagnostics only and panic-guarded: it can never change what Export does.
func (e *healthCheckingExporter) noteOverflow(data *metricdata.ResourceMetrics) {
	defer func() { _ = recover() }()
	names := scanForOverflow(data)
	if len(names) == 0 {
		return
	}

	var toLog []string
	e.mu.Lock()
	func() {
		defer e.mu.Unlock()
		for _, name := range names {
			if _, done := e.logged[name]; !done {
				e.logged[name] = struct{}{}
				toLog = append(toLog, name)
			}
			if _, done := e.counted[name]; done {
				continue
			}
			built := currentInstruments()
			if built == nil {
				continue
			}
			if e.countOverflow(built, name) {
				e.counted[name] = struct{}{}
			}
		}
	}()

	// Logged outside the lock: the customer callback must not be able to
	// serialize or deadlock the export path.
	for _, name := range toLog {
		emitLog(LevelError, overflowMessage(name), map[string]any{AttrFrugalInstrument: name})
	}
}

// countOverflow adds the overflow point for one instrument, reporting whether
// the add returned normally.
func (e *healthCheckingExporter) countOverflow(built *instruments, name string) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	// Identity goes on the POINT, as on the cap-hit points: product queries
	// scope on the frugal.project_id point label, not on resource attributes.
	attrs := make([]attribute.KeyValue, 0, 4)
	if e.identity.projectID != "" {
		attrs = append(attrs, attribute.String(AttrFrugalProjectID, e.identity.projectID))
	}
	if e.identity.customerID != "" {
		attrs = append(attrs, attribute.String(AttrFrugalCustomerID, e.identity.customerID))
	}
	attrs = append(attrs,
		attribute.String(AttrFrugalInternalErrorStage, StageOTelCardinalityOverflow),
		attribute.String(AttrFrugalInstrument, name),
	)
	built.internalErrors.Add(context.Background(), 1, attrs)
	return true
}

// frugalTemporality is the single place export temporality is decided. Counter,
// Histogram and ObservableCounter are exported as DELTA; every other kind
// (UpDownCounter, ObservableUpDownCounter, gauges, anything added later) stays
// CUMULATIVE. It is pinned in code and deliberately ignores
// OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE; there is no FRUGAL_
// override either.
//
// Delta delivery is best-effort per interval: an export that still fails after
// the OTLP exporter's own retries drops that interval rather than folding it
// into the next export, and a retry after a lost response can deliver an
// interval twice. healthCheckingExporter surfaces the failure run but
// deliberately does not replay batches.
func frugalTemporality(kind sdkmetric.InstrumentKind) metricdata.Temporality {
	switch kind {
	case sdkmetric.InstrumentKindCounter,
		sdkmetric.InstrumentKindHistogram,
		sdkmetric.InstrumentKindObservableCounter:
		return metricdata.DeltaTemporality
	default:
		return metricdata.CumulativeTemporality
	}
}

// Temporality returns the pinned Frugal selector, never the wrapped exporter's
// own preference, so the wire temporality cannot be steered from the host's
// environment.
func (e *healthCheckingExporter) Temporality(kind sdkmetric.InstrumentKind) metricdata.Temporality {
	return frugalTemporality(kind)
}

// Aggregation delegates to the wrapped exporter so its preferred aggregation is
// preserved.
func (e *healthCheckingExporter) Aggregation(kind sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return e.inner.Aggregation(kind)
}

// Export reports any cardinality overflow in data, then forwards to the
// wrapped exporter and tracks its consecutive failures. The returned error is
// always the wrapped exporter's, unchanged.
func (e *healthCheckingExporter) Export(ctx context.Context, data *metricdata.ResourceMetrics) error {
	e.noteOverflow(data)
	err := e.inner.Export(ctx, data)

	e.mu.Lock()
	if err == nil {
		e.consecutiveFailures = 0
		e.mu.Unlock()
		return nil
	}
	e.consecutiveFailures++
	firstOfRun := e.consecutiveFailures == 1
	e.mu.Unlock()

	if firstOfRun {
		emitLog(LevelError, "metric export failing", map[string]any{"error": err.Error()})
	}
	return err
}

// ForceFlush delegates to the wrapped exporter.
func (e *healthCheckingExporter) ForceFlush(ctx context.Context) error {
	return e.inner.ForceFlush(ctx)
}

// Shutdown delegates to the wrapped exporter.
func (e *healthCheckingExporter) Shutdown(ctx context.Context) error {
	return e.inner.Shutdown(ctx)
}

// flushMetrics forces an immediate export of buffered metrics, keeping the
// provider recording. It is a no-op when the SDK never initialized.
func flushMetrics(ctx context.Context) error {
	current := loadedInstruments.Load()
	if current == nil {
		return nil
	}
	return current.provider.ForceFlush(ctx)
}

// shutdownMetrics flushes and tears down the provider, dropping the cached
// instruments (or the cached build failure) so a later call rebuilds lazily. It
// is a no-op when the SDK never initialized, and is safe to call repeatedly.
func shutdownMetrics(ctx context.Context) error {
	instrumentsMu.Lock()
	current := loadedInstruments.Swap(nil)
	cachedBuildFailure.Store(nil)
	instrumentsMu.Unlock()
	if current == nil {
		return nil
	}
	return current.provider.Shutdown(ctx)
}

// setInstrumentsForTests installs a pre-built instrument set as the singleton.
func setInstrumentsForTests(built *instruments) {
	instrumentsMu.Lock()
	defer instrumentsMu.Unlock()
	loadedInstruments.Store(built)
	cachedBuildFailure.Store(nil)
}

// resetInstrumentsForTests drops the singleton and any cached build failure,
// shutting down any provider it held. Shutdown failures are ignored — a test
// teardown must not fail a test.
func resetInstrumentsForTests() {
	instrumentsMu.Lock()
	current := loadedInstruments.Swap(nil)
	cachedBuildFailure.Store(nil)
	instrumentsMu.Unlock()
	if current != nil {
		_ = current.provider.Shutdown(context.Background())
	}
}
