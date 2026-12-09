package frugal_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// digitsKnob is one integer env knob governed by the digits-only rule: how to
// read its resolved value off a Config, its default, and its minimum.
type digitsKnob struct {
	env      string
	read     func(*frugal.Config) int
	fallback int
	minimum  int
}

// digitsKnobs lists every integer env knob. Each must reject the same set of
// malformed spellings.
func digitsKnobs() []digitsKnob {
	return []digitsKnob{
		{
			env:      "FRUGAL_MAX_CALL_SITES",
			read:     func(c *frugal.Config) int { return c.MaxCallSites },
			fallback: frugal.DefaultMaxCallSites,
		},
		{
			env:      "FRUGAL_METRIC_EXPORT_INTERVAL_MS",
			read:     func(c *frugal.Config) int { return int(c.ExportInterval / time.Millisecond) },
			fallback: int(frugal.DefaultExportInterval / time.Millisecond),
			minimum:  1,
		},
		{
			env:      "FRUGAL_MAX_SERIES_PER_INSTRUMENT",
			read:     func(c *frugal.Config) int { return c.MaxSeriesPerInstrument },
			fallback: frugal.DefaultMaxSeriesPerInstrument,
		},
		{
			env:      "FRUGAL_MAX_MODELS",
			read:     func(c *frugal.Config) int { return c.MaxModels },
			fallback: frugal.DefaultMaxModels,
		},
	}
}

// TestConfigDigitsOnlyRejectsMalformedValues locks the digits-only rule: a
// sign, an exponent, a digit separator, surrounding junk, or a value below the
// knob's minimum falls back to the default with exactly one warning, and that
// warning does not repeat across the repeated LoadConfig calls every
// StartAICall makes.
func TestConfigDigitsOnlyRejectsMalformedValues(t *testing.T) {
	for _, knob := range digitsKnobs() {
		values := []string{"+5", "1e6", "50_000", " 12abc", "-1", "12 34", "99999999999999999999999"}
		if knob.minimum > 0 {
			values = append(values, "0")
		}
		for _, value := range values {
			t.Run(knob.env+"="+strconv.Quote(value), func(t *testing.T) {
				setupEnv(t)
				rec := record(t)
				t.Setenv(knob.env, value)

				for range 3 {
					if got := knob.read(mustLoad(t)); got != knob.fallback {
						t.Fatalf("%s=%q resolved to %d, want the default %d", knob.env, value, got, knob.fallback)
					}
				}
				want := fmt.Sprintf("could not parse %s=%s; using default %d", knob.env, value, knob.fallback)
				if got := rec.containing("could not parse " + knob.env); len(got) != 1 || got[0] != want {
					t.Errorf("warnings = %q, want exactly [%q]", got, want)
				}
			})
		}
	}
}

// TestConfigDigitsOnlyAcceptsPlainIntegers checks the accepted side: plain
// digits, optionally surrounded by whitespace, at or above the minimum, are
// honored verbatim and silently.
func TestConfigDigitsOnlyAcceptsPlainIntegers(t *testing.T) {
	for _, knob := range digitsKnobs() {
		for _, value := range []string{strconv.Itoa(knob.minimum), " 42 ", "007", "1000000"} {
			t.Run(knob.env+"="+strconv.Quote(value), func(t *testing.T) {
				setupEnv(t)
				rec := record(t)
				t.Setenv(knob.env, value)

				want, err := strconv.Atoi(strings.TrimSpace(value))
				if err != nil {
					t.Fatalf("bad fixture %q: %v", value, err)
				}
				if got := knob.read(mustLoad(t)); got != want {
					t.Errorf("%s=%q resolved to %d, want %d", knob.env, value, got, want)
				}
				if got := rec.containing("could not parse"); len(got) != 0 {
					t.Errorf("warnings = %q, want none", got)
				}
			})
		}
	}
}

// numberedComponents returns "c1".."cn".
func numberedComponents(n int) []string {
	out := make([]string, 0, n)
	for index := 1; index <= n; index++ {
		out = append(out, "c"+strconv.Itoa(index))
	}
	return out
}

