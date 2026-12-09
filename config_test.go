package frugal_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// wantMissingMessage is the exact diagnostic the sibling SDKs emit when both
// required variables are absent. The platform's support docs quote it verbatim.
const wantMissingMessage = "disabled: missing required env vars: " +
	"FRUGAL_PROJECT_ID, FRUGAL_API_KEY or FRUGAL_OTEL_EXPORTER_OTLP_HEADERS"

func TestConfigMissingRequiredVarsReturnsNilAndWarns(t *testing.T) {
	clearEnv(t)
	resetState(t)
	rec := record(t)

	if cfg := frugal.LoadConfig(); cfg != nil {
		t.Fatalf("LoadConfig() = %+v, want nil", cfg)
	}

	entries := rec.all()
	if len(entries) != 1 {
		t.Fatalf("emitted %d diagnostics, want 1: %+v", len(entries), entries)
	}
	if entries[0].level != frugal.LevelWarn {
		t.Errorf("level = %q, want %q", entries[0].level, frugal.LevelWarn)
	}
	if entries[0].message != wantMissingMessage {
		t.Errorf("message = %q, want %q", entries[0].message, wantMissingMessage)
	}
}

func TestConfigMissingProjectIDOnlyListsThatVar(t *testing.T) {
	clearEnv(t)
	resetState(t)
	rec := record(t)
	t.Setenv("FRUGAL_CUSTOMER_ID", "c")
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer x")

	if cfg := frugal.LoadConfig(); cfg != nil {
		t.Fatalf("LoadConfig() = %+v, want nil", cfg)
	}
	want := "disabled: missing required env vars: FRUGAL_PROJECT_ID"
	if got := rec.all(); len(got) != 1 || got[0].message != want {
		t.Fatalf("diagnostics = %+v, want exactly %q", got, want)
	}
}

func TestConfigMissingAuthOnlyListsThatVar(t *testing.T) {
	clearEnv(t)
	resetState(t)
	rec := record(t)
	t.Setenv("FRUGAL_PROJECT_ID", "p")

	if cfg := frugal.LoadConfig(); cfg != nil {
		t.Fatalf("LoadConfig() = %+v, want nil", cfg)
	}
	want := "disabled: missing required env vars: " +
		"FRUGAL_API_KEY or FRUGAL_OTEL_EXPORTER_OTLP_HEADERS"
	if got := rec.all(); len(got) != 1 || got[0].message != want {
		t.Fatalf("diagnostics = %+v, want exactly %q", got, want)
	}
}

func TestConfigWarnsOnlyOnce(t *testing.T) {
	clearEnv(t)
	resetState(t)
	rec := record(t)

	for range 5 {
		if cfg := frugal.LoadConfig(); cfg != nil {
			t.Fatalf("LoadConfig() = %+v, want nil", cfg)
		}
	}
	if got := rec.len(); got != 1 {
		t.Fatalf("emitted %d diagnostics across 5 loads, want 1", got)
	}
}

func TestConfigDisabledKillSwitchIsSilent(t *testing.T) {
	for _, value := range []string{"1", "true", "TRUE", "Yes", " on ", "On"} {
		t.Run(value, func(t *testing.T) {
			setupEnv(t)
			rec := record(t)
			t.Setenv("FRUGAL_DISABLED", value)

			if cfg := frugal.LoadConfig(); cfg != nil {
				t.Fatalf("LoadConfig() = %+v, want nil for FRUGAL_DISABLED=%q", cfg, value)
			}
			if got := rec.all(); len(got) != 0 {
				t.Fatalf("kill switch emitted %+v, want silence", got)
			}
		})
	}
}

func TestConfigNonTruthyDisabledStillLoads(t *testing.T) {
	for _, value := range []string{"", "0", "false", "no", "off", "maybe"} {
		t.Run(value, func(t *testing.T) {
			setupEnv(t)
			t.Setenv("FRUGAL_DISABLED", value)
			if cfg := frugal.LoadConfig(); cfg == nil {
				t.Fatalf("LoadConfig() = nil for FRUGAL_DISABLED=%q, want a config", value)
			}
			if frugal.Truthy(value) {
				t.Errorf("Truthy(%q) = true, want false", value)
			}
		})
	}
}

