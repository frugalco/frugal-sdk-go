package frugal_test

// Build-stability tests for caller attribution.
//
// The Frugal platform joins call sites on the (frugal.caller_file,
// frugal.caller_function) pair, so those two strings are effectively a public
// wire contract: if a rebuild of unchanged source can move them, every dashboard
// and every cost attribution that references a call site silently breaks in two.
//
// Nothing inside a single process can prove that. Attribution depends on what the
// COMPILER recorded in the binary, and the two things most likely to change it —
// -trimpath and a different build directory — are properties of a build, not of a
// test run. So these tests build a real program out of testdata/trimpath-app,
// run it, and read the metrics off its stdout.
//
// The program is deliberately trivial and its expected attribution is fixed by
// construction: one AI call, made from main.performAICall in main.go at the root
// of its own module. It runs with FRUGAL_METRICS_EXPORTER=console, which selects
// the stdout exporter, so no network and no credentials are involved.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The attribution the test app must produce. The file is relative to the app's
// module root and the function is its fully-qualified symbol with the module
// path stripped — package main is not under the module path, so "main." stays.
const (
	trimpathAppDir      = "testdata/trimpath-app"
	trimpathWantFile    = "main.go"
	trimpathWantFunc    = "main.performAICall"
	trimpathSubprocessT = 60 * time.Second
)

// TestTrimpathCallerFileIsStable is the core build-stability proof.
//
// It builds the test app with -trimpath twice and asserts that both runs report
// the same repo-relative caller file and function — and the expected ones. The
// -trimpath flag is what makes this interesting: it strips absolute source paths
// out of the binary, replacing a main-module file with "<module path>/<file>", so
// the SDK's relativization has to recognize that form rather than the absolute
// path it sees in an ordinary build.
//
// The child runs from a scratch directory, NOT from the app's source tree, so
// the default repo root (the working directory) cannot match and the module-path
// relativization is genuinely the thing under test.
func TestTrimpathCallerFileIsStable(t *testing.T) {
	requireGoToolchain(t)

	first := buildAndRunTrimpathApp(t, "first")
	second := buildAndRunTrimpathApp(t, "second")

	if first.file != trimpathWantFile {
		t.Errorf("first build: frugal.caller_file = %q, want %q", first.file, trimpathWantFile)
	}
	if first.function != trimpathWantFunc {
		t.Errorf("first build: frugal.caller_function = %q, want %q", first.function, trimpathWantFunc)
	}

	// The identity across two independent builds is the real contract; the
	// values above only pin down what that stable value is.
	if first.file != second.file {
		t.Errorf("frugal.caller_file drifted between builds: %q then %q", first.file, second.file)
	}
	if first.function != second.function {
		t.Errorf("frugal.caller_function drifted between builds: %q then %q", first.function, second.function)
	}

	// A -trimpath build of unchanged source is reproducible, so the binaries
	// themselves should match too. This is a stronger statement than the SDK
	// needs and is checked as a bonus: a failure here means the build embedded
	// something environment-dependent, which would be worth knowing.
	if !bytes.Equal(first.binary, second.binary) {
		t.Errorf("two -trimpath builds of unchanged source differ: %d vs %d bytes",
			len(first.binary), len(second.binary))
	}
}

// TestUntrimmedBuildOutsideRepoRootIsModuleRelative is the Docker multi-stage
// case: an ordinary (untrimmed) build records absolute source paths from the
// build directory, and the binary runs from somewhere else with
// FRUGAL_REPO_ROOT unset, so the repo root matches none of them. The call site
// is still the app's own code and must report the same module-relative file a
// -trimpath build does, never <external>.
func TestUntrimmedBuildOutsideRepoRootIsModuleRelative(t *testing.T) {
	requireGoToolchain(t)

	site := parseCallerSite(t, runTrimpathApp(t, buildApp(t, "untrimmed")))

	if site.file != trimpathWantFile || site.function != trimpathWantFunc {
		t.Errorf("untrimmed build run outside its source tree = (%q, %q), want (%q, %q)",
			site.file, site.function, trimpathWantFile, trimpathWantFunc)
	}
}

