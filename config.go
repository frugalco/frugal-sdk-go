// Environment-variable configuration loading.
//
// All configuration comes from env vars — there is no init API. When a required
// variable is missing, LoadConfig returns nil and every public entry point
// no-ops. A single warning is emitted on the first such no-op.
//
// Minimum required production config (two env vars; console mode needs only
// FRUGAL_PROJECT_ID):
//
//	FRUGAL_API_KEY     — per-customer bearer token (Frugal mints these per tenant)
//	FRUGAL_PROJECT_ID  — the Frugal project this deployment belongs to. Stats are
//	                     attributed per project (file/function is unique within a
//	                     project), so the same repo deployed across microservices
//	                     does not collide. Frugal shows this value in the UI.
//
// Everything else has sensible defaults:
//
//   - Endpoint and authentication come only from FRUGAL_-prefixed variables, so
//     the SDK never crosses wires with the host's own OTel pipeline: the
//     generic OTEL_EXPORTER_OTLP_ENDPOINT and OTEL_EXPORTER_OTLP_HEADERS are
//     never read. The endpoint is FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT (an empty
//     value is treated as unset), else
//     https://metrics.frugal.co/opentelemetry/v1/metrics. TLS, compression
//     and timeout stay host-tunable through the standard OTEL_EXPORTER_OTLP_*
//     variables the OTel exporter reads itself. Export temporality is pinned in
//     code (delta for counters and histograms, cumulative otherwise) and
//     OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE is ignored.
//   - FRUGAL_METRICS_EXPORTER is "otlp" (default) or "console" (print metrics
//     to stdout; the API key, endpoint and headers are ignored, so only
//     FRUGAL_PROJECT_ID is required). Any other value warns once and uses otlp.
//   - FRUGAL_REPO_ROOT defaults to the working directory (the strip prefix for
//     frugal.caller_file)
//   - FRUGAL_CUSTOMER_ID is optional; when unset, the tenant label (injected
//     server-side by VMAuth from the bearer token) is the canonical customer
//     identifier and the frugal.customer_id label is omitted.
//   - FRUGAL_COMPONENTS is optional; a comma-separated list (e.g.
//     "ai-handler,reco"). When set, every metric is ALSO emitted once per
//     component (tagged frugal.component) on top of the base project-level
//     series, so usage can be viewed for the whole project (component absent)
//     or split by component.
//   - FRUGAL_CUSTOM_LABEL is optional; a comma-separated allowlist for
//     CallInfo.CustomLabel (first 20 entries honored). Values outside it are
//     reported as "other".
//   - FRUGAL_MAX_CALL_SITES (default 500), FRUGAL_MAX_MODELS (default 100) and
//     FRUGAL_MAX_SERIES_PER_INSTRUMENT (default 50000) are cardinality caps; 0
//     turns the cap off (for the series limit, 0 means unlimited). Integer
//     variables are digits only; anything else falls back to the default with
//     one warning. FRUGAL_COMPONENTS is capped at 10 after de-duplication.
//   - The prompt-analysis sample rate (envPromptAnalysisSampleRate, default 0.1,
//     a plain decimal within [0, 1]) and the duplicate-request detector
//     (envDuplicateDetection on by default, switched off by 0/false/no/off;
//     envDuplicateWindowSeconds 3600, at most 86400; envDuplicateCapacity 10000,
//     at most 1000000; envDuplicateFPRate 0.01, clamped to [1e-6, 0.5];
//     envDuplicateGenerations 2, at most 16). An unparseable value warns once
//     and uses the default; an out-of-range one warns once and uses the
//     default or the bound.
//
// Configuration is read from the environment once per process, the first time
// the SDK needs it, and kept until the process exits. A change to any FRUGAL_*
// variable, FRUGAL_DISABLED included, takes effect on the next restart. If the
// required variables are missing at that point, the SDK stays a no-op until the
// process restarts and logs one warning.