func TestConfigLoadsRequiredVars(t *testing.T) {
	root := setupEnv(t)
	cfg := mustLoad(t)

	if cfg.CustomerID != "test-customer" {
		t.Errorf("CustomerID = %q, want %q", cfg.CustomerID, "test-customer")
	}
	if cfg.ProjectID != "test-project" {
		t.Errorf("ProjectID = %q, want %q", cfg.ProjectID, "test-project")
	}
	if cfg.RepoRoot != root {
		t.Errorf("RepoRoot = %q, want %q", cfg.RepoRoot, root)
	}
	if len(cfg.Components) != 0 {
		t.Errorf("Components = %v, want empty", cfg.Components)
	}
	if len(cfg.PathBlockList) != 0 {
		t.Errorf("PathBlockList = %v, want empty", cfg.PathBlockList)
	}
	if len(cfg.CustomProviders) != 0 {
		t.Errorf("CustomProviders = %v, want empty", cfg.CustomProviders)
	}
	if cfg.OTLPHeaders != "Authorization=Bearer test-key" {
		t.Errorf("OTLPHeaders = %q, want the API-key-built header", cfg.OTLPHeaders)
	}
	if cfg.OTLPEndpoint != frugal.DefaultOTLPEndpoint || cfg.UseConsoleExporter {
		t.Errorf("endpoint = %q console=%v, want the default endpoint",
			cfg.OTLPEndpoint, cfg.UseConsoleExporter)
	}
	if cfg.ExportInterval != frugal.DefaultExportInterval {
		t.Errorf("ExportInterval = %v, want %v", cfg.ExportInterval, frugal.DefaultExportInterval)
	}
	if cfg.MaxCallSites != frugal.DefaultMaxCallSites {
		t.Errorf("MaxCallSites = %d, want %d", cfg.MaxCallSites, frugal.DefaultMaxCallSites)
	}
}

func TestConfigCustomerIDIsOptional(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_CUSTOMER_ID", "")
	if got := mustLoad(t).CustomerID; got != "" {
		t.Errorf("CustomerID = %q, want empty", got)
	}
}

func TestConfigMetricsOverridesTakePrecedence(t *testing.T) {
	setupEnv(t)
	// The host app owns the bare names for its own configuration; the
	// namespaced overrides decouple the SDK's attribution from those.
	t.Setenv("FRUGAL_PROJECT_ID", "host-app-project")
	t.Setenv("FRUGAL_API_KEY", "host-app-key")
	t.Setenv("FRUGAL_METRICS_PROJECT_ID", "metrics-project")
	t.Setenv("FRUGAL_METRICS_API_KEY", "metrics-key")

	cfg := mustLoad(t)
	if cfg.ProjectID != "metrics-project" {
		t.Errorf("ProjectID = %q, want %q", cfg.ProjectID, "metrics-project")
	}
	if cfg.OTLPHeaders != "Authorization=Bearer metrics-key" {
		t.Errorf("OTLPHeaders = %q, want the override key", cfg.OTLPHeaders)
	}
}

func TestConfigMetricsOverridesEmptyFallsThrough(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_PROJECT_ID", "project-a")
	t.Setenv("FRUGAL_API_KEY", "sk-test")
	// Empty overrides must not blank the value behind them.
	t.Setenv("FRUGAL_METRICS_PROJECT_ID", "")
	t.Setenv("FRUGAL_METRICS_API_KEY", "")

	cfg := mustLoad(t)
	if cfg.ProjectID != "project-a" {
		t.Errorf("ProjectID = %q, want %q", cfg.ProjectID, "project-a")
	}
	if cfg.OTLPHeaders != "Authorization=Bearer sk-test" {
		t.Errorf("OTLPHeaders = %q, want the bare-name key", cfg.OTLPHeaders)
	}
}

func TestConfigExplicitHeadersOverrideAPIKey(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_API_KEY", "sk-test")
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer explicit")

	if got := mustLoad(t).OTLPHeaders; got != "Authorization=Bearer explicit" {
		t.Errorf("OTLPHeaders = %q, want the explicit header", got)
	}
}

