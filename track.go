// The public instrumentation API: StartAICall, TrackAICall, and the usage
// options they accept.
//
// Everything here is written to the same rule: instrumentation may lose
// telemetry, but it may never change what the host application does. No exported
// function in this file returns an error, panics, or blocks; StartAICall never
// returns nil, so a caller never needs a nil check; and TrackAICall passes the
// wrapped function's value, error, and panic through completely untouched.

package frugal

import (
	"context"
	"fmt"
	"sync"
)

// ModelUnknown is the gen_ai.request.model value used when CallInfo.Model is
// empty. It is an alias of the shared Unknown sentinel: it means "the SDK could
// not determine this", and the platform recognizes the one spelling everywhere.
const ModelUnknown = Unknown

// CallInfo describes the AI call being instrumented. The zero value is valid and
// describes a chat call to an unspecified custom provider.
type CallInfo struct {
	// Provider is the model provider, either the legacy gen_ai.system spelling
	// or the current gen_ai.provider.name one — see Providers for the accepted
	// values. Empty means "custom". An unrecognized value is coerced to
	// "custom" and reported once through the debug channel, unless it was
	// registered through FRUGAL_CUSTOM_PROVIDERS.
	Provider string
	// Operation is the gen_ai.operation.name, such as OpChat or OpEmbeddings.
	// Empty means OpChat. An unrecognized value is coerced to OpOther — never
	// to OpChat, so a typo cannot inflate the real chat series.
	Operation string
	// Model is the model the call requested, reported as gen_ai.request.model.
	// Empty means ModelUnknown.
	Model string
	// MaxTokens is the output-token cap the request carried. Zero means the
	// request declared no cap, and no output-cap-utilization point is recorded.
	MaxTokens int
	// StructuredOutputMode declares whether the request constrained its output:
	// one of StructuredOutputNone, StructuredOutputJSONObject,
	// StructuredOutputJSONSchema, or StructuredOutputTools. Empty and
	// unrecognized values both resolve to StructuredOutputNone.
	//
	// When it is empty and a prompt field (Messages, SystemPrompt, Tools,
	// ResponseFormat) is set, the mode is derived from Tools and
	// ResponseFormat, as the Node and Python SDKs derive it from the payload
	// they wrap; a non-empty value always wins over the derived one. When the
	// request is not passed, declare it: tools when the request carries tools;
	// else StructuredOutputJSONSchema for an OpenAI
	// Chat response_format / Responses text.format of type json_schema, an
	// Anthropic (first-party, Vertex, Claude on Bedrock InvokeModel)
	// output_config.format, or a Bedrock Converse outputConfig.textFormat;
	// StructuredOutputJSONObject for a json_object format. An Anthropic
	// output_config carrying only effort is not a format. The mode always
	// labels the output-cap-utilization histogram, where it is the strongest
	// predictor of why a call saturated its cap. When set, or derived from a
	// prompt field, it also labels the frugal.gen_ai.calls counter; with
	// neither, the calls counter carries no mode at all rather than an assumed
	// "none". MaxTokens alone derives nothing.
	StructuredOutputMode string
	// CustomLabel is an optional caller-defined tag, such as a business unit or
	// feature name, reported as frugal.custom_label on every metric of the call
	// except the frugal.gen_ai.internal_errors setup_failed / emission points.
	// Empty means no label. The value is trimmed and must appear in the
	// FRUGAL_CUSTOM_LABEL allowlist; any other value is reported as
	// CustomLabelOther and warned about once, which keeps the label's
	// cardinality bounded.
	CustomLabel string
	// Batched marks a call submitted through a provider's batch API (for
	// example an OpenAI or Anthropic batch job), reported as frugal.batched on
	// every metric of the call except the frugal.gen_ai.internal_errors points.
	// False, the default, means an ordinary synchronous or streaming request.
	// A successful batched call that reports no WithServiceTier carries
	// frugal.service_tier="batch" on its frugal.gen_ai.calls point.
	Batched bool
	// MessageCount is the number of messages in the request (the length of
	// the conversation history sent). A positive value is reported as
	// frugal.gen_ai.history_depth and as the frugal.history_bucket label on
	// frugal.gen_ai.calls and the token-usage points, and it wins over the
	// length of Messages. Zero (or a negative value) means not reported: the
	// length of Messages is used when Messages is set, and otherwise no history
	// metric or label is emitted.
	MessageCount int

	// Messages is the request's message list, exactly as sent to the provider:
	// a []Message, an OpenAI or Anthropic Go SDK message slice, or any value
	// that JSON-encodes to an array of {"role", "content", "tool_calls"?}
	// objects. Optional. When set it drives history_depth (unless MessageCount
	// is positive), the duplicate-request signal and, for sampled calls, the
	// prompt statistics (few-shot, noise, structured-output hint, cache-prefix
	// stability).
	//
	// StartAICall snapshots every prompt field once, when it runs, so mutating
	// the value afterwards cannot race the emitter. A typed nil counts as unset.
	Messages any
	// SystemPrompt is a top-level system prompt (Anthropic style), as a string
	// or any JSON-encodable value. Optional.
	SystemPrompt any
	// Tools is the request's tool definitions. A non-empty JSON array implies
	// StructuredOutputTools unless StructuredOutputMode is set. Optional.
	Tools any
	// ResponseFormat is the request's response_format, for example
	// {"type":"json_schema",...}. Its type implies the structured-output mode
	// unless StructuredOutputMode is set. Optional.
	ResponseFormat any
	// PreviousResponseID is the OpenAI Responses API previous_response_id of a
	// stateful call. In stateful mode the history lives on the server and
	// Messages holds only the new input, so the handle is part of the
	// duplicate-request signature. Messages must still be a list: wrap a string
	// input as one user message, or the call has no signature and no
	// message-derived statistics. Optional; it creates no prompt input alone.
	PreviousResponseID string
}