// componentsTruncatedWarning is the Node SDK's components_truncated text.
func componentsTruncatedWarning(listed, dropped int) string {
	return fmt.Sprintf("FRUGAL_COMPONENTS lists %d entries; only the first 10 are honored "+
		"and %d are dropped (no per-component series for them).", listed, dropped)
}

func TestComponentsCapTruncatesToTenWithOneWarning(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	names := numberedComponents(13)
	t.Setenv("FRUGAL_COMPONENTS", strings.Join(names, ","))

	for range 3 {
		if got := mustLoad(t).Components; !equalStrings(got, names[:frugal.MaxComponents]) {
			t.Fatalf("Components = %v, want the first %d", got, frugal.MaxComponents)
		}
	}
	want := componentsTruncatedWarning(13, 3)
	if got := rec.containing("FRUGAL_COMPONENTS lists"); len(got) != 1 || got[0] != want {
		t.Errorf("warnings = %q, want exactly [%q]", got, want)
	}
}

func TestComponentsCapDedupesBeforeTruncating(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	// Ten distinct names, each repeated: duplicates must not use the budget.
	names := numberedComponents(10)
	t.Setenv("FRUGAL_COMPONENTS", strings.Join(append(append([]string{}, names...), names...), ", "))

	if got := mustLoad(t).Components; !equalStrings(got, names) {
		t.Errorf("Components = %v, want %v", got, names)
	}
	if got := rec.containing("FRUGAL_COMPONENTS lists"); len(got) != 0 {
		t.Errorf("warnings = %q, want none (dedupe leaves exactly 10)", got)
	}
}

func TestComponentsCapKeepsFirstSeenOrder(t *testing.T) {
	setupEnv(t)
	t.Setenv("FRUGAL_COMPONENTS", "b, a ,, b , c")

	if got, want := mustLoad(t).Components, []string{"b", "a", "c"}; !equalStrings(got, want) {
		t.Errorf("Components = %v, want %v", got, want)
	}
}

func TestComponentsCapCountsDistinctEntriesInWarning(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	names := numberedComponents(12)
	// Duplicates of the first entry do not inflate the listed count.
	t.Setenv("FRUGAL_COMPONENTS", strings.Join(append([]string{"c1", "c1"}, names...), ","))

	if got := mustLoad(t).Components; !equalStrings(got, names[:frugal.MaxComponents]) {
		t.Errorf("Components = %v, want the first %d distinct", got, frugal.MaxComponents)
	}
	want := componentsTruncatedWarning(12, 2)
	if got := rec.containing("FRUGAL_COMPONENTS lists"); len(got) != 1 || got[0] != want {
		t.Errorf("warnings = %q, want exactly [%q]", got, want)
	}
}

// TestConfigDigitsOnlyBlankIsSilentDefault checks that an unset or blank knob
// is not a typo: it yields the default with no warning.
func TestConfigDigitsOnlyBlankIsSilentDefault(t *testing.T) {
	for _, knob := range digitsKnobs() {
		t.Run(knob.env, func(t *testing.T) {
			setupEnv(t)
			rec := record(t)
			t.Setenv(knob.env, "   ")

			if got := knob.read(mustLoad(t)); got != knob.fallback {
				t.Errorf("blank %s resolved to %d, want the default %d", knob.env, got, knob.fallback)
			}
			if got := rec.containing("could not parse"); len(got) != 0 {
				t.Errorf("warnings = %q, want none", got)
			}
		})
	}
}

// Prompt-analysis and duplicate-detection variables.
const (
	envSampleRate = "FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE"
	envDupDetect  = "FRUGAL_DUPLICATE_REQUEST_DETECTION"
	envDupWindow  = "FRUGAL_DUPLICATE_WINDOW_SECONDS"
	envDupCap     = "FRUGAL_DUPLICATE_CAPACITY"
	envDupFPRate  = "FRUGAL_DUPLICATE_FP_RATE"
	envDupGens    = "FRUGAL_DUPLICATE_GENERATIONS"
)

// promptCase is one input for one variable. unset leaves the variable out of the
// environment entirely; warn is the single warning the variable must produce, or
// empty when the value must be accepted silently.
type promptCase struct {
	value string
	unset bool
	warn  string
}

