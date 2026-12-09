package frugal_test

// ErrorTyper: a caller-chosen frugal.error.type label.

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// typedError reports a fixed label through ErrorTyper.
type typedError struct{ label string }

func (e *typedError) Error() string           { return "typed: " + e.label }
func (e *typedError) FrugalErrorType() string { return e.label }

// nilTyper panics when FrugalErrorType is called on a nil pointer.
type nilTyper struct{ label string }

func (e *nilTyper) Error() string           { return "nil typer" }
func (e *nilTyper) FrugalErrorType() string { return e.label }

var _ frugal.ErrorTyper = (*typedError)(nil)

func TestErrorTyperRule(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "direct", err: &typedError{label: "RateLimitError"}, want: "RateLimitError"},
		{name: "wrapped", err: fmt.Errorf("vertex: %w", &typedError{label: "RateLimitError"}), want: "RateLimitError"},
		{name: "double wrapped", err: fmt.Errorf("a: %w", fmt.Errorf("b: %w", &typedError{label: "ThrottlingException"})), want: "ThrottlingException"},
		{name: "joined", err: errors.Join(boom{}, &typedError{label: "APITimeoutError"}), want: "APITimeoutError"},
		{name: "underscore and digits", err: &typedError{label: "_Error_429"}, want: "_Error_429"},
		{name: "max length", err: &typedError{label: strings.Repeat("E", 64)}, want: strings.Repeat("E", 64)},
		// Invalid labels fall back to the Go type-name rule.
		{name: "empty", err: &typedError{label: ""}, want: "typedError"},
		{name: "too long", err: &typedError{label: strings.Repeat("E", 65)}, want: "typedError"},
		{name: "space", err: &typedError{label: "Rate limited"}, want: "typedError"},
		{name: "leading digit", err: &typedError{label: "429Error"}, want: "typedError"},
		{name: "dot", err: &typedError{label: "openai.RateLimitError"}, want: "typedError"},
		{name: "non-ASCII", err: &typedError{label: "Érreur"}, want: "typedError"},
		{name: "invalid inside a wrapper", err: fmt.Errorf("x: %w", &typedError{label: "bad label"}), want: "wrapError"},
		{name: "panicking method", err: (*nilTyper)(nil), want: "nilTyper"},
		{name: "no typer", err: boom{}, want: "boom"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := frugal.ErrorTypeName(testCase.err); got != testCase.want {
				t.Errorf("ErrorTypeName(%v) = %q, want %q", testCase.err, got, testCase.want)
			}
		})
	}
}

// TestErrorTyperLabelsFailedCall proves the emitted frugal.error.type comes
// from the ErrorTyper value on every error-path point, through a wrapper.
func TestErrorTyperLabelsFailedCall(t *testing.T) {
	captured := trackEnv(t)

	call := frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderGCPVertexAI})
	call.Fail(fmt.Errorf("vertex 429: %w", &typedError{label: "RateLimitError"}),
		frugal.WithInputTokens(3))

	points := captured.collect(t)
	want := map[string]any{frugal.AttrFrugalErrorType: "RateLimitError"}
	assertAttrs(t, onlyPoint(t, points, frugal.MetricErrors), want)
	assertAttrs(t, onlyPoint(t, points, frugal.MetricCalls), want)
	assertAttrs(t, tokenPoint(t, points, "input"), want)
}