package frugal

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Environment variable names read by the SDK.
const (
	envAPIKey          = "FRUGAL_API_KEY"
	envCustomerID      = "FRUGAL_CUSTOMER_ID"
	envProjectID       = "FRUGAL_PROJECT_ID"
	envComponents      = "FRUGAL_COMPONENTS"
	envCustomProviders = "FRUGAL_CUSTOM_PROVIDERS"
	envCustomLabel     = "FRUGAL_CUSTOM_LABEL"
	envRepoRoot        = "FRUGAL_REPO_ROOT"
	envPathBlockList   = "FRUGAL_PATH_BLOCK_LIST"
	envDisabled        = "FRUGAL_DISABLED"

	// Namespaced overrides that take precedence over the bare FRUGAL_* names.
	// Use these when embedding the SDK in an app that already owns
	// FRUGAL_PROJECT_ID / FRUGAL_API_KEY for its own configuration (e.g. a
	// Frugal-product service). An empty override falls through to the bare name
	// rather than blanking the value.
	envMetricsProjectID = "FRUGAL_METRICS_PROJECT_ID"
	envMetricsAPIKey    = "FRUGAL_METRICS_API_KEY"

	envFrugalOTLPEndpoint = "FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT"
	envFrugalOTLPHeaders  = "FRUGAL_OTEL_EXPORTER_OTLP_HEADERS"
	envExportIntervalMS   = "FRUGAL_METRIC_EXPORT_INTERVAL_MS"
	envMaxCallSites       = "FRUGAL_MAX_CALL_SITES"
	envMaxSeries          = "FRUGAL_MAX_SERIES_PER_INSTRUMENT"
	envMaxModels          = "FRUGAL_MAX_MODELS"
	envMetricsExporter    = "FRUGAL_METRICS_EXPORTER"

	// Prompt-analysis sampling and duplicate-request detection.
	envPromptAnalysisSampleRate = "FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE"
	envDuplicateDetection       = "FRUGAL_DUPLICATE_REQUEST_DETECTION"
	envDuplicateWindowSeconds   = "FRUGAL_DUPLICATE_WINDOW_SECONDS"
	envDuplicateCapacity        = "FRUGAL_DUPLICATE_CAPACITY"
	envDuplicateFPRate          = "FRUGAL_DUPLICATE_FP_RATE"
	envDuplicateGenerations     = "FRUGAL_DUPLICATE_GENERATIONS"
)

// Configuration defaults.
const (
	// DefaultOTLPEndpoint is the Frugal metrics ingest URL. It is used verbatim
	// (path included) rather than having /v1/metrics appended to it.
	DefaultOTLPEndpoint = "https://metrics.frugal.co/opentelemetry/v1/metrics"
	// DefaultMaxCallSites bounds distinct attributed (file, function) pairs.
	DefaultMaxCallSites = 500
	// DefaultExportInterval is the periodic reader's export cadence.
	DefaultExportInterval = 60 * time.Second
	// DefaultMaxSeriesPerInstrument is the per-instrument OTel cardinality
	// limit (distinct attribute sets per collection), the same default as the
	// Node and Python SDKs. It replaces OTel Go's built-in 2000, which a busy
	// service exceeds once call sites, models and components multiply.
	DefaultMaxSeriesPerInstrument = 50000
	// DefaultMaxModels bounds distinct model strings across
	// gen_ai.request.model and gen_ai.response.model combined.
	DefaultMaxModels = 100
	// DefaultPromptAnalysisSampleRate is the share of (call site, minute)
	// buckets whose successful calls feed the sampled prompt analyzer.
	DefaultPromptAnalysisSampleRate = 0.1
	// DefaultDuplicateWindow is how long a request signature is remembered.
	DefaultDuplicateWindow = time.Hour
	// DefaultDuplicateCapacity is the per-generation signature capacity of the
	// duplicate filter.
	DefaultDuplicateCapacity = 10_000
	// DefaultDuplicateFPRate is the duplicate filter's target false-positive
	// rate.
	DefaultDuplicateFPRate = 0.01
	// DefaultDuplicateGenerations is the number of rotating filter generations.
	DefaultDuplicateGenerations = 2
	// maxCustomProviders bounds customer-registered provider names, keeping
	// gen_ai.system / gen_ai.provider.name cardinality bounded.
	maxCustomProviders = 10
	// maxComponents bounds FRUGAL_COMPONENTS. Each component multiplies every
	// fanned-out instrument's series count by one, so, like maxCustomLabels,
	// it is a literal with no env override.
	maxComponents = 10
	// maxCustomLabels bounds the frugal.custom_label allowlist. It is
	// deliberately a literal with no env override: the cap is the cardinality
	// contract for the label, so it must not be user-tunable.
	maxCustomLabels = 20

	// Upper bounds of the duplicate-detector knobs, shared with the Node and
	// Python SDKs. They bound the worst-case Bloom memory (about 58 MB at
	// capacity 1e6 across 16 generations at the floor fp rate) and keep the
	// filter from effectively never rotating.
	maxDuplicateWindowSeconds = 86_400
	maxDuplicateCapacity      = 1_000_000
	maxDuplicateGenerations   = 16
	// The fp-rate range the filter can honor; values outside it are clamped here,
	// with a warning, so the configured value equals the one the filter uses.
	minDuplicateFPRate = 1e-6
	maxDuplicateFPRate = 0.5
)