// loadPromptCase loads the configuration three times with env set per the case,
// as repeated StartAICall loads would, and returns the last configuration with
// the warnings that mention env.
func loadPromptCase(t *testing.T, env string, c promptCase) (*frugal.Config, []string) {
	t.Helper()
	setupEnv(t)
	rec := record(t)
	if !c.unset {
		t.Setenv(env, c.value)
	}
	var cfg *frugal.Config
	for range 3 {
		cfg = mustLoad(t)
	}
	return cfg, rec.containing(env)
}

// checkWarnings asserts the warnings are exactly the case's expected single one,
// or none.
func checkWarnings(t *testing.T, env string, c promptCase, got []string) {
	t.Helper()
	switch {
	case c.warn == "" && len(got) != 0:
		t.Errorf("%s=%q warned %q, want silence", env, c.value, got)
	case c.warn != "" && (len(got) != 1 || got[0] != c.warn):
		t.Errorf("%s=%q warnings = %q, want exactly [%q]", env, c.value, got, c.warn)
	}
}

func TestConfigPromptStatsDefaults(t *testing.T) {
	setupEnv(t)
	rec := record(t)
	cfg := mustLoad(t)
	if cfg.PromptAnalysisSampleRate != 0.1 || !cfg.DuplicateDetection ||
		cfg.DuplicateWindow != time.Hour || cfg.DuplicateCapacity != 10000 ||
		cfg.DuplicateFPRate != 0.01 || cfg.DuplicateGenerations != 2 {
		t.Errorf("defaults = %+v, want rate 0.1, detection on, 1h, 10000, 0.01, 2", cfg)
	}
	if frugal.DefaultPromptAnalysisSampleRate != 0.1 || frugal.DefaultDuplicateWindow != time.Hour ||
		frugal.DefaultDuplicateCapacity != 10000 || frugal.DefaultDuplicateFPRate != 0.01 ||
		frugal.DefaultDuplicateGenerations != 2 {
		t.Error("exported defaults drifted from 0.1, 1h, 10000, 0.01, 2")
	}
	if got := rec.all(); len(got) != 0 {
		t.Errorf("defaults emitted %+v, want silence", got)
	}
}

func TestConfigPromptAnalysisSampleRate(t *testing.T) {
	bad := func(raw string) promptCase {
		return promptCase{value: raw, warn: "could not parse " + envSampleRate + "=" + raw + "; using default 0.1"}
	}
	cases := []struct {
		promptCase
		want float64
	}{
		{promptCase{unset: true}, 0.1},
		{promptCase{value: ""}, 0.1},
		{promptCase{value: "   "}, 0.1},
		{promptCase{value: "0"}, 0},
		{promptCase{value: "1"}, 1},
		{promptCase{value: "0.25"}, 0.25},
		{promptCase{value: ".5"}, 0.5},
		{promptCase{value: "1."}, 1},
		{promptCase{value: "1e-1"}, 0.1},
		{promptCase{value: "2.5E-1"}, 0.25},
		{promptCase{value: " 0.3 "}, 0.3},
		{bad("abc"), 0.1},
		{bad("0.5abc"), 0.1},
		{bad("+0.5"), 0.1},
		{bad("-0.1"), 0.1},
		{bad("nan"), 0.1},
		{bad("Infinity"), 0.1},
		{bad("1_0"), 0.1},
		{bad("1.5"), 0.1},
		{bad("2"), 0.1},
		{bad("1e1"), 0.1},
		{bad("1e999"), 0.1},
	}
	for _, c := range cases {
		t.Run(strconv.Quote(c.value)+fmt.Sprint(c.unset), func(t *testing.T) {
			cfg, warnings := loadPromptCase(t, envSampleRate, c.promptCase)
			if cfg.PromptAnalysisSampleRate != c.want {
				t.Errorf("%s=%q resolved to %v, want %v", envSampleRate, c.value, cfg.PromptAnalysisSampleRate, c.want)
			}
			checkWarnings(t, envSampleRate, c.promptCase, warnings)
		})
	}
}

