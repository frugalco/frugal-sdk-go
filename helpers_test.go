package frugal_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// TestMain clears every SDK environment variable before any test or example
// runs.
//
// Each test sets exactly what it needs, so nothing here depends on the ambient
// environment. Without this an FRUGAL_API_KEY left in a developer's shell would
// make the runnable examples in example_test.go stand up a real OTLP exporter,
// and the suite's behavior would differ from machine to machine.
func TestMain(m *testing.M) {
	for _, name := range frugalEnvVars {
		if err := os.Unsetenv(name); err != nil {
			fmt.Fprintf(os.Stderr, "unsetting %s: %v\n", name, err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

// frugalEnvVars is every environment variable the SDK reads. Tests clear all of
// them so the ambient developer environment can never leak into a case, and so
// "unset" is genuinely unset rather than set-to-empty.
var frugalEnvVars = []string{
	"FRUGAL_API_KEY",
	"FRUGAL_CUSTOMER_ID",
	"FRUGAL_PROJECT_ID",
	"FRUGAL_COMPONENTS",
	"FRUGAL_CUSTOM_PROVIDERS",
	"FRUGAL_CUSTOM_LABEL",
	"FRUGAL_REPO_ROOT",
	"FRUGAL_PATH_BLOCK_LIST",
	"FRUGAL_DISABLED",
	"FRUGAL_METRICS_PROJECT_ID",
	"FRUGAL_METRICS_API_KEY",
	"FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT",
	"FRUGAL_OTEL_EXPORTER_OTLP_HEADERS",
	// The SDK never reads these generic variables; they are still cleared so an
	// ambient value cannot leak into the OTel exporter or into a test that
	// asserts they are ignored.
	"OTEL_EXPORTER_OTLP_ENDPOINT",
	"OTEL_EXPORTER_OTLP_HEADERS",
	"FRUGAL_METRIC_EXPORT_INTERVAL_MS",
	"FRUGAL_MAX_CALL_SITES",
	"FRUGAL_MAX_SERIES_PER_INSTRUMENT",
	"FRUGAL_MAX_MODELS",
	"FRUGAL_METRICS_EXPORTER",
	"FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE",
	"FRUGAL_DUPLICATE_REQUEST_DETECTION",
	"FRUGAL_DUPLICATE_WINDOW_SECONDS",
	"FRUGAL_DUPLICATE_CAPACITY",
	"FRUGAL_DUPLICATE_FP_RATE",
	"FRUGAL_DUPLICATE_GENERATIONS",
}

// clearEnv unsets every SDK variable for the duration of the test, restoring
// the process environment afterwards. t.Setenv cannot be used for this: it can
// only set a value, and "set to empty" is a distinct, meaningful state here.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range frugalEnvVars {
		if prev, ok := os.LookupEnv(name); ok {
			t.Cleanup(func() {
				if err := os.Setenv(name, prev); err != nil {
					t.Errorf("restoring %s: %v", name, err)
				}
			})
			if err := os.Unsetenv(name); err != nil {
				t.Fatalf("unsetting %s: %v", name, err)
			}
		}
	}
}

// resetState clears every module's warn-once / buffer state and restores it
// after the test, so cases cannot leak diagnostics into each other.
func resetState(t *testing.T) {
	t.Helper()
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
}

// setupEnv clears the environment, resets module state, and installs the
// canonical minimal configuration. It returns the symlink-resolved repo root it
// configured, which is what Config.RepoRoot must equal.
func setupEnv(t *testing.T) string {
	t.Helper()
	clearEnv(t)
	resetState(t)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolving temp repo root: %v", err)
	}
	t.Setenv("FRUGAL_CUSTOMER_ID", "test-customer")
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", root)
	return root
}

// mustLoad loads the configuration and fails the test when the SDK disables
// itself.
func mustLoad(t *testing.T) *frugal.Config {
	t.Helper()
	cfg := frugal.LoadConfig()
	if cfg == nil {
		t.Fatal("LoadConfig() = nil, want a config")
	}
	return cfg
}

type logEntry struct {
	level   frugal.LogLevel
	message string
	context map[string]any
}

// recorder captures debug-channel emissions. It is safe for concurrent use
// because the SDK may invoke the callback from any goroutine.
type recorder struct {
	mu      sync.Mutex
	entries []logEntry
}

// record installs a recorder as the debug callback for the duration of the
// test.
func record(t *testing.T) *recorder {
	t.Helper()
	r := &recorder{}
	frugal.SetDebugCallback(r.callback)
	t.Cleanup(func() { frugal.SetDebugCallback(nil) })
	return r
}

func (r *recorder) callback(level frugal.LogLevel, message string, context map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, logEntry{level: level, message: message, context: context})
}

func (r *recorder) all() []logEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]logEntry(nil), r.entries...)
}

func (r *recorder) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

// containing returns the messages that include sub.
func (r *recorder) containing(sub string) []string {
	var out []string
	for _, entry := range r.all() {
		if strings.Contains(entry.message, sub) {
			out = append(out, entry.message)
		}
	}
	return out
}

// equalStrings reports whether two string slices have the same contents, with
// nil and empty treated as equal.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