func TestConfigHeadersPreferFrugalOverStandard(t *testing.T) {
	setupEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer std")
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer frugal")

	if got := mustLoad(t).OTLPHeaders; got != "Authorization=Bearer frugal" {
		t.Errorf("OTLPHeaders = %q, want the frugal-namespaced header", got)
	}
}

// TestConfigIgnoresGenericOTelEndpointAndHeaders: the host's own OTel pipeline
// variables never steer the Frugal exporter, so the Frugal bearer cannot reach
// another vendor's collector and another vendor's secret cannot reach Frugal.
func TestConfigIgnoresGenericOTelEndpointAndHeaders(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_API_KEY", "sk-test")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://other-vendor")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer other-vendor")

	cfg := mustLoad(t)
	if cfg.OTLPEndpoint != frugal.DefaultOTLPEndpoint {
		t.Errorf("OTLPEndpoint = %q, want the default endpoint", cfg.OTLPEndpoint)
	}
	if cfg.OTLPHeaders != "Authorization=Bearer sk-test" {
		t.Errorf("OTLPHeaders = %q, want the bearer built from FRUGAL_API_KEY", cfg.OTLPHeaders)
	}
	if got := cfg.OTLPHeaderMap["Authorization"]; got != "Bearer sk-test" {
		t.Errorf("Authorization = %q, want the bearer built from FRUGAL_API_KEY", got)
	}
}

// TestConfigGenericOTelHeadersDoNotSatisfyAuth: with no Frugal auth variable,
// the generic headers are still ignored, so OTLP mode reports missing auth.
func TestConfigGenericOTelHeadersDoNotSatisfyAuth(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_API_KEY", "")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer other-vendor")

	if cfg := frugal.LoadConfig(); cfg != nil {
		t.Errorf("LoadConfig() = %+v, want nil (no Frugal auth configured)", cfg)
	}
}

// TestConfigUnparseableHeadersAreMissingAuth: a headers value with no k=v pair
// would export unauthenticated, so OTLP mode reports auth as missing. The
// explicit value still outranks the API key, and the generic headers are
// never consulted. The warning names the headers value, not the API key.
func TestConfigUnparseableHeadersAreMissingAuth(t *testing.T) {
	const wantEntry = "missing required env vars: " +
		"FRUGAL_OTEL_EXPORTER_OTLP_HEADERS (set but has no key=value pairs)"
	for _, headers := range []string{"Authorization: Bearer x", "=v"} {
		for _, apiKey := range []string{"", "sk-test"} {
			name := "headers " + strconv.Quote(headers) + " api key " + strconv.Quote(apiKey)
			t.Run(name, func(t *testing.T) {
				setupEnv(t)
				t.Setenv("FRUGAL_API_KEY", apiKey)
				t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS", headers)
				t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer other-vendor")
				rec := record(t)

				if cfg := frugal.LoadConfig(); cfg != nil {
					t.Errorf("LoadConfig() = %+v, want nil", cfg)
				}
				if got := rec.containing(wantEntry); len(got) != 1 {
					t.Errorf("missing-auth warnings = %v, want exactly one naming the headers", got)
				}
				if got := rec.containing("FRUGAL_API_KEY or"); len(got) != 0 {
					t.Errorf("warnings = %v, want no generic API-key hint", got)
				}
			})
		}
	}
}

// TestConfigBlankHeadersFallThroughToAPIKey: a whitespace-only headers value
// counts as unset, like a blank API key, so the key's bearer applies.
func TestConfigBlankHeadersFallThroughToAPIKey(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_API_KEY", "sk-test")
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS", " \n")

	if got := mustLoad(t).OTLPHeaderMap["Authorization"]; got != "Bearer sk-test" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer sk-test")
	}
}

// TestConfigHeaderPartsWithEmptyKeyAreDropped: "=v" parts carry no header.
func TestConfigHeaderPartsWithEmptyKeyAreDropped(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS", "=v, =w,ok=1")

	got := mustLoad(t).OTLPHeaderMap
	if len(got) != 1 || got["ok"] != "1" {
		t.Errorf("OTLPHeaderMap = %v, want only ok=1", got)
	}
}