// TestTrimpathAutoShutdownFlushesOnSIGTERM covers the one part of the shutdown
// path that cannot be tested in-process: EnableAutoShutdown's signal handling.
//
// A signal handler that flushes and then re-raises the signal necessarily ends
// with the process dying, so it needs a process to be about. The app records a
// call, announces readiness, and blocks forever; anything that reaches stdout
// after "ready" was flushed by the signal handler.
//
// The export interval is set far beyond the life of this test (see
// trimpathAppEnv), so a scheduled export cannot be what produced that output.
// Without that, the test would pass against an EnableAutoShutdown that does
// nothing at all — the periodic reader would have flushed anyway.
func TestTrimpathAutoShutdownFlushesOnSIGTERM(t *testing.T) {
	requireGoToolchain(t)

	binary := buildTrimpathApp(t, "signal")

	ctx, cancel := context.WithTimeout(context.Background(), trimpathSubprocessT)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir = t.TempDir()
	cmd.Env = trimpathAppEnv("TRIMPATH_APP_MODE=signal")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("starting app: %v", err)
	}
	// Wait is called on every exit path; the deferred cancel above kills the
	// child if an assertion below fails first.
	defer func() { _ = cmd.Wait() }()

	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("waiting for app readiness: %v", err)
	}
	if strings.TrimSpace(line) != "ready" {
		t.Fatalf("first line of app output = %q, want %q", strings.TrimSpace(line), "ready")
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signaling app: %v", err)
	}

	// The handler flushes, stops listening, and re-raises SIGTERM, so the pipe
	// closes when the process dies.
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading app output after SIGTERM: %v", err)
	}
	if len(rest) == 0 {
		t.Fatal("no metrics were flushed after SIGTERM; EnableAutoShutdown did not run")
	}

	site := parseCallerSite(t, rest)
	if site.file != trimpathWantFile || site.function != trimpathWantFunc {
		t.Errorf("signal-flushed attribution = (%q, %q), want (%q, %q)",
			site.file, site.function, trimpathWantFile, trimpathWantFunc)
	}
}

// requireGoToolchain skips when there is no go command to build the app with.
// The test is deliberately NOT skipped under -short: build stability is exactly
// the kind of thing a fast local run should still catch.
func requireGoToolchain(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("no go toolchain on PATH: %v", err)
	}
}

// trimpathRun is what one build-and-run of the test app produced.
type trimpathRun struct {
	callerSite
	binary []byte
}

// callerSite is one resolved call site read back off the wire.
type callerSite struct {
	file     string
	function string
}

// buildAndRunTrimpathApp builds the app with -trimpath, runs it, and returns the
// call site it reported along with the bytes of the binary that reported it.
func buildAndRunTrimpathApp(t *testing.T, name string) trimpathRun {
	t.Helper()

	binary := buildTrimpathApp(t, name)
	contents, err := os.ReadFile(binary)
	if err != nil {
		t.Fatalf("reading built binary: %v", err)
	}

	output := runTrimpathApp(t, binary)
	return trimpathRun{callerSite: parseCallerSite(t, output), binary: contents}
}

// buildTrimpathApp compiles testdata/trimpath-app with -trimpath into a fresh
// temp directory.
func buildTrimpathApp(t *testing.T, name string) string {
	t.Helper()
	return buildApp(t, name, "-trimpath")
}

