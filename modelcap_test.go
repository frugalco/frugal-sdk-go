package frugal_test

// The FRUGAL_MAX_MODELS cap: one first-come-first-served registry shared by
// gen_ai.request.model and gen_ai.response.model, with a one-shot diagnostic.

import (
	"fmt"
	"sync"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// modelCapEnv configures the SDK from the environment with a model budget and
// a custom-label allowlist, and installs a capture over the loaded config.
func modelCapEnv(t *testing.T, maxModels string) *capture {
	t.Helper()
	clearEnv(t)
	resetState(t)

	t.Setenv("FRUGAL_CUSTOMER_ID", "test-customer")
	t.Setenv("FRUGAL_PROJECT_ID", "test-project")
	t.Setenv("FRUGAL_API_KEY", "test-key")
	t.Setenv("FRUGAL_REPO_ROOT", repoRoot(t))
	t.Setenv("FRUGAL_MAX_MODELS", maxModels)
	t.Setenv("FRUGAL_CUSTOM_LABEL", "billing")

	captured, _ := newCapture(t, mustLoad(t))
	return captured
}

// requestModels lists the gen_ai.request.model value of each calls point.
func requestModels(points []capturedPoint) map[string]bool {
	out := make(map[string]bool)
	for _, point := range byName(points, frugal.MetricCalls) {
		if model, ok := point.attrs[frugal.AttrGenAIRequestModel].(string); ok {
			out[model] = true
		}
	}
	return out
}

// modelCapHits returns the internal_errors points for the model-cap stage.
func modelCapHits(points []capturedPoint) []capturedPoint {
	var out []capturedPoint
	for _, point := range byName(points, frugal.MetricInternalErrors) {
		if point.attrs[frugal.AttrFrugalInternalErrorStage] == frugal.StageModelCapHit {
			out = append(out, point)
		}
	}
	return out
}

func TestModelCapRegistersFirstComeFirstServed(t *testing.T) {
	resetState(t)

	for _, model := range []string{"a", "b"} {
		if got := frugal.ApplyModelCap(model, 2); got != model {
			t.Errorf("ApplyModelCap(%q) under the cap = %q, want it unchanged", model, got)
		}
	}
	if got := frugal.ApplyModelCap("c", 2); got != frugal.Overflow {
		t.Errorf("ApplyModelCap(c) past the cap = %q, want %q", got, frugal.Overflow)
	}
	// A registered model keeps its name after the cap is full.
	if got := frugal.ApplyModelCap("a", 2); got != "a" {
		t.Errorf("registered model after the cap = %q, want a", got)
	}
}

func TestModelCapSentinelsAndEmptyAreUncharged(t *testing.T) {
	resetState(t)

	for _, model := range []string{frugal.Unknown, frugal.Overflow, ""} {
		for range 3 {
			if got := frugal.ApplyModelCap(model, 1); got != model {
				t.Errorf("ApplyModelCap(%q) = %q, want it unchanged", model, got)
			}
		}
	}
	// The single slot is still free for a real model.
	if got := frugal.ApplyModelCap("real", 1); got != "real" {
		t.Errorf("first real model = %q, want real (sentinels must not use a slot)", got)
	}
	if frugal.ConsumeModelCapHitEvent() {
		t.Error("sentinels armed the cap-hit event")
	}
}

func TestModelCapZeroOrNegativeDisablesTheCap(t *testing.T) {
	resetState(t)

	for _, max := range []int{0, -1} {
		for index := range 50 {
			model := fmt.Sprintf("m%d-%d", max, index)
			if got := frugal.ApplyModelCap(model, max); got != model {
				t.Fatalf("ApplyModelCap(%q, %d) = %q, want it unchanged", model, max, got)
			}
		}
	}
	if frugal.ConsumeModelCapHitEvent() {
		t.Error("a disabled cap armed the cap-hit event")
	}
}

func TestModelCapHitEventIsOneShot(t *testing.T) {
	resetState(t)

	frugal.ApplyModelCap("a", 1)
	if frugal.ConsumeModelCapHitEvent() {
		t.Fatal("event armed before the cap was crossed")
	}
	frugal.ApplyModelCap("b", 1)
	frugal.ApplyModelCap("c", 1)
	if !frugal.ConsumeModelCapHitEvent() {
		t.Fatal("event not armed after the cap was crossed")
	}
	frugal.ApplyModelCap("d", 1)
	if frugal.ConsumeModelCapHitEvent() {
		t.Error("event fired a second time")
	}
}

func TestModelCapDefaultFromConfig(t *testing.T) {
	setupEnv(t)
	if got := mustLoad(t).MaxModels; got != frugal.DefaultMaxModels {
		t.Errorf("MaxModels = %d, want %d", got, frugal.DefaultMaxModels)
	}
	if frugal.DefaultMaxModels != 100 {
		t.Errorf("DefaultMaxModels = %d, want 100 (sibling parity)", frugal.DefaultMaxModels)
	}
	t.Setenv("FRUGAL_MAX_MODELS", "7")
	if got := mustLoad(t).MaxModels; got != 7 {
		t.Errorf("MaxModels = %d, want 7", got)
	}
}

func TestModelCapAppliesToRequestModelOnEveryPoint(t *testing.T) {
	captured := modelCapEnv(t, "1")

	frugal.StartAICall(frugal.CallInfo{Model: "gpt-a"}).End(frugal.WithInputTokens(1))
	frugal.StartAICall(frugal.CallInfo{Model: "gpt-b"}).End(frugal.WithInputTokens(1))

	points := captured.collect(t)
	got := requestModels(points)
	if !got["gpt-a"] || !got[frugal.Overflow] || got["gpt-b"] {
		t.Errorf("request models = %v, want gpt-a and %s only", got, frugal.Overflow)
	}
	for _, point := range byName(points, frugal.MetricTokenUsage) {
		if point.attrs[frugal.AttrGenAIRequestModel] == "gpt-b" {
			t.Errorf("token.usage carried the uncapped model: %+v", point.attrs)
		}
	}
}

func TestModelCapRequestAndResponseShareOneBudget(t *testing.T) {
	captured := modelCapEnv(t, "2")

	// Request "a" and response "b" fill the two shared slots.
	frugal.StartAICall(frugal.CallInfo{Model: "a"}).End(frugal.WithResponseModel("b"))
	// Response "c" is past the shared budget; request "b" is already known.
	frugal.StartAICall(frugal.CallInfo{Model: "b"}).End(frugal.WithResponseModel("c"))

	responses := make(map[string]bool)
	for _, point := range byName(captured.collect(t), frugal.MetricCalls) {
		if model, ok := point.attrs[frugal.AttrGenAIResponseModel].(string); ok {
			responses[model] = true
		}
	}
	if !responses["b"] || !responses[frugal.Overflow] || responses["c"] {
		t.Errorf("response models = %v, want b and %s only", responses, frugal.Overflow)
	}
}

func TestModelCapHitEmitsOneInternalErrorWithIdentityAndLabel(t *testing.T) {
	captured := modelCapEnv(t, "1")
	rec := record(t)

	frugal.StartAICall(frugal.CallInfo{Model: "a", CustomLabel: "billing"}).End()
	frugal.StartAICall(frugal.CallInfo{Model: "b", CustomLabel: "billing"}).End()
	frugal.StartAICall(frugal.CallInfo{Model: "c", CustomLabel: "billing"}).End()

	hits := modelCapHits(captured.collect(t))
	if len(hits) != 1 {
		t.Fatalf("model_cap_hit points = %d, want 1", len(hits))
	}
	if hits[0].sum != 1 {
		t.Errorf("model_cap_hit value = %v, want 1", hits[0].sum)
	}
	assertAttrs(t, hits[0], map[string]any{
		frugal.AttrFrugalProjectID:   "test-project",
		frugal.AttrFrugalCustomerID:  "test-customer",
		frugal.AttrFrugalCustomLabel: "billing",
	})
	assertNoAttr(t, hits[0], frugal.AttrFrugalInternalErrorType)

	warnings := rec.containing("model cardinality cap hit")
	if len(warnings) != 1 || warnings[0] != frugal.ModelCapHitMessage {
		t.Errorf("warnings = %q, want exactly [%q]", warnings, frugal.ModelCapHitMessage)
	}
	const nodeMessage = "model cardinality cap hit; further distinct models are attributed " +
		"to an overflow bucket. Raise FRUGAL_MAX_MODELS if this is unexpected."
	if frugal.ModelCapHitMessage != nodeMessage {
		t.Errorf("ModelCapHitMessage = %q, want the Node SDK text %q", frugal.ModelCapHitMessage, nodeMessage)
	}
}

func TestModelCapHitWithoutCustomLabelOmitsIt(t *testing.T) {
	captured := modelCapEnv(t, "1")

	frugal.StartAICall(frugal.CallInfo{Model: "a"}).End()
	frugal.StartAICall(frugal.CallInfo{Model: "b"}).End()

	hits := modelCapHits(captured.collect(t))
	if len(hits) != 1 {
		t.Fatalf("model_cap_hit points = %d, want 1", len(hits))
	}
	assertNoAttr(t, hits[0], frugal.AttrFrugalCustomLabel)
}

func TestModelCapResponseFirstCrossingIsReported(t *testing.T) {
	captured := modelCapEnv(t, "1")

	// The request model takes the only slot; the response model is the first
	// to cross the cap, after startCall already drained the event.
	frugal.StartAICall(frugal.CallInfo{Model: "a", CustomLabel: "billing"}).End(frugal.WithResponseModel("served"))

	points := captured.collect(t)
	hits := modelCapHits(points)
	if len(hits) != 1 {
		t.Fatalf("model_cap_hit points = %d, want 1 (response-first crossing)", len(hits))
	}
	assertAttrs(t, hits[0], map[string]any{frugal.AttrFrugalCustomLabel: "billing"})
	call := onlyPoint(t, points, frugal.MetricCalls)
	assertAttrs(t, call, map[string]any{
		frugal.AttrGenAIRequestModel:  "a",
		frugal.AttrGenAIResponseModel: frugal.Overflow,
	})
}

func TestModelCapFailedCallIsCappedToo(t *testing.T) {
	captured := modelCapEnv(t, "1")

	frugal.StartAICall(frugal.CallInfo{Model: "a"}).End()
	frugal.StartAICall(frugal.CallInfo{Model: "b"}).Fail(boom{detail: "x"})

	errorsPoint := onlyPoint(t, captured.collect(t), frugal.MetricErrors)
	assertAttrs(t, errorsPoint, map[string]any{frugal.AttrGenAIRequestModel: frugal.Overflow})
}

func TestModelCapIsRaceFree(t *testing.T) {
	resetState(t)

	const maxModels = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	kept := make(map[string]bool)
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range 50 {
				model := fmt.Sprintf("m%d", (worker*7+index)%40)
				if got := frugal.ApplyModelCap(model, maxModels); got != frugal.Overflow {
					mu.Lock()
					kept[got] = true
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	if len(kept) != maxModels {
		t.Errorf("distinct models kept = %d, want exactly %d", len(kept), maxModels)
	}
	fired := 0
	for range 3 {
		if frugal.ConsumeModelCapHitEvent() {
			fired++
		}
	}
	if fired != 1 {
		t.Errorf("cap-hit event fired %d times, want 1", fired)
	}
}