// TestConfigAPIKeyIsTrimmed: a key read from a secrets file often ends in a
// newline; surrounding whitespace is dropped while % and , stay as given.
func TestConfigAPIKeyIsTrimmed(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_API_KEY", "sk%41b \n")

	cfg := mustLoad(t)
	if got := cfg.OTLPHeaderMap["Authorization"]; got != "Bearer sk%41b" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer sk%41b")
	}
	if cfg.OTLPHeaders != "Authorization=Bearer sk%41b" {
		t.Errorf("OTLPHeaders = %q, want the trimmed bearer", cfg.OTLPHeaders)
	}
}

// TestConfigBlankAPIKeyOverrideFallsThrough: a whitespace-only override counts
// as unset, so the bare FRUGAL_API_KEY is used.
func TestConfigBlankAPIKeyOverrideFallsThrough(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_METRICS_API_KEY", " \n\t")
	t.Setenv("FRUGAL_API_KEY", "sk-bare")

	if got := mustLoad(t).OTLPHeaderMap["Authorization"]; got != "Bearer sk-bare" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer sk-bare")
	}
}

// TestConfigAPIKeyBearerIsNotPercentDecoded: the API key is an opaque secret,
// so a %XX sequence (or a comma) in it reaches the exporter verbatim.
func TestConfigAPIKeyBearerIsNotPercentDecoded(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_API_KEY", "sk%41b,c=d")

	got := mustLoad(t).OTLPHeaderMap
	if len(got) != 1 || got["Authorization"] != "Bearer sk%41b,c=d" {
		t.Errorf("OTLPHeaderMap = %v, want only Authorization: Bearer sk%%41b,c=d", got)
	}
}

func TestConfigHeaderValuesArePercentDecoded(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS",
		"Authorization=Bearer%20tok,x-bad=keep%zzraw,x%20key=v")

	got := mustLoad(t).OTLPHeaderMap
	want := map[string]string{
		"Authorization": "Bearer tok",
		"x-bad":         "keep%zzraw",
		"x%20key":       "v",
	}
	if len(got) != len(want) {
		t.Fatalf("OTLPHeaderMap = %v, want %v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("OTLPHeaderMap[%q] = %q, want %q", key, got[key], value)
		}
	}
}

func TestConfigHeaderMapParsing(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS",
		" Authorization = Bearer tok , x-tenant=acme ,malformed, =novalue,empty=")

	got := mustLoad(t).OTLPHeaderMap
	want := map[string]string{
		"Authorization": "Bearer tok",
		"x-tenant":      "acme",
		"empty":         "",
	}
	if len(got) != len(want) {
		t.Fatalf("OTLPHeaderMap = %v, want %v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("OTLPHeaderMap[%q] = %q, want %q", key, got[key], value)
		}
	}
}

func TestConfigHeaderMapFromAPIKey(t *testing.T) {
	setupEnv(t)
	if got := mustLoad(t).OTLPHeaderMap["Authorization"]; got != "Bearer test-key" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer test-key")
	}
}

func TestConfigComponentsParsing(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_COMPONENTS", "ai-handler, reco ,,trailing")

	want := []string{"ai-handler", "reco", "trailing"}
	if got := mustLoad(t).Components; !equalStrings(got, want) {
		t.Errorf("Components = %v, want %v", got, want)
	}
}

func TestConfigCustomProvidersDedupeAndOrder(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_CUSTOM_PROVIDERS", "b, a ,, b , c")

	want := []string{"b", "a", "c"}
	if got := mustLoad(t).CustomProviders; !equalStrings(got, want) {
		t.Errorf("CustomProviders = %v, want %v (order-preserving dedupe)", got, want)
	}
}