// Message is a convenience shape for CallInfo.Messages.
type Message struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	ToolCalls []any  `json:"tool_calls,omitempty"`
}

// callContext resolves the caller-supplied CallInfo to the values that reach the
// wire, applying every default exactly once.
func (info CallInfo) callContext() callContext {
	requestModel := info.Model
	if requestModel == "" {
		requestModel = ModelUnknown
	}
	ctx := callContext{
		system:               info.Provider,
		operation:            info.Operation,
		requestModel:         requestModel,
		maxTokens:            info.MaxTokens,
		structuredOutputMode: normalizeStructuredOutputMode(info.StructuredOutputMode),
		// Raw here; startCall resolves it against the allowlist exactly once.
		customLabel: info.CustomLabel,
		batched:     info.Batched,

		messageCount:                 info.MessageCount,
		structuredOutputModeDeclared: info.StructuredOutputMode != "",
	}
	if info.Messages != nil || info.SystemPrompt != nil || info.Tools != nil || info.ResponseFormat != nil {
		ctx.prompt = promptInput{
			Messages:           info.Messages,
			System:             info.SystemPrompt,
			Tools:              info.Tools,
			ResponseFormat:     info.ResponseFormat,
			MaxTokens:          info.MaxTokens,
			PreviousResponseID: info.PreviousResponseID,
		}
		ctx.hasPromptInput = true
	}
	return ctx
}

// normalizeStructuredOutputMode coerces an unrecognized or empty mode to
// StructuredOutputNone, keeping the label's cardinality fixed at four values.
func normalizeStructuredOutputMode(mode string) string {
	switch mode {
	case StructuredOutputJSONObject, StructuredOutputJSONSchema, StructuredOutputTools:
		return mode
	default:
		return StructuredOutputNone
	}
}

// UsageOption reports one piece of token accounting for a call. Values are
// produced by the WithXxx constructors in this package and consumed by
// AICall.SetUsage, AICall.End, AICall.Fail, and the report callback TrackAICall
// passes to its function.
//
// Applying an option marks its field as reported. That is the whole point of the
// option shape: a field nobody reported emits no point at all, while a field
// explicitly reported as zero emits a zero — a distinction plain struct fields
// cannot express without pointers.
type UsageOption func(*usageData)

