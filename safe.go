// Safe-call helper — runs instrumentation work so it can never take the host
// application down.
//
// Every emission path is wrapped in safeCall. On a recovered panic the SDK
// reports the failure twice, both best-effort: once on the debug channel (once
// per process, since persistent emission failures are structural rather than
// transient) and once as a frugal.gen_ai.internal_errors point. If reporting the
// failure itself fails, that is swallowed too. The customer's code path is never
// interrupted by instrumentation.

package frugal

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
)

// safeCall runs fn, converting a panic into a recorded internal error labeled
// with config's project and customer identity.
//
// recover only catches panics raised on the SAME goroutine, which is sufficient
// here because the SDK never emits metrics from goroutines it does not own: fn
// always runs inline on the caller's goroutine.
func safeCall(config *Config, fn func()) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		reportEmissionFailure(config, recovered)
	}()
	fn()
}

// reportEmissionFailure records a recovered emission panic on the debug channel
// and, when the SDK is already initialized, as an internal_errors point. The
// point carries the project and customer ids like every other stage, so
// project-scoped queries see it; it never carries the call's custom label.
//
// It never forces initialization: a failure path must not be the thing that
// stands the meter provider up, or a broken emission could turn a disabled SDK
// into an exporting one. It also cannot panic — its own recover guard makes the
// reporting path as inert as the path it reports on.
func reportEmissionFailure(config *Config, recovered any) {
	defer func() {
		_ = recover()
	}()

	failureType := fmt.Sprintf("%T", recovered)
	emitLogOnce("emission_failed", LevelError, "metric emission failed: "+failureType, nil)

	current := currentInstruments()
	if current == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String(AttrFrugalInternalErrorStage, StageEmission),
		attribute.String(AttrFrugalInternalErrorType, failureType),
	}
	if config != nil {
		attrs = internalErrorAttrs(config, StageEmission, failureType, "")
	}
	current.internalErrors.Add(context.Background(), 1, attrs)
}
