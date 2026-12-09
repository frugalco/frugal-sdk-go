package frugal_test

import (
	"context"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// selectsConsole reports whether BuildExporter picked the stdout exporter for
// cfg, observed through the one-time console-exporter notice it emits on the
// caller's recorder (installing a fresh one would swap out the caller's).
func selectsConsole(t *testing.T, rec *recorder, cfg *frugal.Config) bool {
	t.Helper()
	exporter, err := frugal.BuildExporter(context.Background(), cfg)
	if err != nil {
		t.Fatalf("BuildExporter() error = %v", err)
	}
	t.Cleanup(func() { _ = exporter.Shutdown(context.Background()) })
	return len(rec.containing("console exporter")) > 0
}

func TestMetricsExporterUnsetSelectsOTLP(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	cfg := mustLoad(t)
	if cfg.UseConsoleExporter || selectsConsole(t, rec, cfg) {
		t.Errorf("unset FRUGAL_METRICS_EXPORTER selected console; want OTLP")
	}
}

func TestMetricsExporterConsoleSelectsStdout(t *testing.T) {
	for _, value := range []string{"console", " Console ", "CONSOLE"} {
		t.Run(value, func(t *testing.T) {
			setupEnv(t)
			t.Setenv("FRUGAL_METRICS_EXPORTER", value)
			rec := record(t)
			cfg := mustLoad(t)
			if !cfg.UseConsoleExporter || !selectsConsole(t, rec, cfg) {
				t.Errorf("FRUGAL_METRICS_EXPORTER=%q did not select console", value)
			}
		})
	}
}

func TestMetricsExporterOTLPValueSelectsOTLP(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_METRICS_EXPORTER", " OTLP ")
	rec := record(t)
	if cfg := mustLoad(t); cfg.UseConsoleExporter {
		t.Errorf("FRUGAL_METRICS_EXPORTER=otlp selected console")
	}
	if got := rec.containing("FRUGAL_METRICS_EXPORTER"); len(got) != 0 {
		t.Errorf("otlp value warned: %v", got)
	}
}

func TestMetricsExporterBogusWarnsOnceAndUsesOTLP(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_METRICS_EXPORTER", "bogus")
	rec := record(t)
	for i := 0; i < 3; i++ {
		if cfg := mustLoad(t); cfg.UseConsoleExporter {
			t.Fatalf("load %d: bogus value selected console", i)
		}
	}
	want := "could not parse FRUGAL_METRICS_EXPORTER=bogus; using default otlp"
	if got := rec.containing(want); len(got) != 1 {
		t.Errorf("warnings = %v, want exactly one containing %q", got, want)
	}
}

func TestMetricsExporterConsoleIgnoresEndpoint(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_METRICS_EXPORTER", "console")
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT", "http://unreachable.invalid/v1/metrics")
	t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_HEADERS", "X-Test=1")
	rec := record(t)
	cfg := mustLoad(t)
	if got := rec.containing("FRUGAL_METRICS_EXPORTER"); len(got) != 0 {
		t.Errorf("console mode warned about endpoint/headers: %v", got)
	}
	if !cfg.UseConsoleExporter || !selectsConsole(t, rec, cfg) {
		t.Errorf("console mode did not select stdout with an endpoint set")
	}
}

func TestMetricsExporterEmptyEndpointFallsThrough(t *testing.T) {
	t.Run("to default, never the standard variable", func(t *testing.T) {
		setupEnv(t)
		t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT", "")
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://std")
		rec := record(t)
		cfg := mustLoad(t)
		if cfg.OTLPEndpoint != frugal.DefaultOTLPEndpoint || cfg.UseConsoleExporter || selectsConsole(t, rec, cfg) {
			t.Errorf("endpoint = %q console=%v, want the default on OTLP", cfg.OTLPEndpoint, cfg.UseConsoleExporter)
		}
	})

	t.Run("to default", func(t *testing.T) {
		setupEnv(t)
		t.Setenv("FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT", "")
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
		rec := record(t)
		cfg := mustLoad(t)
		if cfg.OTLPEndpoint != frugal.DefaultOTLPEndpoint || cfg.UseConsoleExporter || selectsConsole(t, rec, cfg) {
			t.Errorf("endpoint = %q console=%v, want the default on OTLP", cfg.OTLPEndpoint, cfg.UseConsoleExporter)
		}
	})
}

// Console mode prints to stdout, so it needs only the project id: the API key,
// endpoint and header variables are ignored.
func TestConsoleExporterNeedsOnlyProjectID(t *testing.T) {
	t.Run("project id alone loads", func(t *testing.T) {
		clearEnv(t)
		resetState(t)
		t.Setenv("FRUGAL_PROJECT_ID", "test-project")
		t.Setenv("FRUGAL_METRICS_EXPORTER", "console")
		rec := record(t)
		cfg := mustLoad(t)
		if !cfg.UseConsoleExporter || cfg.ProjectID != "test-project" {
			t.Errorf("console=%v project=%q, want console with test-project", cfg.UseConsoleExporter, cfg.ProjectID)
		}
		if got := rec.containing("missing required"); len(got) != 0 {
			t.Errorf("console mode warned about missing vars: %v", got)
		}
	})

	t.Run("namespaced project id alone loads", func(t *testing.T) {
		clearEnv(t)
		resetState(t)
		t.Setenv("FRUGAL_METRICS_PROJECT_ID", "namespaced-project")
		t.Setenv("FRUGAL_METRICS_EXPORTER", "console")
		if cfg := mustLoad(t); cfg.ProjectID != "namespaced-project" {
			t.Errorf("ProjectID = %q, want namespaced-project", cfg.ProjectID)
		}
	})

	t.Run("no project id disables and names only the project id", func(t *testing.T) {
		clearEnv(t)
		resetState(t)
		t.Setenv("FRUGAL_METRICS_EXPORTER", "console")
		rec := record(t)
		if cfg := frugal.LoadConfig(); cfg != nil {
			t.Fatalf("LoadConfig() = %+v, want nil without a project id", cfg)
		}
		const want = "disabled: missing required env vars: FRUGAL_PROJECT_ID"
		got := rec.containing("missing required env vars")
		if len(got) != 1 || got[0] != want {
			t.Errorf("warnings = %q, want exactly [%q]", got, want)
		}
	})

	t.Run("otlp still requires auth", func(t *testing.T) {
		clearEnv(t)
		resetState(t)
		t.Setenv("FRUGAL_PROJECT_ID", "test-project")
		rec := record(t)
		if cfg := frugal.LoadConfig(); cfg != nil {
			t.Fatalf("LoadConfig() = %+v, want nil without auth in otlp mode", cfg)
		}
		if got := rec.containing("FRUGAL_API_KEY or FRUGAL_OTEL_EXPORTER_OTLP_HEADERS"); len(got) != 1 {
			t.Errorf("warnings = %v, want the auth-missing message once", got)
		}
	})
}