// Config is the resolved SDK configuration. A nil *Config means the SDK is
// disabled and every entry point is a guarded no-op.
type Config struct {
	// CustomerID is the optional customer label. When empty the tenant label
	// injected server-side by VMAuth identifies the customer instead, and
	// frugal.customer_id is omitted from metrics.
	CustomerID string
	// ProjectID is the Frugal project this deployment belongs to — the primary
	// attribution key. Always non-empty on a non-nil Config.
	ProjectID string
	// Components are optional logical components this deployment serves.
	// Metrics fan out one extra series per entry, tagged frugal.component.
	// Order-preserving, de-duplicated, and capped at 10.
	Components []string
	// CustomProviders are customer-registered provider names (beyond the
	// built-in registry) that pass through verbatim instead of being coerced to
	// "custom". Order-preserving, de-duplicated, and capped at 10.
	CustomProviders []string
	// CustomLabels is the allowlist for CallInfo.CustomLabel, read from
	// FRUGAL_CUSTOM_LABEL. Only the first 20 comma-separated entries count;
	// they are trimmed, empties are dropped, and duplicates are removed in
	// order. "other" is reserved as the coercion sentinel and never appears
	// here. A CustomLabel outside this list is reported as "other".
	CustomLabels []string
	// RepoRoot is the absolute, symlink-resolved prefix stripped from caller
	// files. Defaults to the working directory.
	RepoRoot string
	// PathBlockList holds repo-relative path prefixes whose frames are skipped
	// during caller attribution. Entries are trimmed of leading and trailing
	// slashes.
	PathBlockList []string
	// OTLPEndpoint is the resolved metrics ingest URL, used verbatim:
	// FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT, or DefaultOTLPEndpoint when that is
	// unset or empty. It is ignored when UseConsoleExporter is set.
	OTLPEndpoint string
	// UseConsoleExporter is true only when FRUGAL_METRICS_EXPORTER=console: an
	// explicit opt-in to print metrics to stdout instead of exporting them.
	// Endpoint and header variables are ignored in that mode.
	UseConsoleExporter bool
	// OTLPHeaders is the raw "k1=v1,k2=v2" header string, either taken from the
	// environment verbatim or built from the API key.
	OTLPHeaders string
	// OTLPHeaderMap is the header set handed to the exporter. From
	// FRUGAL_OTEL_EXPORTER_OTLP_HEADERS it is OTLPHeaders parsed into key/value
	// pairs (malformed parts dropped, keys and values trimmed, values
	// percent-decoded); from the API key it is the single Authorization bearer,
	// built directly so the opaque key is never decoded or split.
	OTLPHeaderMap map[string]string
	// ExportInterval is the periodic reader's export cadence.
	ExportInterval time.Duration
	// MaxCallSites caps distinct attributed (file, function) pairs before
	// overflow sentinels take over. Zero means unlimited.
	MaxCallSites int
	// MaxSeriesPerInstrument is the OTel cardinality limit applied to every
	// instrument, read from FRUGAL_MAX_SERIES_PER_INSTRUMENT. Past it, OTel
	// merges further attribute sets into one {otel.metric.overflow=true}
	// series with every other label dropped. Zero means no limit at all.
	MaxSeriesPerInstrument int
	// MaxModels caps distinct model strings, read from FRUGAL_MAX_MODELS. One
	// first-come-first-served registry is shared by the request and response
	// model labels; past the cap a new model is reported as Overflow. Zero
	// means unlimited.
	MaxModels int
	// PromptAnalysisSampleRate is the deterministic per-(call site, minute)
	// sampling rate of the prompt analyzer, read from the env var named by
	// envPromptAnalysisSampleRate. Always within [0, 1]; the default is 0.1.
	PromptAnalysisSampleRate float64
	// DuplicateDetection reports whether duplicate-request detection is on. It
	// defaults to true and is turned off only by an explicit 0/false/no/off.
	DuplicateDetection bool
	// DuplicateWindow is how long a request signature is remembered. Positive and
	// at most 24 hours; the default is one hour.
	DuplicateWindow time.Duration
	// DuplicateCapacity is the duplicate filter's per-generation capacity.
	// Between 1 and 1,000,000; the default is 10,000.
	DuplicateCapacity int
	// DuplicateFPRate is the duplicate filter's target false-positive rate.
	// Within [1e-6, 0.5]; the default is 0.01.
	DuplicateFPRate float64
	// DuplicateGenerations is the number of rotating filter generations.
	// Between 1 and 16; the default is 2.
	DuplicateGenerations int
}

var (
	configWarnMu     sync.Mutex
	configWarnedOnce bool
)

// truthy reports whether an env value is one of the accepted on-switches.
func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// warnConfigOnce emits the disabled warning at most once per process. The
// callback runs outside the lock so a slow callback cannot serialize loaders.
func warnConfigOnce(message string) {
	configWarnMu.Lock()
	if configWarnedOnce {
		configWarnMu.Unlock()
		return
	}
	configWarnedOnce = true
	configWarnMu.Unlock()

	emitLog(LevelWarn, "disabled: "+message, nil)
}

// resetConfigWarningStateForTests re-arms the one-shot disabled warning.
func resetConfigWarningStateForTests() {
	configWarnMu.Lock()
	defer configWarnMu.Unlock()
	configWarnedOnce = false
}