func TestConfigDuplicateDetection(t *testing.T) {
	unrecognized := func(raw string) promptCase {
		return promptCase{value: raw, warn: envDupDetect + "='" + raw +
			"' is not a recognized value; duplicate detection remains ENABLED. " +
			"Use one of 0/false/no/off to disable it."}
	}
	cases := []struct {
		promptCase
		want bool
	}{
		{promptCase{unset: true}, true},
		{promptCase{value: ""}, true},
		{promptCase{value: "  "}, true},
		{promptCase{value: "1"}, true},
		{promptCase{value: "true"}, true},
		{promptCase{value: "YES"}, true},
		{promptCase{value: " on "}, true},
		{promptCase{value: "0"}, false},
		{promptCase{value: "false"}, false},
		{promptCase{value: "no"}, false},
		{promptCase{value: "off"}, false},
		{promptCase{value: " OFF "}, false},
		{promptCase{value: "False"}, false},
		{unrecognized("disabled"), true},
		{unrecognized("n"), true},
		{unrecognized("2"), true},
	}
	for _, c := range cases {
		t.Run(strconv.Quote(c.value)+fmt.Sprint(c.unset), func(t *testing.T) {
			cfg, warnings := loadPromptCase(t, envDupDetect, c.promptCase)
			if cfg.DuplicateDetection != c.want {
				t.Errorf("%s=%q resolved to %v, want %v", envDupDetect, c.value, cfg.DuplicateDetection, c.want)
			}
			checkWarnings(t, envDupDetect, c.promptCase, warnings)
		})
	}
}

func TestConfigDuplicateWindowSeconds(t *testing.T) {
	outOfRange := func(raw, shown string) promptCase {
		return promptCase{value: raw, warn: envDupWindow + "=" + shown + " is out of range; using 3600"}
	}
	clamped := promptCase{value: "86401", warn: envDupWindow + "=86401 is out of range; using 86400"}
	cases := []struct {
		promptCase
		want time.Duration
	}{
		{promptCase{unset: true}, time.Hour},
		{promptCase{value: ""}, time.Hour},
		{promptCase{value: "  "}, time.Hour},
		{promptCase{value: "30"}, 30 * time.Second},
		{promptCase{value: " 120 "}, 2 * time.Minute},
		{promptCase{value: "0.5"}, 500 * time.Millisecond},
		{promptCase{value: "0.1"}, 100 * time.Millisecond},
		{promptCase{value: "86400"}, 24 * time.Hour},
		{clamped, 24 * time.Hour},
		{promptCase{value: "1e9", warn: envDupWindow + "=1000000000 is out of range; using 86400"}, 24 * time.Hour},
		{outOfRange("0", "0"), time.Hour},
		{outOfRange("1e-10", "1e-10"), time.Hour},
		{outOfRange("-5", "-5"), time.Hour},
		{outOfRange("nan", "NaN"), time.Hour},
		{outOfRange("inf", "+Inf"), time.Hour},
		{outOfRange("1e999", "+Inf"), time.Hour},
		{promptCase{value: "abc", warn: "could not parse " + envDupWindow + "=abc; using default 3600"}, time.Hour},
		{promptCase{value: "5s", warn: "could not parse " + envDupWindow + "=5s; using default 3600"}, time.Hour},
	}
	for _, c := range cases {
		t.Run(strconv.Quote(c.value)+fmt.Sprint(c.unset), func(t *testing.T) {
			cfg, warnings := loadPromptCase(t, envDupWindow, c.promptCase)
			if cfg.DuplicateWindow != c.want {
				t.Errorf("%s=%q resolved to %v, want %v", envDupWindow, c.value, cfg.DuplicateWindow, c.want)
			}
			checkWarnings(t, envDupWindow, c.promptCase, warnings)
		})
	}
}

