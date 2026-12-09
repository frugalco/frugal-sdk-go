package frugal_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

func TestProviderRegistryResolvesBothSpellings(t *testing.T) {
	resetState(t)
	rec := record(t)

	for _, entry := range frugal.Providers {
		for _, spelling := range []string{entry.System, entry.ProviderName} {
			got := frugal.NormalizeProvider(spelling, nil)
			if got != entry {
				t.Errorf("NormalizeProvider(%q) = %+v, want %+v", spelling, got, entry)
			}
		}
	}
	if got := rec.all(); len(got) != 0 {
		t.Errorf("known providers emitted %+v, want silence", got)
	}
}

func TestProviderRegistryHasExactExpectedPairs(t *testing.T) {
	want := []frugal.ProviderEntry{
		{System: "openai", ProviderName: "openai"},
		{System: "anthropic", ProviderName: "anthropic"},
		{System: "aws.bedrock", ProviderName: "aws.bedrock"},
		{System: "vertex_ai", ProviderName: "gcp.vertex_ai"},
		{System: "az.ai.openai", ProviderName: "azure.ai.openai"},
		{System: "cohere", ProviderName: "cohere"},
		{System: "mistral_ai", ProviderName: "mistral_ai"},
		{System: "deepseek", ProviderName: "deepseek"},
		{System: "groq", ProviderName: "groq"},
		{System: "perplexity", ProviderName: "perplexity"},
		{System: "x_ai", ProviderName: "x_ai"},
		{System: "ibm.watsonx.ai", ProviderName: "ibm.watsonx.ai"},
		{System: "gcp.gemini", ProviderName: "gcp.gemini"},
	}
	if len(frugal.Providers) != len(want) {
		t.Fatalf("registry has %d entries, want %d", len(frugal.Providers), len(want))
	}
	for i, entry := range want {
		if frugal.Providers[i] != entry {
			t.Errorf("Providers[%d] = %+v, want %+v", i, frugal.Providers[i], entry)
		}
	}
}

func TestProviderDualSpellingsMapToOnePair(t *testing.T) {
	resetState(t)
	record(t)

	// vertex_ai and az.ai.openai are the only providers whose legacy and current
	// spellings differ; both spellings must resolve to the same canonical pair.
	vertex := frugal.ProviderEntry{System: "vertex_ai", ProviderName: "gcp.vertex_ai"}
	if got := frugal.NormalizeProvider("vertex_ai", nil); got != vertex {
		t.Errorf("NormalizeProvider(vertex_ai) = %+v, want %+v", got, vertex)
	}
	if got := frugal.NormalizeProvider("gcp.vertex_ai", nil); got != vertex {
		t.Errorf("NormalizeProvider(gcp.vertex_ai) = %+v, want %+v", got, vertex)
	}

	azure := frugal.ProviderEntry{System: "az.ai.openai", ProviderName: "azure.ai.openai"}
	if got := frugal.NormalizeProvider("az.ai.openai", nil); got != azure {
		t.Errorf("NormalizeProvider(az.ai.openai) = %+v, want %+v", got, azure)
	}
	if got := frugal.NormalizeProvider("azure.ai.openai", nil); got != azure {
		t.Errorf("NormalizeProvider(azure.ai.openai) = %+v, want %+v", got, azure)
	}
}

func TestProviderEmptyAndCustomResolveSilently(t *testing.T) {
	resetState(t)
	rec := record(t)

	custom := frugal.ProviderEntry{System: "custom", ProviderName: "custom"}
	for _, value := range []string{"", "custom"} {
		if got := frugal.NormalizeProvider(value, nil); got != custom {
			t.Errorf("NormalizeProvider(%q) = %+v, want %+v", value, got, custom)
		}
	}
	if got := rec.all(); len(got) != 0 {
		t.Errorf("the intended default emitted %+v, want silence", got)
	}
}

func TestProviderTypoCoercesToCustomAndWarnsOnce(t *testing.T) {
	resetState(t)
	rec := record(t)

	custom := frugal.ProviderEntry{System: "custom", ProviderName: "custom"}
	for range 3 {
		if got := frugal.NormalizeProvider("amazon-bedrock", nil); got != custom {
			t.Errorf("NormalizeProvider(amazon-bedrock) = %+v, want %+v", got, custom)
		}
	}
	// A distinct typo must still warn — the de-dupe is per value, not global.
	frugal.NormalizeProvider("gpt-typo", nil)

	if got := rec.containing("amazon-bedrock"); len(got) != 1 {
		t.Fatalf("warnings for amazon-bedrock = %v, want exactly 1", got)
	}
	if got := rec.containing("gpt-typo"); len(got) != 1 {
		t.Errorf("warnings for gpt-typo = %v, want exactly 1", got)
	}
	warning := rec.containing("amazon-bedrock")[0]
	if !strings.Contains(warning, "FRUGAL_CUSTOM_PROVIDERS") {
		t.Errorf("warning %q must point at FRUGAL_CUSTOM_PROVIDERS", warning)
	}
	if level := rec.all()[0].level; level != frugal.LevelWarn {
		t.Errorf("level = %q, want %q", level, frugal.LevelWarn)
	}
}