// WithResponseModel reports the model the provider actually served, as
// gen_ai.response.model. An empty value omits the attribute.
func WithResponseModel(model string) UsageOption {
	return func(data *usageData) { data.responseModel = model }
}

// WithInputTokens reports prompt tokens, as gen_ai.client.token.usage with
// gen_ai.token.type="input". The convention follows CallInfo.Provider: for the
// OpenAI family (openai, az.ai.openai, azure.ai.openai) input includes cached
// tokens; for every other provider it excludes them. Normalize the vendor
// count to the label you emit: Vertex AI Gemini and Vertex OpenAI-compatible
// prompt counts include the cache, so subtract it there.
func WithInputTokens(tokens int64) UsageOption {
	return func(data *usageData) {
		data.inputTokens = tokens
		data.hasInputTokens = true
	}
}

// WithOutputTokens reports completion tokens, as gen_ai.client.token.usage with
// gen_ai.token.type="output". Reporting them also enables the
// output-cap-utilization histogram when CallInfo.MaxTokens is set (on an
// invoke_agent call, also WithAgentTurns; see there).
func WithOutputTokens(tokens int64) UsageOption {
	return func(data *usageData) {
		data.outputTokens = tokens
		data.hasOutputTokens = true
	}
}

// WithCacheReadTokens reports tokens served from the provider's prompt cache, as
// frugal.gen_ai.cache_read_tokens.
func WithCacheReadTokens(tokens int64) UsageOption {
	return func(data *usageData) {
		data.cacheReadTokens = tokens
		data.hasCacheReadTokens = true
	}
}

// WithCacheWriteTokens reports tokens written to the provider's prompt cache, as
// frugal.gen_ai.cache_write_tokens. The total comes from Anthropic
// usage.cache_creation_input_tokens, OpenAI Chat
// usage.prompt_tokens_details.cache_write_tokens, OpenAI Responses
// usage.input_tokens_details.cache_write_tokens, or Bedrock Converse
// usage.cacheWriteInputTokens.
//
// The same total also feeds frugal.gen_ai.cache_write_tokens_by_ttl: whatever
// part of it WithCacheWriteTokensByTTL does not account for is counted under
// the unknown TTL.
func WithCacheWriteTokens(tokens int64) UsageOption {
	return func(data *usageData) {
		data.cacheWriteTokens = tokens
		data.hasCacheWriteTokens = true
	}
}

// WithCacheWriteTokensByTTL reports the cache-write tokens written with one
// cache TTL, counted on frugal.gen_ai.cache_write_tokens_by_ttl under
// frugal.cache_ttl. ttl is one of the CacheTTL constants:
//
//   - CacheTTL5m / CacheTTL1h: Anthropic
//     usage.cache_creation.ephemeral_5m_input_tokens / ephemeral_1h_input_tokens,
//     or Bedrock Converse usage.cacheDetails entries with that ttl.
//   - CacheTTL30m / CacheTTL12h: OpenAI Responses
//     usage.input_tokens_details.cache_write_tokens_details.ttl_30m_tokens /
//     ttl_12h_tokens.
//
// Any other ttl is counted under CacheTTLUnknown. Apply the option once per
// TTL; reports merge per TTL bucket and the last report for a bucket wins, so
// sum entries that share an unrecognized ttl before reporting them. A negative
// count is ignored.
//
// Report the call's total through WithCacheWriteTokens as well: the part of it
// the per-TTL reports do not cover is counted under unknown, and per-TTL
// reports that add up to more than the total are clamped to it, so with a total
// reported the counter's sum equals the cache_write_tokens histogram's. Without
// WithCacheWriteTokens the histogram records nothing and the buckets are
// counted as reported. Zero buckets emit no point.
func WithCacheWriteTokensByTTL(ttl string, tokens int64) UsageOption {
	return func(data *usageData) {
		if tokens < 0 {
			return
		}
		index := cacheTTLIndex(ttl)
		data.cacheWriteByTTL[index] = tokens
		data.hasCacheWriteByTTL[index] = true
	}
}