// TestConfigDuplicateBoundedIntegers covers the two integer knobs, capacity and
// generations: at least 1, at most their maximum, clamped from above and
// defaulted from below, each with one warning.
func TestConfigDuplicateBoundedIntegers(t *testing.T) {
	knobs := []struct {
		env      string
		read     func(*frugal.Config) int
		fallback int
		maximum  int
	}{
		{envDupCap, func(c *frugal.Config) int { return c.DuplicateCapacity }, 10000, 1000000},
		{envDupGens, func(c *frugal.Config) int { return c.DuplicateGenerations }, 2, 16},
	}
	for _, knob := range knobs {
		outOfRange := func(raw string, used int) promptCase {
			return promptCase{value: raw, warn: fmt.Sprintf("%s=%s is out of range; using %d", knob.env, raw, used)}
		}
		unparseable := func(raw string) promptCase {
			return promptCase{value: raw, warn: fmt.Sprintf("could not parse %s=%s; using default %d", knob.env, raw, knob.fallback)}
		}
		cases := []struct {
			promptCase
			want int
		}{
			{promptCase{unset: true}, knob.fallback},
			{promptCase{value: ""}, knob.fallback},
			{promptCase{value: "  "}, knob.fallback},
			{promptCase{value: "1"}, 1},
			{promptCase{value: " 5 "}, 5},
			{promptCase{value: "+7"}, 7},
			{promptCase{value: strconv.Itoa(knob.maximum)}, knob.maximum},
			{outOfRange(strconv.Itoa(knob.maximum+1), knob.maximum), knob.maximum},
			{promptCase{
				value: "99999999999999999999",
				warn:  fmt.Sprintf("%s=9223372036854775807 is out of range; using %d", knob.env, knob.maximum),
			}, knob.maximum},
			{outOfRange("0", knob.fallback), knob.fallback},
			{outOfRange("-3", knob.fallback), knob.fallback},
			{unparseable("abc"), knob.fallback},
			{unparseable("1.5"), knob.fallback},
			{unparseable("1e3"), knob.fallback},
			{unparseable("1_000"), knob.fallback},
		}
		for _, c := range cases {
			t.Run(knob.env+"="+strconv.Quote(c.value)+fmt.Sprint(c.unset), func(t *testing.T) {
				cfg, warnings := loadPromptCase(t, knob.env, c.promptCase)
				if got := knob.read(cfg); got != c.want {
					t.Errorf("%s=%q resolved to %d, want %d", knob.env, c.value, got, c.want)
				}
				checkWarnings(t, knob.env, c.promptCase, warnings)
			})
		}
	}
}

func TestConfigDuplicateFPRate(t *testing.T) {
	outOfRange := func(raw, shown, used string) promptCase {
		return promptCase{value: raw, warn: envDupFPRate + "=" + shown + " is out of range; using " + used}
	}
	cases := []struct {
		promptCase
		want float64
	}{
		{promptCase{unset: true}, 0.01},
		{promptCase{value: ""}, 0.01},
		{promptCase{value: "  "}, 0.01},
		{promptCase{value: "0.001"}, 0.001},
		{promptCase{value: " 0.2 "}, 0.2},
		{promptCase{value: "1e-6"}, 1e-6},
		{promptCase{value: "0.5"}, 0.5},
		{outOfRange("0.7", "0.7", "0.5"), 0.5},
		{outOfRange("0.99999", "0.99999", "0.5"), 0.5},
		{promptCase{
			value: "1e-7",
			warn:  envDupFPRate + "=1e-7 is below the minimum 0.000001; clamping to 0.000001",
		}, 1e-6},
		{outOfRange("1", "1", "0.01"), 0.01},
		{outOfRange("1.5", "1.5", "0.01"), 0.01},
		{outOfRange("0", "0", "0.01"), 0.01},
		{outOfRange("-0.1", "-0.1", "0.01"), 0.01},
		{outOfRange("nan", "NaN", "0.01"), 0.01},
		{outOfRange("inf", "+Inf", "0.01"), 0.01},
		{promptCase{value: "abc", warn: "could not parse " + envDupFPRate + "=abc; using default 0.01"}, 0.01},
		{promptCase{value: "1%", warn: "could not parse " + envDupFPRate + "=1%; using default 0.01"}, 0.01},
		{promptCase{value: "0x1p-7", warn: "could not parse " + envDupFPRate + "=0x1p-7; using default 0.01"}, 0.01},
	}
	for _, c := range cases {
		t.Run(strconv.Quote(c.value)+fmt.Sprint(c.unset), func(t *testing.T) {
			cfg, warnings := loadPromptCase(t, envDupFPRate, c.promptCase)
			if cfg.DuplicateFPRate != c.want {
				t.Errorf("%s=%q resolved to %v, want %v", envDupFPRate, c.value, cfg.DuplicateFPRate, c.want)
			}
			checkWarnings(t, envDupFPRate, c.promptCase, warnings)
		})
	}
}