func TestConfigCustomProvidersCapAndTruncationWarning(t *testing.T) {
	setupEnv(t)
	rec := record(t)

	names := make([]string, 0, 13)
	for i := range 13 {
		names = append(names, fmt.Sprintf("p%d", i))
	}
	t.Setenv("FRUGAL_CUSTOM_PROVIDERS", strings.Join(names, ","))

	cfg := mustLoad(t)
	if len(cfg.CustomProviders) != frugal.MaxCustomProviders {
		t.Fatalf("CustomProviders has %d entries, want %d",
			len(cfg.CustomProviders), frugal.MaxCustomProviders)
	}
	if !equalStrings(cfg.CustomProviders, names[:frugal.MaxCustomProviders]) {
		t.Errorf("CustomProviders = %v, want the first %d entries",
			cfg.CustomProviders, frugal.MaxCustomProviders)
	}
	if got := rec.containing("only the first 10 are honored"); len(got) != 1 {
		t.Fatalf("truncation warnings = %v, want exactly 1", got)
	}

	// The warning is keyed custom_providers_truncated and must not repeat.
	frugal.LoadConfig()
	if got := rec.containing("only the first 10 are honored"); len(got) != 1 {
		t.Errorf("truncation warnings after a second load = %v, want still 1", got)
	}
}

func TestConfigBlockListNormalization(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_PATH_BLOCK_LIST", "src/helpers,/src/other/,,trailing/, /,  spaced/path ")

	want := []string{"src/helpers", "src/other", "trailing", "spaced/path"}
	if got := mustLoad(t).PathBlockList; !equalStrings(got, want) {
		t.Errorf("PathBlockList = %v, want %v", got, want)
	}
}

func TestConfigEndpointPrecedence(t *testing.T) {
	t.Run("frugal wins", func(t *testing.T) {
		setupEnv(t)
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://std")
		t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT", "http://frugal")
		cfg := mustLoad(t)
		if cfg.OTLPEndpoint != "http://frugal" || cfg.UseConsoleExporter {
			t.Errorf("endpoint = %q console=%v, want http://frugal", cfg.OTLPEndpoint, cfg.UseConsoleExporter)
		}
	})

	t.Run("standard variable is ignored", func(t *testing.T) {
		setupEnv(t)
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://std")
		if got := mustLoad(t).OTLPEndpoint; got != frugal.DefaultOTLPEndpoint {
			t.Errorf("endpoint = %q, want the default endpoint", got)
		}
	})

	t.Run("unset uses default", func(t *testing.T) {
		setupEnv(t)
		cfg := mustLoad(t)
		if cfg.OTLPEndpoint != frugal.DefaultOTLPEndpoint || cfg.UseConsoleExporter {
			t.Errorf("endpoint = %q console=%v, want the default endpoint",
				cfg.OTLPEndpoint, cfg.UseConsoleExporter)
		}
	})
}

func TestConfigExportIntervalParsing(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_METRIC_EXPORT_INTERVAL_MS", " 15000 ")
	if got := mustLoad(t).ExportInterval; got != 15*time.Second {
		t.Errorf("ExportInterval = %v, want 15s", got)
	}
}

func TestConfigExportIntervalBadValueWarnsAndDefaults(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	t.Setenv("FRUGAL_METRIC_EXPORT_INTERVAL_MS", "nope")

	if got := mustLoad(t).ExportInterval; got != frugal.DefaultExportInterval {
		t.Errorf("ExportInterval = %v, want %v", got, frugal.DefaultExportInterval)
	}
	if got := rec.containing("could not parse FRUGAL_METRIC_EXPORT_INTERVAL_MS=nope"); len(got) != 1 {
		t.Errorf("parse warnings = %v, want exactly 1", got)
	}
}

func TestConfigExportIntervalUpperBound(t *testing.T) {
	setupEnv(t)
	rec := record(t)

	t.Setenv("FRUGAL_METRIC_EXPORT_INTERVAL_MS", "2147483647")
	if got := mustLoad(t).ExportInterval; got != 2147483647*time.Millisecond {
		t.Errorf("ExportInterval at the cap = %v, want 2147483647ms", got)
	}
	if got := rec.containing("could not parse FRUGAL_METRIC_EXPORT_INTERVAL_MS"); len(got) != 0 {
		t.Errorf("warnings at the cap = %v, want none", got)
	}

	t.Setenv("FRUGAL_METRIC_EXPORT_INTERVAL_MS", "2147483648")
	for i := 0; i < 3; i++ {
		if got := mustLoad(t).ExportInterval; got != frugal.DefaultExportInterval {
			t.Errorf("ExportInterval above the cap = %v, want %v", got, frugal.DefaultExportInterval)
		}
	}
	if got := rec.containing("could not parse FRUGAL_METRIC_EXPORT_INTERVAL_MS=2147483648"); len(got) != 1 {
		t.Errorf("parse warnings = %v, want exactly 1", got)
	}
}