// WithFinishReason reports why the response ended, as frugal.finish_reason on
// the frugal.gen_ai.calls point of a successful call. reason is one of the
// FinishReason constants; map a raw vendor value with AnthropicFinishReason,
// ChatFinishReason, ConverseFinishReason, ResponsesFinishReason or
// GeminiFinishReason first. A value outside FinishReasons is reported as FinishReasonOther; an empty value
// clears an earlier report and omits the label.
//
// A streaming call reads the reason from the event that ends the response. The
// label is never on gen_ai.client.token.usage, and Fail never carries it.
func WithFinishReason(reason string) UsageOption {
	return func(data *usageData) {
		data.finishReason = asFinishReason(reason)
	}
}

// WithServiceTier reports the service tier the provider served the call on, as
// frugal.service_tier on the frugal.gen_ai.calls point of a successful call.
// tier is one of the ServiceTier constants; map a raw vendor value with
// OpenAIServiceTier, AnthropicServiceTier or VertexServiceTier first. A value
// outside
// ServiceTiers is reported as ServiceTierOther; an empty value clears an
// earlier report and omits the label.
//
// A call with CallInfo.Batched set that reports no tier carries
// ServiceTierBatch. Fail never carries the label, even when passed
// WithServiceTier: the label rides the success path only.
func WithServiceTier(tier string) UsageOption {
	return func(data *usageData) {
		data.serviceTier = asServiceTier(tier)
	}
}

// WithReasoningTokens reports reasoning or extended-thinking tokens, as
// frugal.gen_ai.reasoning_tokens. They are billed at the output rate but are not
// part of the visible completion, so they are tracked separately.
//
// The source is OpenAI usage.completion_tokens_details.reasoning_tokens (Chat)
// or usage.output_tokens_details.reasoning_tokens (Responses), and Anthropic
// (first-party, Vertex, Claude on Bedrock InvokeModel)
// usage.output_tokens_details.thinking_tokens — on the final message_delta
// event when streaming. Both are a subset of the output tokens: keep reporting
// the full output count through WithOutputTokens and do not add the two.
// Bedrock Converse folds reasoning into outputTokens and reports no separate
// count. Gemini (Vertex AI or the Gemini API) is the exception: its
// usageMetadata.candidatesTokenCount excludes thoughtsTokenCount, so report
// WithReasoningTokens(thoughtsTokenCount) and
// WithOutputTokens(candidatesTokenCount + thoughtsTokenCount).
func WithReasoningTokens(tokens int64) UsageOption {
	return func(data *usageData) {
		data.reasoningTokens = tokens
		data.hasReasoningTokens = true
	}
}

// WithAgentTurns reports how many model-response turns an agent invocation
// completed, as frugal.gen_ai.agent.turns. It is recorded only when the call
// succeeds, its Operation is OpInvokeAgent, and turns is positive; on any other
// call it is ignored. Like every option, the last report wins. On an
// OpInvokeAgent call it also scales the output-cap-utilization ratio to the
// per-response mean, outputTokens / (MaxTokens * turns); without a valid turn
// count an agent call records no cap-utilization point.
//
// Report turns, not tokens, on the agent call by default. Add the token
// options to an invoke_agent call only when the agent's inner model calls are
// NOT also tracked with StartAICall or TrackAICall; otherwise every inner token
// is counted twice, once on the inner call and again on the agent call.
func WithAgentTurns(turns int64) UsageOption {
	return func(data *usageData) {
		data.agentTurns = turns
		data.hasAgentTurns = true
	}
}

// AICall is a handle to one in-flight instrumented call, returned by
// StartAICall. Finish it with End on success or Fail on error.
//
// All methods are safe to call on a nil handle, safe to call concurrently, and
// idempotent: the first of End or Fail wins and every later call is ignored. No
// method ever panics or returns an error.
type AICall struct {
	// emit is nil on the no-op handle, which is what every method checks.
	emit *callEmitter

	mu        sync.Mutex
	usage     usageData
	finalized bool
}

