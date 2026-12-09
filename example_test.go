package frugal_test

// Runnable documentation examples.
//
// These are the snippets godoc renders, so they are written the way a real call
// site should look. They need no network and no credentials: TestMain clears the
// SDK's environment variables, which leaves the SDK disabled, so every handle
// here is a no-op and the printed output depends only on the customer code.

import (
	"context"
	"errors"
	"fmt"
	"log"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// callProvider stands in for a real provider client call.
func callProvider(prompt string) (text string, inputTokens, outputTokens int64, err error) {
	return "the answer is 42", 1_240, 96, nil
}

// ExampleStartAICall shows the handle form: start before the call, then finish
// with End or Fail on exactly one path.
func ExampleStartAICall() {
	call := frugal.StartAICall(frugal.CallInfo{
		Provider:  frugal.ProviderOpenAI,
		Operation: frugal.OpChat,
		Model:     "gpt-4o-mini",
		MaxTokens: 512,
	})

	answer, inputTokens, outputTokens, err := callProvider("what is the answer?")
	if err != nil {
		call.Fail(err)
		fmt.Println("call failed")
		return
	}

	call.End(
		frugal.WithResponseModel("gpt-4o-mini-2024-07-18"),
		frugal.WithInputTokens(inputTokens),
		frugal.WithOutputTokens(outputTokens),
	)

	fmt.Println(answer)
	// Output: the answer is 42
}

// ExampleTrackAICall shows the wrapper form, which finishes the call for you:
// successfully when the function returns a nil error, as a failure otherwise.
// The function's value and error pass through untouched.
func ExampleTrackAICall() {
	answer, err := frugal.TrackAICall(
		frugal.CallInfo{
			Provider:             frugal.ProviderAnthropic,
			Model:                "claude-sonnet-4",
			MaxTokens:            1024,
			StructuredOutputMode: frugal.StructuredOutputTools,
		},
		func(report func(...frugal.UsageOption)) (string, error) {
			text, inputTokens, outputTokens, err := callProvider("what is the answer?")
			if err != nil {
				return "", err
			}
			report(
				frugal.WithInputTokens(inputTokens),
				frugal.WithOutputTokens(outputTokens),
				frugal.WithCacheReadTokens(1_024),
			)
			return text, nil
		},
	)
	if err != nil {
		log.Printf("ai call: %v", err)
		return
	}

	fmt.Println(answer)
	// Output: the answer is 42
}

// ExampleTrackAICall_prompt shows how to pass the request's prompt so the SDK can
// derive prompt stats from it: history depth, the structured-output mode, the
// duplicate-request signal and, for a sampled share of calls, few-shot size,
// noise, and cache-prefix stability. Only statistics leave the process, never
// the prompt text. An explicit MessageCount or StructuredOutputMode still wins
// over the derived value.
func ExampleTrackAICall_prompt() {
	answer, err := frugal.TrackAICall(
		frugal.CallInfo{
			Provider: frugal.ProviderOpenAI,
			Model:    "gpt-4o-mini",
			Messages: []frugal.Message{
				{Role: "user", Content: "What is 6 times 7?"},
				{Role: "assistant", Content: "42"},
				{Role: "user", Content: "what is the answer?"},
			},
			SystemPrompt:   "You are a terse assistant.",
			ResponseFormat: map[string]any{"type": "json_object"},
		},
		func(report func(...frugal.UsageOption)) (string, error) {
			text, inputTokens, outputTokens, err := callProvider("what is the answer?")
			if err != nil {
				return "", err
			}
			report(frugal.WithInputTokens(inputTokens), frugal.WithOutputTokens(outputTokens))
			return text, nil
		},
	)
	if err != nil {
		log.Printf("ai call: %v", err)
		return
	}

	fmt.Println(answer)
	// Output: the answer is 42
}

// ExampleStartAICall_agent shows an agent invocation: the call is marked
// OpInvokeAgent and reports its turn count with WithAgentTurns. No token
// options are added because the agent's inner model calls are assumed to be
// tracked on their own; reporting tokens here as well would count them twice.
// Those inner model calls should pass CallInfo.Messages (see
// ExampleTrackAICall_prompt) so they get prompt stats; the agent call itself
// needs none.
// CustomLabel (restricted to the FRUGAL_CUSTOM_LABEL allowlist) and Batched are
// set in the same way.
func ExampleStartAICall_agent() {
	call := frugal.StartAICall(frugal.CallInfo{
		Provider:    frugal.ProviderAnthropic,
		Operation:   frugal.OpInvokeAgent,
		Model:       "claude-sonnet-4",
		CustomLabel: "support",
	})

	answer, turns, err := runAgent("what is the answer?")
	if err != nil {
		call.Fail(err)
		fmt.Println("agent failed")
		return
	}

	call.End(frugal.WithAgentTurns(turns))

	fmt.Println(answer, "after", turns, "turns")
	// Output: the answer is 42 after 4 turns
}

// runAgent stands in for an agent loop that makes several model calls.
func runAgent(task string) (answer string, turns int64, err error) {
	return "the answer is 42", 4, nil
}

// ExampleAICall_Fail shows that a failed call is still recorded — with its
// duration, the call counter, and an error label taken from the error's type.
func ExampleAICall_Fail() {
	call := frugal.StartAICall(frugal.CallInfo{
		Provider: frugal.ProviderAnthropic,
		Model:    "claude-sonnet-4",
	})

	err := errors.New("upstream rate limited")
	call.Fail(err)

	fmt.Println("recorded:", err)
	// Output: recorded: upstream rate limited
}

// ExampleShutdown shows the pattern that every program using this SDK should
// have. Metrics leave the process on a periodic reader, so without this the
// final batch is lost when main returns.
func ExampleShutdown() {
	ctx := context.Background()
	defer func() {
		if err := frugal.Shutdown(ctx); err != nil {
			log.Printf("frugal-metrics: shutdown: %v", err)
		}
	}()

	// Long-running services that are terminated by a signal rather than by
	// main returning can additionally opt into frugal.EnableAutoShutdown().

	call := frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderOpenAI, Model: "gpt-4o-mini"})
	call.End(frugal.WithInputTokens(120), frugal.WithOutputTokens(45))

	fmt.Println("work done")
	// Output: work done
}

// ExampleSetDebugCallback shows how to see the SDK's own diagnostics. They are
// structural — missing configuration, a failing exporter, a cardinality-cap hit
// — and never one entry per AI call, so routing them straight to a logger is
// safe.
func ExampleSetDebugCallback() {
	frugal.SetDebugCallback(func(level frugal.LogLevel, message string, context map[string]any) {
		log.Printf("frugal-metrics [%s] %s %v", level, message, context)
	})
	defer frugal.SetDebugCallback(nil)

	// Diagnostics emitted before registration are replayed through the
	// callback, so registering early in main loses nothing.
	fmt.Println("diagnostics enabled")
	// Output: diagnostics enabled
}