// buildApp compiles testdata/trimpath-app with the given build flags into a
// fresh temp directory.
//
// The app is a module of its own that resolves the SDK through a local replace
// directive, so this compiles the working tree as it stands — no publishing and
// no network. Its dependencies are already pinned in its own go.sum.
func buildApp(t *testing.T, name string, flags ...string) string {
	t.Helper()

	appDir, err := filepath.Abs(trimpathAppDir)
	if err != nil {
		t.Fatalf("resolving %s: %v", trimpathAppDir, err)
	}
	binary := filepath.Join(t.TempDir(), name)

	ctx, cancel := context.WithTimeout(context.Background(), trimpathSubprocessT)
	defer cancel()

	args := append(append([]string{"build"}, flags...), "-o", binary, ".")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = appDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go %s in %s: %v\n%s", strings.Join(args, " "), appDir, err, stderr.String())
	}
	return binary
}

// runTrimpathApp executes the built binary and returns everything it wrote to
// stdout.
//
// The working directory is a scratch temp dir rather than the app's source tree.
// That is load-bearing: the repo root defaults to the working directory, so
// running from the source tree would let the ordinary prefix-stripping succeed
// and the -trimpath path would never be exercised.
func runTrimpathApp(t *testing.T, binary string) []byte {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), trimpathSubprocessT)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir = t.TempDir()
	cmd.Env = trimpathAppEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("running app: %v\n%s", err, stderr.String())
	}
	return stdout.Bytes()
}

// trimpathAppEnv builds the child's environment explicitly rather than inheriting
// this process's.
//
// Inheriting would let a developer's ambient FRUGAL_API_KEY or endpoint stand up
// a real exporter and send this test's synthetic metrics to a live backend —
// the same reason TestMain clears the SDK variables for the in-process suite.
// Only what the toolchain needs to run a binary is carried through.
func trimpathAppEnv(extra ...string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"FRUGAL_PROJECT_ID=trimpath-project",
		"FRUGAL_API_KEY=trimpath-key",
		// An explicit request for the stdout console exporter. Without it the
		// default would be the real Frugal ingest endpoint.
		"FRUGAL_METRICS_EXPORTER=console",
		// Deliberately LONGER than any run here can last. Metrics leave the
		// process on a periodic reader, so a short interval would let a
		// scheduled export write the very output these tests read — and both
		// assertions would then pass without the shutdown path running at all.
		// With an interval this long the only thing that can flush is a
		// shutdown, which is precisely what is under test: Shutdown for the
		// default mode, EnableAutoShutdown's handler for the signal mode.
		"FRUGAL_METRIC_EXPORT_INTERVAL_MS=600000",
	}
	return append(env, extra...)
}

// exportedMetrics is the shape of one stdout-exporter record, narrowed to the
// parts this test reads. The exporter emits a stream of these, one per export.
type exportedMetrics struct {
	ScopeMetrics []struct {
		Metrics []struct {
			Name string
			Data struct {
				DataPoints []struct {
					Attributes map[string]any
				}
			}
		}
	}
}

// parseCallerSite extracts the call site from exported metrics, failing the test
// unless every point agrees on one — a single call from a single site must not
// produce two different attributions.
func parseCallerSite(t *testing.T, output []byte) callerSite {
	t.Helper()

	var (
		found bool
		site  callerSite
		names []string
	)

	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var record exportedMetrics
		if err := decoder.Decode(&record); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("decoding exported metrics: %v\noutput was:\n%s", err, output)
		}
		for _, scope := range record.ScopeMetrics {
			for _, metric := range scope.Metrics {
				names = append(names, metric.Name)
				for _, point := range metric.Data.DataPoints {
					file, _ := point.Attributes["frugal.caller_file"].(string)
					function, _ := point.Attributes["frugal.caller_function"].(string)
					current := callerSite{file: file, function: function}
					if current == (callerSite{}) {
						continue
					}
					if found && current != site {
						t.Fatalf("metric %s reported call site %v, but an earlier point reported %v",
							metric.Name, current, site)
					}
					found, site = true, current
				}
			}
		}
	}

	if !found {
		t.Fatalf("no caller attributes in exported metrics (metrics seen: %v)\noutput was:\n%s",
			names, output)
	}
	return site
}