// noopCall is the handle returned when the SDK is disabled or a handle could not
// be built. One shared instance serves every such call: its methods short-circuit
// on the nil emitter before touching any field, so it is never mutated and never
// allocates.
var noopCall = &AICall{}

// StartAICall begins instrumenting an AI call and returns a handle to finish.
//
// It never returns nil, and it never fails in a way the caller has to handle:
// when the SDK is disabled, misconfigured, or unable to build a handle, the
// returned handle is a no-op whose methods do nothing. The call site is resolved
// here, when the calling frame is still on the stack, so the handle can safely
// outlive it.
//
//	call := frugal.StartAICall(frugal.CallInfo{
//	    Provider: frugal.ProviderOpenAI,
//	    Model:    "gpt-4o-mini",
//	})
//	resp, err := client.Do(ctx, req)
//	if err != nil {
//	    call.Fail(err)
//	    return err
//	}
//	call.End(frugal.WithInputTokens(resp.Usage.In), frugal.WithOutputTokens(resp.Usage.Out))
func StartAICall(info CallInfo) (call *AICall) {
	// config is declared outside the guard so the recovery path can tell "the
	// configuration never loaded" (nothing to attribute a failure to) from "it
	// loaded and something later went wrong".
	var config *Config
	defer func() {
		if recovered := recover(); recovered != nil {
			reportSetupFailure(config, recovered)
			call = noopCall
		}
	}()

	config = processConfig()
	if config == nil {
		return noopCall
	}
	emitter, err := beginCall(config, info.callContext())
	if err != nil {
		reportSetupFailure(config, err)
		return noopCall
	}
	return &AICall{emit: emitter}
}

// reportSetupFailure records a failure to build a call handle, on the debug
// channel and — when the configuration had loaded, so there is a project to
// attribute it to — as a frugal.gen_ai.internal_errors point.
//
// Every step is best-effort and self-guarded: this runs on a path that is
// already failing, and it must not turn a lost metric into a lost call.
func reportSetupFailure(config *Config, failure any) {
	defer func() { _ = recover() }()

	failureType := fmt.Sprintf("%T", failure)
	emitLogOnce("track_setup_failed", LevelError, "track setup failed: "+failureType, nil)

	if config == nil {
		return
	}
	built, err := getInstruments(config)
	if err != nil || built == nil {
		return
	}
	built.internalErrors.Add(context.Background(), 1,
		internalErrorAttrs(config, StageSetupFailed, failureType, ""))
}

// SetUsage merges token accounting into the call without finishing it.
//
// Options are applied in order and merge per field, so reporting input tokens
// now and output tokens later keeps both. Calls made after End or Fail are
// ignored — the point has already been emitted, and silently rewriting history
// is worse than dropping a late report.
func (c *AICall) SetUsage(opts ...UsageOption) {
	if c == nil || c.emit == nil || len(opts) == 0 {
		return
	}
	safeCall(c.emit.config, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		// Both guards, deliberately: the handle's own flag covers the ordinary
		// path, and the emitter's covers a handle finalized through any other
		// route.
		if c.finalized || c.emit.isFinalized() {
			return
		}
		applyUsageOptions(&c.usage, opts)
	})
}

// End finishes the call successfully, optionally merging a final batch of usage
// first. It is idempotent, and a no-op after Fail.
func (c *AICall) End(opts ...UsageOption) {
	if c == nil || c.emit == nil {
		return
	}
	safeCall(c.emit.config, func() {
		c.mu.Lock()
		if c.finalized {
			c.mu.Unlock()
			return
		}
		applyUsageOptions(&c.usage, opts)
		c.finalized = true
		usage := c.usage
		c.mu.Unlock()

		// Emit outside the handle lock: recording reaches the debug channel and
		// the customer's callback, which must never run under an SDK lock.
		c.emit.success(usage)
	})
}