func TestProviderRegisteredCustomProviderPassesThroughVerbatim(t *testing.T) {
	resetState(t)
	rec := record(t)

	got := frugal.NormalizeProvider("together_ai", []string{"together_ai", "fireworks"})
	want := frugal.ProviderEntry{System: "together_ai", ProviderName: "together_ai"}
	if got != want {
		t.Errorf("NormalizeProvider(together_ai, registered) = %+v, want %+v", got, want)
	}
	if entries := rec.all(); len(entries) != 0 {
		t.Errorf("a registered provider emitted %+v, want silence", entries)
	}

	// The same value, unregistered, still coerces.
	custom := frugal.ProviderEntry{System: "custom", ProviderName: "custom"}
	if got := frugal.NormalizeProvider("ai21", []string{"together_ai"}); got != custom {
		t.Errorf("NormalizeProvider(ai21, registered=together_ai) = %+v, want %+v", got, custom)
	}
	if got := rec.containing("ai21"); len(got) != 1 {
		t.Errorf("warnings for ai21 = %v, want exactly 1", got)
	}
}

func TestProviderOperationAcceptedValuesPassThrough(t *testing.T) {
	resetState(t)
	rec := record(t)

	for _, op := range frugal.OperationsOrdered {
		if got := frugal.NormalizeOperation(op); got != op {
			t.Errorf("NormalizeOperation(%q) = %q, want it unchanged", op, got)
		}
	}
	// An explicit "other" passes through; an empty value defaults to chat.
	if got := frugal.NormalizeOperation("other"); got != "other" {
		t.Errorf(`NormalizeOperation("other") = %q, want "other"`, got)
	}
	if got := frugal.NormalizeOperation(""); got != "chat" {
		t.Errorf(`NormalizeOperation("") = %q, want "chat"`, got)
	}
	if got := rec.all(); len(got) != 0 {
		t.Errorf("accepted operations emitted %+v, want silence", got)
	}
}

func TestProviderOperationTypoCoercesToOtherNotChat(t *testing.T) {
	resetState(t)
	rec := record(t)

	for range 3 {
		// A typo must land in a distinguishable bucket rather than inflating
		// the real chat series.
		if got := frugal.NormalizeOperation("summarize"); got != "other" {
			t.Errorf(`NormalizeOperation("summarize") = %q, want "other"`, got)
		}
	}
	warnings := rec.containing("summarize")
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly 1", warnings)
	}
	// The accepted-value list keeps the siblings' ordering so all three SDKs
	// emit an identical diagnostic.
	if want := strings.Join(frugal.OperationsOrdered, ", "); !strings.Contains(warnings[0], want) {
		t.Errorf("warning %q must list the accepted operations as %q", warnings[0], want)
	}
}

func TestProviderAndOperationKeysAreIndependent(t *testing.T) {
	resetState(t)
	rec := record(t)

	// The same raw string used as a provider and as an operation is two
	// distinct warn-once keys.
	frugal.NormalizeProvider("bogus", nil)
	frugal.NormalizeOperation("bogus")

	if got := rec.containing("bogus"); len(got) != 2 {
		t.Errorf("warnings = %v, want one per namespace", got)
	}
}

func TestProviderBoundedWarnOnceEmitsCapNotice(t *testing.T) {
	resetState(t)
	rec := record(t)

	// The first maxTrackedInvalid distinct values each warn individually.
	for i := range frugal.MaxTrackedInvalid {
		frugal.NormalizeProvider(fmt.Sprintf("typo-%d", i), nil)
	}
	if got := rec.len(); got != frugal.MaxTrackedInvalid {
		t.Fatalf("emitted %d warnings, want %d", got, frugal.MaxTrackedInvalid)
	}

	// One past the cap: a single generic notice, and no per-value warning.
	frugal.NormalizeProvider("typo-over-cap", nil)
	if got := rec.containing("typo-over-cap"); len(got) != 0 {
		t.Errorf("over-cap value warned individually: %v", got)
	}
	notices := rec.containing("distinct invalid provider/operation values seen")
	if len(notices) != 1 {
		t.Fatalf("cap notices = %v, want exactly 1", notices)
	}
	if !strings.Contains(notices[0], fmt.Sprintf("%d+", frugal.MaxTrackedInvalid)) {
		t.Errorf("cap notice %q must name the cap", notices[0])
	}

	// Everything beyond that is coerced silently.
	frugal.NormalizeProvider("typo-still-over", nil)
	frugal.NormalizeOperation("typo-operation")
	if got := rec.len(); got != frugal.MaxTrackedInvalid+1 {
		t.Errorf("emitted %d warnings in total, want %d",
			got, frugal.MaxTrackedInvalid+1)
	}

	// Values already tracked keep de-duping rather than tripping the notice.
	frugal.NormalizeProvider("typo-0", nil)
	if got := rec.len(); got != frugal.MaxTrackedInvalid+1 {
		t.Errorf("a tracked value re-warned: total %d", got)
	}
}

func TestProviderConcurrentNormalizeIsRaceFree(t *testing.T) {
	resetState(t)
	rec := record(t)

	const goroutines = 16
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 20 {
				// Distinct typos across goroutines exercise the bounded
				// warn-once state under contention.
				frugal.NormalizeProvider(fmt.Sprintf("typo-%d-%d", i, j), nil)
				frugal.NormalizeOperation(fmt.Sprintf("op-%d-%d", i, j))
				frugal.NormalizeProvider("openai", nil)
				frugal.NormalizeOperation("chat")
			}
		}()
	}
	wg.Wait()

	// The cap holds under concurrency: at most the tracked values plus the one
	// generic notice may have been emitted.
	if got := rec.len(); got > frugal.MaxTrackedInvalid+1 {
		t.Errorf("emitted %d warnings, want at most %d",
			got, frugal.MaxTrackedInvalid+1)
	}
	if got := rec.containing("distinct invalid provider/operation values seen"); len(got) > 1 {
		t.Errorf("cap notices = %d, want at most 1", len(got))
	}
}