func TestConfigMaxCallSitesParsing(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_MAX_CALL_SITES", "42")
	if got := mustLoad(t).MaxCallSites; got != 42 {
		t.Errorf("MaxCallSites = %d, want 42", got)
	}
}

func TestConfigMaxCallSitesZeroMeansUnlimited(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	t.Setenv("FRUGAL_MAX_CALL_SITES", "0")

	if got := mustLoad(t).MaxCallSites; got != 0 {
		t.Errorf("MaxCallSites = %d, want 0 (unlimited)", got)
	}
	if got := rec.all(); len(got) != 0 {
		t.Errorf("zero emitted %+v, want silence", got)
	}
}

func TestConfigMaxCallSitesInvalidWarnsAndDefaults(t *testing.T) {
	for _, value := range []string{"-1", "not-a-number"} {
		t.Run(value, func(t *testing.T) {
			setupEnv(t)
			rec := record(t)
			t.Setenv("FRUGAL_MAX_CALL_SITES", value)

			if got := mustLoad(t).MaxCallSites; got != frugal.DefaultMaxCallSites {
				t.Errorf("MaxCallSites = %d, want %d", got, frugal.DefaultMaxCallSites)
			}
			want := "could not parse FRUGAL_MAX_CALL_SITES=" + value
			if got := rec.containing(want); len(got) != 1 {
				t.Errorf("parse warnings = %v, want exactly 1 containing %q", got, want)
			}
		})
	}
}

func TestConfigRepoRootDefaultsToWorkingDirectory(t *testing.T) {
	clearEnv(t)
	resetState(t)
	t.Setenv("FRUGAL_PROJECT_ID", "p")
	t.Setenv("FRUGAL_API_KEY", "sk-test")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	want, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if got := mustLoad(t).RepoRoot; got != want {
		t.Errorf("RepoRoot = %q, want %q", got, want)
	}
}

func TestConfigRepoRootResolvesSymlinks(t *testing.T) {
	setupEnv(t)
	target, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Setenv("FRUGAL_REPO_ROOT", link)

	if got := mustLoad(t).RepoRoot; got != target {
		t.Errorf("RepoRoot = %q, want the symlink target %q", got, target)
	}
}

func TestConfigIsReadFreshOnEveryCall(t *testing.T) {
	setupEnv(t)
	if got := mustLoad(t).ProjectID; got != "test-project" {
		t.Fatalf("ProjectID = %q, want test-project", got)
	}
	t.Setenv("FRUGAL_PROJECT_ID", "changed-project")
	if got := mustLoad(t).ProjectID; got != "changed-project" {
		t.Errorf("ProjectID = %q, want changed-project (env must not be cached)", got)
	}
}

func TestConfigParseHeadersDropsMalformedParts(t *testing.T) {
	got := frugal.ParseHeaders("a=1,,broken, b = 2 ,=3")
	want := map[string]string{"a": "1", "b": "2"}
	if len(got) != len(want) {
		t.Fatalf("ParseHeaders = %v, want %v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("ParseHeaders[%q] = %q, want %q", key, got[key], value)
		}
	}
	if got := frugal.ParseHeaders(""); got != nil {
		t.Errorf("ParseHeaders(\"\") = %v, want nil", got)
	}
}

func TestConfigConcurrentLoadIsRaceFree(t *testing.T) {
	setupEnv(t)
	record(t)

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if cfg := frugal.LoadConfig(); cfg == nil || cfg.ProjectID != "test-project" {
					t.Error("concurrent LoadConfig returned an unexpected config")
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestConfigConcurrentWarnOnceEmitsExactlyOnce(t *testing.T) {
	clearEnv(t)
	resetState(t)
	rec := record(t)

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			frugal.LoadConfig()
		}()
	}
	wg.Wait()

	if got := rec.len(); got != 1 {
		t.Errorf("emitted %d diagnostics from 32 concurrent loads, want 1", got)
	}
}