// ErrorTyper lets an error choose its own frugal.error.type label instead of
// its bare Go type name. When any error in the chain Fail receives (walked
// with errors.As, so wrapping with fmt.Errorf("...: %w", err) and errors.Join
// keep it) implements ErrorTyper, the label is its FrugalErrorType value.
//
// Return a fixed, provider-style class name such as "RateLimitError" or
// "ThrottlingException", never a message, status text or ID: the value is a
// metric label. The value must be 1 to 64 ASCII letters, digits or
// underscores, starting with a letter or underscore; any other value (empty
// included), or a FrugalErrorType that panics, is ignored and the error is
// labeled by its Go type name as if it did not implement ErrorTyper.
type ErrorTyper interface {
	FrugalErrorType() string
}

// Fail finishes the call as an error, labeling it with the error's type (see
// ErrorTyper to choose the label). It is idempotent, and a no-op after End. A
// nil error is recorded under the "UnknownError" type rather than being
// ignored, because a call that reached Fail did fail.
//
// Fail(err) alone records no token usage, even when SetUsage was called earlier.
// To record what a failed call was billed for, pass the usage to Fail itself:
//
//	call.Fail(err, frugal.WithInputTokens(in), frugal.WithOutputTokens(out))
//
// Usage is recorded only when Fail's own options report at least one billed
// field: input, output, cache-read, cache-write (total or per TTL) or reasoning
// tokens. Options that report none of these, such as WithResponseModel or
// WithFinishReason alone, record no usage. When they do, the options merge over
// any earlier SetUsage reports, last write wins, and the merged usage is
// recorded on the error path with frugal.error.type on every point. Agent turns,
// output-cap utilization, frugal.finish_reason and frugal.service_tier are never
// recorded for a failed call.
func (c *AICall) Fail(err error, opts ...UsageOption) {
	if c == nil || c.emit == nil {
		return
	}
	safeCall(c.emit.config, func() {
		c.mu.Lock()
		if c.finalized {
			c.mu.Unlock()
			return
		}
		// The gate is what Fail's own options report, not how many there are:
		// an option with no billed field must not release earlier SetUsage
		// tokens onto the error path.
		var reported usageData
		applyUsageOptions(&reported, opts)
		applyUsageOptions(&c.usage, opts)
		c.finalized = true
		usage := c.usage
		c.mu.Unlock()

		c.emit.failure(err, usage, reported.reportsBilledUsage())
	})
}

// TrackAICall instruments fn as a single AI call, returning fn's value and error
// unchanged.
//
// fn receives a report callback for token accounting; it may call it any number
// of times, and the reports merge per field. The call finishes automatically:
// successfully when fn returns a nil error, as a failure when it returns a
// non-nil one. A panic inside fn is recorded as a failure and then RE-PANICKED —
// instrumentation observes the customer's control flow, it never changes it.
//
// A failure finishes with a bare Fail, so it records no token usage, including
// anything fn reported before returning its error. To record what a failed call
// was billed for, use StartAICall and pass the usage to Fail itself.
//
//	answer, err := frugal.TrackAICall(
//	    frugal.CallInfo{Provider: frugal.ProviderAnthropic, Model: "claude-sonnet-4"},
//	    func(report func(...frugal.UsageOption)) (string, error) {
//	        resp, err := client.Complete(ctx, req)
//	        if err != nil {
//	            return "", err
//	        }
//	        report(frugal.WithInputTokens(resp.In), frugal.WithOutputTokens(resp.Out))
//	        return resp.Text, nil
//	    },
//	)
func TrackAICall[T any](info CallInfo, fn func(report func(...UsageOption)) (T, error)) (T, error) {
	call := StartAICall(info)

	completed := false
	defer func() {
		if completed {
			return
		}
		recovered := recover()
		if recovered == nil {
			// Not a panic: fn called runtime.Goexit (t.Fatal does this). There
			// is nothing to record and nothing to re-raise; unwinding must
			// continue undisturbed.
			return
		}
		call.Fail(panicAsError(recovered))
		panic(recovered)
	}()

	value, err := fn(call.SetUsage)
	completed = true

	if err != nil {
		call.Fail(err)
		return value, err
	}
	call.End()
	return value, nil
}
