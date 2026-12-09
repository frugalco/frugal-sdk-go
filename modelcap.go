// Process-wide cardinality cap for the model axis.
//
// gen_ai.request.model and gen_ai.response.model are free-form provider
// strings: a deployment that mints model ids per experiment (or reads them from
// user input) multiplies every instrument's series count without bound. One
// first-come-first-served registry, shared by BOTH labels, keeps the axis
// bounded: the first N distinct model strings keep their names, and everything
// past them collapses into the Overflow sentinel.
//
// Deliberately one registry for both labels, not two: request and response
// models are overwhelmingly the same strings, and a shared budget is what the
// server-side series count actually cares about.
//
// Mirrors caller.go's applyCap / consumeCapHitEvent shape, including the
// one-shot "cap was just crossed" event the instrument layer drains to emit a
// single internal_errors point. Shared with the Node and Python SDKs.

package frugal

import "sync"

var (
	modelCapMu          sync.Mutex
	seenModels          = make(map[string]struct{})
	modelCapHitNotified bool
	modelCapHitPending  bool
)

// applyModelCap registers model and returns it, or returns Overflow once the
// registry is full.
//
// A non-positive maxModels disables the cap. An empty model passes through.
// The SDK's own sentinels pass through without using a slot: Unknown is one
// value however many call sites produce it, so charging it a slot would evict
// a real model for nothing, and Overflow is the cap's own output, which must
// not occupy a slot in the registry that decides what becomes Overflow.
func applyModelCap(model string, maxModels int) string {
	if model == "" || model == Unknown || model == Overflow || maxModels <= 0 {
		return model
	}

	modelCapMu.Lock()
	defer modelCapMu.Unlock()

	if _, seen := seenModels[model]; seen {
		return model
	}
	if len(seenModels) < maxModels {
		seenModels[model] = struct{}{}
		return model
	}
	if !modelCapHitNotified {
		modelCapHitNotified = true
		modelCapHitPending = true
	}
	return Overflow
}

// consumeModelCapHitEvent reports the model-cap crossing exactly once per
// process: true on the first call after the cap was first hit, false ever
// after. The instrument layer drains it after every applyModelCap so the
// transition surfaces as a single
// frugal.gen_ai.internal_errors{stage=model_cap_hit} point.
func consumeModelCapHitEvent() bool {
	modelCapMu.Lock()
	defer modelCapMu.Unlock()
	if !modelCapHitPending {
		return false
	}
	modelCapHitPending = false
	return true
}

// resetModelCapForTests clears the registry and re-arms the one-shot event.
func resetModelCapForTests() {
	modelCapMu.Lock()
	defer modelCapMu.Unlock()
	clear(seenModels)
	modelCapHitNotified = false
	modelCapHitPending = false
}
