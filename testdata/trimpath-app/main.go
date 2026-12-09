// Command trimpath-app is the subject of the SDK's build-stability test.
//
// It is a deliberately tiny program that instruments one AI call from a named
// function in package main, so the caller attribution it emits is fully
// predictable: frugal.caller_file must be "main.go" and frugal.caller_function
// must be "main.performAICall".
//
// The test builds it with -trimpath — the flag CI builds use to keep binaries
// reproducible, and the flag that replaces absolute source paths with
// module-relative ones. That rewriting is exactly what the SDK's caller
// relativization has to survive: the Frugal platform joins call sites on
// frugal.caller_file, so the value has to come out identical whether or not the
// binary was trimmed, and identical between two builds of the same source.
//
// It runs with FRUGAL_METRICS_EXPORTER=console, which selects the stdout console
// exporter. The metrics therefore land on this process's stdout, where the test
// can read them, and no network is involved.
//
// This directory is a module of its own, resolving the SDK through a local
// replace directive. It lives under testdata/ so the Go tool ignores it: it
// never joins the parent module's build, its dependencies never reach the
// parent's go.mod, and `go build ./...` in the SDK does not descend into it.
package main

import (
	"context"
	"fmt"
	"os"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// modeEnv selects what the app does. Empty (the default) records one call and
// returns from main; "signal" records one call and then blocks until the process
// is signaled, exercising EnableAutoShutdown.
const modeEnv = "TRIMPATH_APP_MODE"

// performAICall records one instrumented call. Everything the test asserts about
// caller attribution refers to this function: it is the innermost non-SDK frame
// on the stack when StartAICall walks it.
func performAICall() {
	call := frugal.StartAICall(frugal.CallInfo{
		Provider:  frugal.ProviderOpenAI,
		Operation: frugal.OpChat,
		Model:     "gpt-4o-mini",
		MaxTokens: 256,
	})
	call.End(
		frugal.WithResponseModel("gpt-4o-mini-2024-07-18"),
		frugal.WithInputTokens(120),
		frugal.WithOutputTokens(64),
	)
}

func main() {
	if os.Getenv(modeEnv) == "signal" {
		runUntilSignaled()
		return
	}

	ctx := context.Background()
	// The pattern the README leads with, under test here as well as documented.
	defer frugal.Shutdown(ctx)

	performAICall()
}

// runUntilSignaled is the auto-shutdown mode: opt into signal handling, record a
// call, announce readiness, and then block forever. The only way out is the
// signal, so anything that reaches stdout after "ready" was flushed by
// EnableAutoShutdown rather than by main returning.
func runUntilSignaled() {
	frugal.EnableAutoShutdown()
	performAICall()

	fmt.Println("ready")
	select {}
}