// firstNonEmptyEnv returns the first environment variable in names that is set
// to a non-empty value, mirroring the siblings' `||` fallthrough so an empty
// override does not blank the value behind it.
func firstNonEmptyEnv(names ...string) string {
	for _, name := range names {
		if value := os.Getenv(name); value != "" {
			return value
		}
	}
	return ""
}

// firstNonBlankTrimmedEnv returns the first of names whose value is not blank,
// trimmed of surrounding whitespace. It is for opaque secrets read from files,
// where a trailing newline is common: a whitespace-only value counts as unset
// and falls through, while inner characters such as % and , stay as given.
func firstNonBlankTrimmedEnv(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

// splitCSV splits a comma-separated env value, trimming each entry and dropping
// empties.
func splitCSV(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// LoadConfig parses the current environment and returns the resolved
// configuration, or nil when the SDK is disabled or misconfigured.
//
// It always reads the environment afresh and returns a new Config on every
// call; the SDK's own entry points do not call it per call but use the
// configuration loaded once per process on first use. As a side effect, the
// first nil return caused by missing required variables emits one warning
// through the debug channel. The FRUGAL_DISABLED kill switch returns nil
// silently. LoadConfig never panics.
func LoadConfig() *Config {
	if truthy(os.Getenv(envDisabled)) {
		return nil
	}

	customerID := os.Getenv(envCustomerID)
	// Prefer the namespaced overrides so the SDK can coexist with a host app
	// that uses FRUGAL_PROJECT_ID / FRUGAL_API_KEY for its own config.
	projectID := firstNonEmptyEnv(envMetricsProjectID, envProjectID)
	apiKey := firstNonBlankTrimmedEnv(envMetricsAPIKey, envAPIKey)

	// Header precedence, shared with the Node and Python SDKs: explicit
	// FRUGAL_OTEL_EXPORTER_OTLP_HEADERS wins, otherwise the bearer built from
	// the Frugal API key. The generic OTEL_EXPORTER_OTLP_HEADERS belongs to the
	// host's own OTel pipeline and is never read. Only the env-var header string
	// is parsed (and percent-decoded); the API key is an opaque secret, so its
	// bearer goes into the map verbatim.
	// A blank headers value counts as unset, like a blank API key.
	otlpHeaders := os.Getenv(envFrugalOTLPHeaders)
	if strings.TrimSpace(otlpHeaders) == "" {
		otlpHeaders = ""
	}
	otlpHeaderMap := parseHeaders(otlpHeaders)
	if otlpHeaders == "" && apiKey != "" {
		otlpHeaders = "Authorization=Bearer " + apiKey
		otlpHeaderMap = map[string]string{"Authorization": "Bearer " + apiKey}
	}

	// The exporter mode decides what is required: console prints to stdout, so
	// it needs only the project id (the attribution key); OTLP also needs some
	// auth (either FRUGAL_API_KEY or explicit headers carrying the bearer).
	useConsole := resolveUseConsoleExporter()
	var missing []string
	if projectID == "" {
		missing = append(missing, envProjectID)
	}
	// A headers value that parses to no pairs (e.g. "Authorization: Bearer x")
	// is not auth: it would export unauthenticated with no diagnostic. It still
	// outranks the API key, so it is reported as missing rather than silently
	// replaced by the key, and the warning names it so an operator with a valid
	// key is not sent looking at the key.
	if !useConsole && len(otlpHeaderMap) == 0 {
		if otlpHeaders != "" {
			missing = append(missing, envFrugalOTLPHeaders+" (set but has no key=value pairs)")
		} else {
			missing = append(missing, envAPIKey+" or "+envFrugalOTLPHeaders)
		}
	}
	if len(missing) > 0 {
		warnConfigOnce("missing required env vars: " + strings.Join(missing, ", "))
		return nil
	}

	// Optional comma-separated allowlist of custom provider names that pass
	// through verbatim (e.g. "together_ai,fireworks"). De-duplicated
	// (order-preserving) and capped so a misconfigured value cannot blow up
	// label cardinality.
	customProviders := dedupe(splitCSV(os.Getenv(envCustomProviders)))
	if len(customProviders) > maxCustomProviders {
		emitLogOnce(
			"custom_providers_truncated",
			LevelWarn,
			fmt.Sprintf("%s lists %d entries; only the first %d are honored, "+
				`the rest are coerced to "custom".`,
				envCustomProviders, len(customProviders), maxCustomProviders),
			nil,
		)
		customProviders = customProviders[:maxCustomProviders]
	}

	endpoint := resolveEndpoint()

	return &Config{
		CustomerID:         customerID,
		ProjectID:          projectID,
		Components:         parseComponents(os.Getenv(envComponents)),
		CustomProviders:    customProviders,
		CustomLabels:       parseCustomLabels(os.Getenv(envCustomLabel)),
		RepoRoot:           resolveRepoRoot(os.Getenv(envRepoRoot)),
		PathBlockList:      normalizeBlockList(os.Getenv(envPathBlockList)),
		OTLPEndpoint:       endpoint,
		UseConsoleExporter: useConsole,
		OTLPHeaders:        otlpHeaders,
		OTLPHeaderMap:      otlpHeaderMap,
		ExportInterval:     resolveExportInterval(),
		MaxCallSites:       resolveMaxCallSites(),
		MaxSeriesPerInstrument: parseDigitsInt(envMaxSeries, os.Getenv(envMaxSeries),
			DefaultMaxSeriesPerInstrument, 0),
		MaxModels: parseDigitsInt(envMaxModels, os.Getenv(envMaxModels), DefaultMaxModels, 0),

		PromptAnalysisSampleRate: resolvePromptAnalysisSampleRate(),
		DuplicateDetection:       resolveDuplicateDetection(),
		DuplicateWindow:          resolveDuplicateWindow(),
		DuplicateCapacity:        resolveBoundedInt(envDuplicateCapacity, DefaultDuplicateCapacity, maxDuplicateCapacity),
		DuplicateFPRate:          resolveDuplicateFPRate(),
		DuplicateGenerations: resolveBoundedInt(envDuplicateGenerations, DefaultDuplicateGenerations,
			maxDuplicateGenerations),
	}
}

// parseComponents parses FRUGAL_COMPONENTS: trimmed, empties dropped,
// de-duplicated in order, then truncated to the first maxComponents with a
// one-time warning. Dedupe runs BEFORE the truncation because a repeated entry
// costs no extra series, so letting duplicates consume the budget would drop
// real components for no cardinality gain. A dropped component gets no
// per-component series; the base project-level series still counts its calls.
func parseComponents(raw string) []string {
	components := dedupe(splitCSV(raw))
	if len(components) > maxComponents {
		emitLogOnce(
			"components_truncated",
			LevelWarn,
			fmt.Sprintf("%s lists %d entries; only the first %d are honored and %d are dropped "+
				"(no per-component series for them).",
				envComponents, len(components), maxComponents, len(components)-maxComponents),
			nil,
		)
		components = components[:maxComponents]
	}
	return components
}

// parseCustomLabels parses the FRUGAL_CUSTOM_LABEL allowlist with the Node
// SDK's semantics.
//
// The position of an entry in the raw comma list is the contract: only the
// first 20 RAW entries are considered, and only then are they trimmed, emptied
// and de-duplicated. "other" is the coercion sentinel, so a configured label of
// that name would inseparably absorb every non-allowlisted value; it is dropped
// with a one-time warning. The truncation warning fires only when a non-blank
// entry past the 20th is actually dropped, so 20 labels plus a trailing comma
// stay silent.
func parseCustomLabels(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	entries := strings.Split(raw, ",")
	head, tail := entries, []string(nil)
	if len(entries) > maxCustomLabels {
		head, tail = entries[:maxCustomLabels], entries[maxCustomLabels:]
	}

	var parsed []string
	for _, entry := range head {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			parsed = append(parsed, trimmed)
		}
	}
	parsed = dedupe(parsed)

	labels := make([]string, 0, len(parsed))
	for _, label := range parsed {
		if label != CustomLabelOther {
			labels = append(labels, label)
		}
	}
	if len(labels) < len(parsed) {
		emitLogOnce(
			"custom_labels_reserved",
			LevelWarn,
			fmt.Sprintf(`%s contains the reserved value "%s" (the coercion sentinel); `+
				"it is ignored — rename that label to keep it distinguishable from coerced values.",
				envCustomLabel, CustomLabelOther),
			nil,
		)
	}

	dropped := 0
	for _, entry := range tail {
		if strings.TrimSpace(entry) != "" {
			dropped++
		}
	}
	if dropped > 0 {
		emitLogOnce(
			"custom_labels_truncated",
			LevelWarn,
			fmt.Sprintf(`%s has %d non-empty entries past the first %d; they are ignored `+
				`and values matching them are coerced to "%s".`,
				envCustomLabel, dropped, maxCustomLabels, CustomLabelOther),
			nil,
		)
	}

	if len(labels) == 0 {
		return nil
	}
	return labels
}

// dedupe removes duplicates while preserving first-seen order.
func dedupe(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, dup := seen[value]; dup {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// normalizeBlockList parses the block list, trimming whitespace plus leading
// and trailing slashes from each repo-relative prefix.
func normalizeBlockList(raw string) []string {
	entries := splitCSV(raw)
	out := entries[:0]
	for _, entry := range entries {
		if trimmed := strings.Trim(entry, "/"); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// resolveRepoRoot makes the repo root absolute and resolves symlinks, so
// caller-file relativization matches the paths the Go runtime reports (notably
// macOS /var → /private/var). Defaults to the working directory, which suits
// the standard container pattern where WORKDIR is the source root.
func resolveRepoRoot(raw string) string {
	if raw == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return ""
		}
		raw = cwd
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return raw
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return resolved
}

// resolveEndpoint returns FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT, else
// DefaultOTLPEndpoint; an empty variable is treated like an unset one. The
// generic OTEL_EXPORTER_OTLP_ENDPOINT is never read: it addresses the host's
// own OTel pipeline, and following it would send the Frugal bearer there.
func resolveEndpoint() string {
	if value := os.Getenv(envFrugalOTLPEndpoint); value != "" {
		return value
	}
	return DefaultOTLPEndpoint
}

// resolveUseConsoleExporter reads FRUGAL_METRICS_EXPORTER: "otlp" (default
// when unset or empty) or "console", after trimming and lowercasing. Anything
// else warns once and falls back to otlp.
func resolveUseConsoleExporter() bool {
	raw := os.Getenv(envMetricsExporter)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "otlp":
		return false
	case "console":
		return true
	}
	emitLogOnce("bad_env_"+envMetricsExporter, LevelWarn,
		fmt.Sprintf("could not parse %s=%s; using default otlp", envMetricsExporter, raw), nil)
	return false
}

// parseHeaders parses an OTLP header string of the form "k1=v1,k2=v2".
// Malformed parts (those without "=") are skipped; keys and values are
// whitespace-trimmed. Values (not keys) are percent-decoded, as the OTel spec
// and OTel Go's own env parser do; a value that fails to decode is kept raw.
// It returns nil when nothing parses.
func parseHeaders(raw string) map[string]string {
	var headers map[string]string
	for _, part := range strings.Split(raw, ",") {
		key, value, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if headers == nil {
			headers = make(map[string]string)
		}
		value = strings.TrimSpace(value)
		if decoded, err := url.PathUnescape(value); err == nil {
			value = decoded
		}
		headers[key] = value
	}
	return headers
}

// maxExportIntervalMS is the largest accepted export cadence in milliseconds,
// 2^31-1, shared with the Node and Python SDKs (Node's setInterval overflows
// above it). A larger value is not a cadence anyone can reason about, so it is
// rejected like any other malformed value.
const maxExportIntervalMS = math.MaxInt32

// resolveExportInterval reads the export cadence. It must be a digits-only
// integer of at least 1 ms; anything else warns once and falls back to the
// default.
func resolveExportInterval() time.Duration {
	ms := parseDigitsIntRange(envExportIntervalMS, os.Getenv(envExportIntervalMS),
		int(DefaultExportInterval.Milliseconds()), 1, maxExportIntervalMS)
	return time.Duration(ms) * time.Millisecond
}

// resolveMaxCallSites reads the call-site cap. Zero means unlimited; anything
// that is not a digits-only integer warns once and falls back to the default.
func resolveMaxCallSites() int {
	return parseDigitsInt(envMaxCallSites, os.Getenv(envMaxCallSites), DefaultMaxCallSites, 0)
}

// parseDigitsInt parses an integer knob that must be at least minimum,
// warning once per variable and returning fallback on anything else.
//
// Digits only, deliberately (the Node SDK's /^\d+$/ rule, after trimming
// surrounding whitespace): a sign, an exponent ("1e6"), a digit separator
// ("50_000") or trailing junk ("12abc") is treated as a typo rather than
// prefix-parsed into a cap orders of magnitude tighter than the operator
// asked for, which would collapse real labels into Overflow with no
// diagnostic. A digit string too large for an int is rejected the same way.
// An unset or blank value returns fallback silently.
//
// The warning is keyed "bad_env_"+name, so a malformed variable warns once per
// process even though LoadConfig parses the environment afresh on every direct
// call.
func parseDigitsInt(name, raw string, fallback, minimum int) int {
	return parseDigitsIntRange(name, raw, fallback, minimum, math.MaxInt)
}

// parseDigitsIntRange is parseDigitsInt with an upper bound, for knobs whose
// unit conversion would otherwise overflow. A value above maximum is rejected,
// not clamped.
func parseDigitsIntRange(name, raw string, fallback, minimum, maximum int) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	if isASCIIDigits(trimmed) {
		// Atoi fails on overflow, which is exactly the rejection wanted here.
		if parsed, err := strconv.Atoi(trimmed); err == nil && parsed >= minimum && parsed <= maximum {
			return parsed
		}
	}
	emitLogOnce("bad_env_"+name, LevelWarn,
		fmt.Sprintf("could not parse %s=%s; using default %d", name, raw, fallback), nil)
	return fallback
}

// sampleRatePattern is the envPromptAnalysisSampleRate grammar, shared
// verbatim with the Node and Python SDKs and matched against the trimmed value:
// a plain or scientific-notation ASCII decimal, with no sign, no NaN or
// Infinity and no "_" separator.
var sampleRatePattern = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?$`)

// explicitlyOff reports whether an env value is one of the accepted off
// switches. An unset or unrecognized value is not off, which makes it the check
// for a default-on flag.
func explicitlyOff(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "0", "false", "no", "off":
		return true
	default:
		return false
	}
}

// jsNumber renders a float the way JavaScript's String(n) does: plain decimal
// between 1e-6 and 1e21 (1000000000, 0.000001), otherwise scientific notation
// without a padded exponent (1e-7, not 1e-07), so the clamp warnings read the
// same in every SDK.
func jsNumber(value float64) string {
	magnitude := math.Abs(value)
	if magnitude == 0 || (magnitude >= 1e-6 && magnitude < 1e21) {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	text := strconv.FormatFloat(value, 'g', -1, 64)
	text = strings.Replace(text, "e-0", "e-", 1)
	return strings.Replace(text, "e+0", "e+", 1)
}

// warnUnparseableEnv is the one-shot diagnostic for a numeric variable that is
// not a number at all. It deliberately keeps the existing Go/Node unquoted
// "could not parse" form, consistent with the other Go integer knobs, where
// Python uses an invalid_env_ key and repr-quoted values.
func warnUnparseableEnv(name, raw, fallback string) {
	emitLogOnce("bad_env_"+name, LevelWarn,
		fmt.Sprintf("could not parse %s=%s; using default %s", name, raw, fallback), nil)
}

// warnOutOfRangeEnv is the one-shot diagnostic for a parsed value outside the
// accepted range, naming the value that is used instead.
func warnOutOfRangeEnv(name, value, used string) {
	emitLogOnce("invalid_env_"+name, LevelWarn,
		fmt.Sprintf("%s=%s is out of range; using %s", name, value, used), nil)
}

// parseFloatEnv reads a float variable whose range checks are the caller's. An
// unset or blank value returns fallback silently; one that is not a number
// warns once and returns fallback. NaN and the infinities do parse, so the
// caller's range check sees and rejects them, as in the Python SDK.
func parseFloatEnv(name string, fallback float64) float64 {
	raw := os.Getenv(name)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(trimmed, 64)
	if strings.ContainsAny(trimmed, "xX") || (err != nil && !errors.Is(err, strconv.ErrRange)) {
		warnUnparseableEnv(name, raw, jsNumber(fallback))
		return fallback
	}
	// ErrRange leaves the signed infinity in value: a finite-ness failure for the
	// caller's range check, not an unparseable string.
	return value
}

// parseIntEnv reads an integer variable whose range checks are the caller's. An
// unset or blank value returns fallback silently; one that is not an integer
// warns once and returns fallback. A value beyond the int64 range comes back
// saturated, so the caller's range check treats it as out of range.
func parseIntEnv(name string, fallback int) int {
	raw := os.Getenv(name)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	value, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		warnUnparseableEnv(name, raw, strconv.Itoa(fallback))
		return fallback
	}
	if value > math.MaxInt {
		return math.MaxInt
	}
	if value < math.MinInt {
		return math.MinInt
	}
	return int(value)
}

// resolvePromptAnalysisSampleRate reads the prompt-analysis sample rate: after
// trimming, a plain decimal or scientific-notation number within [0, 1]
// (sampleRatePattern). Anything else warns once, whether it is malformed or out
// of range, and uses the default.
func resolvePromptAnalysisSampleRate() float64 {
	raw := os.Getenv(envPromptAnalysisSampleRate)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultPromptAnalysisSampleRate
	}
	if sampleRatePattern.MatchString(trimmed) {
		if value, err := strconv.ParseFloat(trimmed, 64); err == nil && value >= 0 && value <= 1 {
			return value
		}
	}
	warnUnparseableEnv(envPromptAnalysisSampleRate, raw, jsNumber(DefaultPromptAnalysisSampleRate))
	return DefaultPromptAnalysisSampleRate
}

// resolveDuplicateDetection reads the duplicate-detection kill switch. Only an
// explicit 0/false/no/off turns it off; a value that is neither off nor one of
// the on-switches warns once and leaves detection on, because operators reach
// for this knob on privacy or overhead grounds and a typo must not silently
// leave payload hashing running unannounced.
//
// The warning follows the Python SDK's text, which differs from Node's only in
// wording; the raw value is single-quoted, as Python's repr does.
func resolveDuplicateDetection() bool {
	raw := os.Getenv(envDuplicateDetection)
	if explicitlyOff(raw) {
		return false
	}
	if strings.TrimSpace(raw) != "" && !truthy(raw) {
		emitLogOnce("invalid_env_"+envDuplicateDetection, LevelWarn,
			fmt.Sprintf("%s='%s' is not a recognized value; duplicate detection remains ENABLED. "+
				"Use one of 0/false/no/off to disable it.", envDuplicateDetection, raw), nil)
	}
	return true
}

// resolveDuplicateWindow reads the duplicate retention window in seconds
// (fractions allowed). A non-finite or non-positive value warns once and uses
// the default; one above a day warns once and is clamped to a day.
//
// Python's rule is followed where it differs from Node's: Node reports a
// non-positive value as unparseable and a too-large one as "clamping", while
// Python reports both as out of range.
func resolveDuplicateWindow() time.Duration {
	seconds := parseFloatEnv(envDuplicateWindowSeconds, DefaultDuplicateWindow.Seconds())
	switch {
	case math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0:
		warnOutOfRangeEnv(envDuplicateWindowSeconds, jsNumber(seconds), jsNumber(DefaultDuplicateWindow.Seconds()))
		return DefaultDuplicateWindow
	case seconds > maxDuplicateWindowSeconds:
		warnOutOfRangeEnv(envDuplicateWindowSeconds, jsNumber(seconds), jsNumber(maxDuplicateWindowSeconds))
		return maxDuplicateWindowSeconds * time.Second
	}
	window := time.Duration(math.Round(seconds * float64(time.Second)))
	if window <= 0 {
		warnOutOfRangeEnv(envDuplicateWindowSeconds, jsNumber(seconds), jsNumber(DefaultDuplicateWindow.Seconds()))
		return DefaultDuplicateWindow
	}
	return window
}

// resolveBoundedInt reads an integer knob that must be at least 1 and at most
// maximum. A value below 1 warns once and uses the default; one above maximum
// warns once and is clamped to it. Python's integer grammar is followed (an
// optional sign, whitespace around the digits), where Node accepts any integral
// JavaScript number such as "1e3".
func resolveBoundedInt(name string, fallback, maximum int) int {
	value := parseIntEnv(name, fallback)
	switch {
	case value <= 0:
		warnOutOfRangeEnv(name, strconv.Itoa(value), strconv.Itoa(fallback))
		return fallback
	case value > maximum:
		warnOutOfRangeEnv(name, strconv.Itoa(value), strconv.Itoa(maximum))
		return maximum
	}
	return value
}

// resolveDuplicateFPRate reads the duplicate filter's false-positive rate. A
// non-finite value, or one outside (0, 1), warns once and uses the default;
// one in [0.5, 1) is clamped down to 0.5 and one below 1e-6 is clamped up to
// 1e-6, each with one warning, so the configured value equals the rate the
// filter really uses.
//
// Python's rule is followed where it differs from Node's: Node reports a
// non-positive value as unparseable and words the upper clamp as "exceeds the
// maximum"; Python reports both as out of range. The below-minimum text is
// shared.
func resolveDuplicateFPRate() float64 {
	rate := parseFloatEnv(envDuplicateFPRate, DefaultDuplicateFPRate)
	switch {
	case math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 || rate >= 1:
		warnOutOfRangeEnv(envDuplicateFPRate, jsNumber(rate), jsNumber(DefaultDuplicateFPRate))
		return DefaultDuplicateFPRate
	case rate > maxDuplicateFPRate:
		warnOutOfRangeEnv(envDuplicateFPRate, jsNumber(rate), jsNumber(maxDuplicateFPRate))
		return maxDuplicateFPRate
	case rate < minDuplicateFPRate:
		floor := strconv.FormatFloat(minDuplicateFPRate, 'f', 6, 64)
		emitLogOnce("invalid_env_"+envDuplicateFPRate, LevelWarn,
			fmt.Sprintf("%s=%s is below the minimum %s; clamping to %s",
				envDuplicateFPRate, jsNumber(rate), floor, floor), nil)
		return minDuplicateFPRate
	}
	return rate
}

// isASCIIDigits reports whether value is non-empty and made only of the ASCII
// digits 0-9, the same set as the regular expression ^\d+$ in RE2.
func isASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

// configState boxes the process-wide configuration so that a nil result (the
// SDK is disabled or misconfigured) can be stored and reused as well.
type configState struct {
	config *Config
}

var (
	// processConfigState holds the configuration loaded on first use. It is an
	// atomic pointer, not a mutex or sync.Once, so no lock is ever held across
	// the parser (which can call the host's debug callback synchronously).
	processConfigState atomic.Pointer[configState]
	// loadConfigFunc is LoadConfig, indirected only so the test build can count
	// or replace the parse.
	loadConfigFunc = LoadConfig
)

// processConfig returns the configuration loaded once per process, nil
// included. Goroutines racing on the very first call may each parse; the first
// stored result wins and every caller returns it.
func processConfig() *Config {
	if state := processConfigState.Load(); state != nil {
		return state.config
	}
	loaded := loadConfigFunc()
	if processConfigState.CompareAndSwap(nil, &configState{config: loaded}) {
		return loaded
	}
	if state := processConfigState.Load(); state != nil {
		return state.config
	}
	return loaded
}

// resetProcessConfigForTests drops the stored configuration so the next call
// loads again.
func resetProcessConfigForTests() {
	processConfigState.Store(nil)
}
