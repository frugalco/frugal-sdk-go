# Metrics reference

All metrics follow the OpenTelemetry GenAI semantic convention where a name exists; Frugal-namespaced extensions (`frugal.*`) cover signals semconv does not yet define.

Every metric point carries the attribute set listed under [Attributes](#attributes) below. Probe points are the exception: they carry only the attributes listed under [Probes](#probes).

## Metrics

In addition to the base attribute set (see [Attributes](#attributes)), each metric may carry the extra attributes shown in the rightmost column.

| Name | Kind | Unit | Emitted by | Additional attributes |
| --- | --- | --- | --- | --- |
| `gen_ai.client.operation.duration` | histogram | `s` | every call, success or error | — |
| `gen_ai.client.token.usage` | histogram | `{token}` | every successful call with reported token usage, and a failed call whose `Fail` reported a token field (see the failed-call note below) | `gen_ai.token.type`, `frugal.history_bucket` (when a history depth is known, see [Call shape](#call-shape)) |
| `frugal.gen_ai.calls` | counter | `{call}` | every call, success or error | `frugal.history_bucket` (when a history depth is known), `frugal.structured_output_mode` (when `CallInfo.StructuredOutputMode` is declared or a prompt field is passed), `frugal.finish_reason` (success, when reported), `frugal.service_tier` (success, when reported or `CallInfo.Batched`) |
| `frugal.gen_ai.cache_read_tokens` | histogram | `{token}` | when cache reads are reported (success, or a `Fail` that reported a token field) | — |
| `frugal.gen_ai.cache_write_tokens` | histogram | `{token}` | when cache writes are reported (one record per call; success, or a `Fail` that reported a token field) | — |
| `frugal.gen_ai.cache_write_tokens_by_ttl` | counter | `{token}` | when cache writes are reported (success, or a `Fail` that reported a token field); incremented by tokens per TTL bucket | `frugal.cache_ttl` |
| `frugal.gen_ai.reasoning_tokens` | histogram | `{token}` | when reasoning / extended-thinking tokens are reported (OpenAI reasoning tokens, Anthropic thinking tokens; success, or a `Fail` that reported a token field) | — |
| `frugal.gen_ai.errors` | counter | `{error}` | when the instrumented call fails | `frugal.error.type` |
| `frugal.gen_ai.internal_errors` | counter | `{error}` | frugal-metrics internal failures (cardinality caps, OTel series overflow, instrumentation bugs) | `frugal.internal_error.stage`, `frugal.internal_error.type`, `frugal.instrument` (overflow stage only) |
| `frugal.gen_ai.output_cap_utilization` | histogram | `1` | successful calls when `CallInfo.MaxTokens` was set and output tokens were reported (ratio 0..1); `invoke_agent` calls additionally need a valid turn count (see [Output-cap utilization](#output-cap-utilization)) | `frugal.structured_output_mode` |
| `frugal.gen_ai.agent.turns` | histogram | `{turn}` | successful `invoke_agent` calls that reported a positive turn count through `WithAgentTurns` | — |
| `frugal.gen_ai.history_depth` | histogram | `{message}` | every call, success or error, with `CallInfo.MessageCount` > 0 or a `CallInfo.Messages` list — 100%, not sampled | — |
| `frugal.gen_ai.few_shot_count` | histogram | `{example}` | analyzer-sampled successful calls with a single-turn `Messages` list (count of `(user, assistant)` pairs before the final user message) | — |
| `frugal.gen_ai.few_shot_tokens` | histogram | `{token}` | analyzer-sampled, beside `few_shot_count`: approximate token size of that example block | — |
| `frugal.gen_ai.noise_ratio` | histogram | `1` | analyzer-sampled successful calls with prompt text (HTML / base64 / whitespace fraction of the input) | — |
| `frugal.gen_ai.cache_prefix_stable` | counter | `{call}` | analyzer-sampled successful calls, when an earlier sampled call at the same call site exists (one point per block both calls had) | `frugal.block`, `frugal.stable` |
| `frugal.gen_ai.structured_output_hint` | counter | `{call}` | analyzer-sampled successful calls whose prompt asks for JSON in prose without `Tools` or a `ResponseFormat` type | — |
| `frugal.gen_ai.duplicate_requests` | counter | `{call}` | every call with a `CallInfo.Messages` list, success or error — 100%, not sampled; off when `FRUGAL_DUPLICATE_REQUEST_DETECTION=false` | `frugal.dup_state` |

- `gen_ai.client.token.usage` is split across input and output via the `gen_ai.token.type` attribute (`input` | `output`).
- `gen_ai.client.operation.duration`, `gen_ai.client.token.usage` and `frugal.gen_ai.output_cap_utilization` use explicit bucket boundaries rather than the OTel defaults. See [Histogram bucket boundaries](#histogram-bucket-boundaries).
- **Reported versus zero are different.** A usage field you never report emits no point at all; a field reported as `0` emits a genuine zero. Nothing is inferred from a missing report.
- A **failed** call emits duration, `frugal.gen_ai.calls`, and `frugal.gen_ai.errors` — plus `frugal.gen_ai.history_depth` when a history depth is known and `frugal.gen_ai.duplicate_requests` when the call passed a `Messages` list. It records token usage (including the cache-write TTL split) only when you pass it to `Fail` itself, for example `call.Fail(err, frugal.WithInputTokens(in), frugal.WithOutputTokens(out))`, and only when those options report at least one token field (input, output, cache read, cache write or reasoning); `Fail(err, frugal.WithResponseModel(m))` alone records none. `TrackAICall` finishes a failed call with a bare `Fail`, so it never records usage on failure; use `StartAICall` when you need it. Those options merge over earlier `SetUsage` reports (last write wins) and the merged usage is emitted with `frugal.error.type` on every point, and `gen_ai.response.model` on every point when the usage carries one. A bare `Fail(err)` emits no tokens, even after `SetUsage`, because usage observed before a failure is not necessarily what the provider billed. Token series stay additive: `sum without (frugal.error.type)` gives billed totals. A failed call never records a turn count, output-cap utilization, `frugal.finish_reason`, `frugal.service_tier` or any analyzer metric.
- `frugal.gen_ai.agent.turns` uses explicit buckets `1, 2, 3, 4, 5, 6, 8, 10, 12, 15, 20, 25, 30, 40, 50, 75, 100`. See [Agent invocations](#agent-invocations).
- `frugal.gen_ai.history_depth` is a count of messages, not agent turns: `CallInfo.MessageCount` when positive, else the length of `CallInfo.Messages`. It is recorded for 100% of calls that have either, and never carries `frugal.error.type`, so the series stays additive across success and error. `frugal.gen_ai.duplicate_requests` drops `frugal.error.type` for the same reason.
- `frugal.gen_ai.internal_errors` is a process-level diagnostic and is **excluded from per-component fan-out**; it never carries `frugal.component`.

### Histogram bucket boundaries

Four histograms use explicit bucket boundaries (OTel views) instead of the OTel default `[0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500, 10000]`:

| Histogram | Boundaries |
| --- | --- |
| `gen_ai.client.operation.duration` | `[0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 7.5, 10, 15, 20, 30, 60]` |
| `frugal.gen_ai.output_cap_utilization` | `[0.1, 0.25, 0.5, 0.75, 0.9, 0.95, 0.98, 0.99, 1.0]` |
| `gen_ai.client.token.usage` | `[1, 4, 16, 64, 256, 1024, 4096, 16384, 32768, 65536, 100000, 131072, 200000, 272000, 524288, 1048576, 2097152]` |
| `frugal.gen_ai.agent.turns` | `[1, 2, 3, 4, 5, 6, 8, 10, 12, 15, 20, 25, 30, 40, 50, 75, 100]` |

`frugal.gen_ai.history_depth`, `frugal.gen_ai.few_shot_count`, `frugal.gen_ai.few_shot_tokens` and `frugal.gen_ai.noise_ratio` use the OTel default aggregation, with no explicit bucket boundaries.

The cap-utilization edges are dense near 1.0. OTel buckets are upper-inclusive and the ratio is clamped at 1.0, so the top bucket `(0.99, 1.0]` holds every call at 99% of its cap or more, including calls truncated at the cap; no bucket separates truncated calls from near-cap ones; the token-usage edges include the long-context pricing thresholds (100K, 200K, 272K) so the share of calls above them reads straight off the buckets. The first three arrays are exported as `frugal.OperationDurationBoundaries`, `frugal.OutputCapUtilizationBoundaries` and `frugal.TokenUsageBoundaries`.

### Cache-write TTL split

`frugal.gen_ai.cache_write_tokens_by_ttl` is a counter: each call adds its cache-write tokens to the bucket for their TTL, so when the call reports `WithCacheWriteTokens` its sum equals the sum of `frugal.gen_ai.cache_write_tokens` (per-TTL reports adding up to more than that total are clamped to it, and the uncovered part goes to `unknown`); without a total the histogram records nothing and the buckets are counted as reported. The histogram's one-record-per-call semantics (`_count` = calls with cache writes) are unchanged. It carries the same attributes as `frugal.gen_ai.cache_write_tokens` plus `frugal.cache_ttl`, fans out per component like every other call metric, and is recorded on successful calls and on a failed call whose `Fail` reported a token field. Zero-token buckets are not emitted.

Report the total with `WithCacheWriteTokens` and each TTL bucket the provider breaks out with `WithCacheWriteTokensByTTL(ttl, tokens)`:

| `frugal.cache_ttl` | Constant | Source field |
| --- | --- | --- |
| `5m` | `frugal.CacheTTL5m` | Anthropic `usage.cache_creation.ephemeral_5m_input_tokens`; Bedrock Converse `usage.cacheDetails[]` entries with `ttl: "5m"` |
| `1h` | `frugal.CacheTTL1h` | Anthropic `usage.cache_creation.ephemeral_1h_input_tokens`; Bedrock Converse `usage.cacheDetails[]` entries with `ttl: "1h"` |
| `30m` | `frugal.CacheTTL30m` | OpenAI Responses `usage.input_tokens_details.cache_write_tokens_details.ttl_30m_tokens` |
| `12h` | `frugal.CacheTTL12h` | OpenAI Responses `usage.input_tokens_details.cache_write_tokens_details.ttl_12h_tokens` |
| `unknown` | `frugal.CacheTTLUnknown` | Cache writes with no TTL breakdown (OpenAI Chat `prompt_tokens_details.cache_write_tokens`, Anthropic responses without `cache_creation`), the part of the `WithCacheWriteTokens` total the per-TTL reports do not cover, and any `ttl` outside the four above |

Reports merge per TTL bucket and the last report for a bucket wins, so sum Converse entries that share a `ttl` (or carry unrecognized ones) before reporting them. A negative count is ignored.

Cache-write totals for `WithCacheWriteTokens`: Anthropic `usage.cache_creation_input_tokens`, OpenAI Chat `usage.prompt_tokens_details.cache_write_tokens`, OpenAI Responses `usage.input_tokens_details.cache_write_tokens`, Bedrock Converse `usage.cacheWriteInputTokens`.

```go
call.End(
    frugal.WithCacheWriteTokens(resp.Usage.CacheCreationInputTokens),
    frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL5m, resp.Usage.CacheCreation.Ephemeral5mInputTokens),
    frugal.WithCacheWriteTokensByTTL(frugal.CacheTTL1h, resp.Usage.CacheCreation.Ephemeral1hInputTokens),
)
```

### Thinking and reasoning tokens

`WithReasoningTokens` feeds `frugal.gen_ai.reasoning_tokens`. Report OpenAI `usage.completion_tokens_details.reasoning_tokens` (Chat) or `usage.output_tokens_details.reasoning_tokens` (Responses), and Anthropic (first-party, Vertex, Claude on Bedrock `InvokeModel`) extended-thinking tokens from `usage.output_tokens_details.thinking_tokens` — on the final `message_delta` event when streaming. Both are a subset of the output tokens, so keep reporting the full output count with `WithOutputTokens`. Bedrock `Converse` folds reasoning into `outputTokens` and reports no separate count. Gemini (Vertex AI or the Gemini API) is the exception: `usageMetadata.candidatesTokenCount` excludes `thoughtsTokenCount`, so report `WithReasoningTokens(thoughtsTokenCount)` and `WithOutputTokens(candidatesTokenCount + thoughtsTokenCount)`.

### Input-token convention

What `WithInputTokens` means depends on the call's provider label (`CallInfo.Provider`, emitted as `gen_ai.provider.name`), not on the vendor's wire format. The platform derives uncached input and cache-hit ratios from `input` and `frugal.gen_ai.cache_read_tokens` using this rule, so each call must report input in the convention of the label it emits:

| Provider label | `WithInputTokens` is | Uncached input |
| --- | --- | --- |
| `openai`, `az.ai.openai`, `azure.ai.openai` (the OpenAI family) | **cache-inclusive**: it includes cached tokens (OpenAI `prompt_tokens` / `input_tokens` as returned) | `input - cache_read` |
| every other provider (`anthropic`, `aws.bedrock`, `gcp.vertex_ai`, `gcp.gemini`, `custom`, …) | **cache-exclusive**: cached tokens are not part of it (Anthropic and Bedrock `input_tokens` / `inputTokens` as returned) | `input` |

Callers normalize to the label they emit; the SDK cannot tell which convention a number follows, so it never adjusts it. Report the cached part with `WithCacheReadTokens` in both cases. A vendor whose wire format differs from its label's convention needs a conversion:

- **Vertex AI Gemini** (`generateContent`, labeled `gcp.vertex_ai`): `usageMetadata.promptTokenCount` includes `cachedContentTokenCount`, so report `WithInputTokens(max(0, promptTokenCount - cachedContentTokenCount))` and `WithCacheReadTokens(cachedContentTokenCount)`.
- **Vertex AI OpenAI-compatible endpoints** (`chat/completions` for gpt-oss, Llama and other model-garden models, labeled `gcp.vertex_ai`): `usage.prompt_tokens` includes `prompt_tokens_details.cached_tokens`, so report `WithInputTokens(max(0, prompt_tokens - cached_tokens))` and `WithCacheReadTokens(cached_tokens)`.
- **A cache-exclusive count under an OpenAI-family label** (for example a ledger that already subtracted the cache): add the cached tokens back, `WithInputTokens(input + cacheRead)`. Reporting the exclusive remainder under an inclusive label makes input read near zero on warm calls and the cache-hit ratio meaningless.

```go
cached := int64(resp.UsageMetadata.CachedContentTokenCount)
thoughts := int64(resp.UsageMetadata.ThoughtsTokenCount)
call.End(
    frugal.WithInputTokens(max(0, int64(resp.UsageMetadata.PromptTokenCount)-cached)),
    frugal.WithCacheReadTokens(cached),
    // candidatesTokenCount excludes the thinking tokens, which bill as output.
    frugal.WithOutputTokens(int64(resp.UsageMetadata.CandidatesTokenCount)+thoughts),
    frugal.WithReasoningTokens(thoughts),
    frugal.WithFinishReason(frugal.GeminiFinishReason(resp.Candidates[0].FinishReason)),
)
```

### Output-cap utilization

`frugal.gen_ai.output_cap_utilization` is the share of the declared output budget a response used: `min(1, outputTokens / MaxTokens)`, recorded on success only.

An `invoke_agent` call spans several model responses, each with its own cap, so the ratio there is the **per-response mean**, `min(1, outputTokens / (MaxTokens × turns))`, where `turns` is the value reported through `WithAgentTurns`. The mean hides a single saturated turn among many. An `invoke_agent` call without a valid positive turn count records **no** point, since the ratio would be meaningless. Every other operation ignores turns and is unscaled.

### Agent invocations

`frugal.gen_ai.agent.turns` counts the model-response steps (LLM requests) inside one agent invocation. Report it on a call whose `Operation` is `frugal.OpInvokeAgent`:

```go
call := frugal.StartAICall(frugal.CallInfo{
    Provider:  frugal.ProviderAnthropic,
    Operation: frugal.OpInvokeAgent,
    Model:     "claude-sonnet-4",
})
// ... run the agent ...
call.End(frugal.WithAgentTurns(turns))
```

The point is recorded only when the call **succeeds**, the operation is `invoke_agent`, and the value is positive; on any other operation, on `Fail`, or for zero or negative values it is ignored. Reports merge per field and the last write wins.

**Report turns only, by default.** Add token options (`WithInputTokens`, `WithOutputTokens`, ...) to an `invoke_agent` call only when the agent's inner model calls are **not** also tracked with `StartAICall` / `TrackAICall`. If they are tracked, those inner calls already emit the token usage, and repeating it on the agent call counts every token twice.

### Custom labels

`CallInfo.CustomLabel` is a caller-defined tag, such as a business unit or feature name. When set it is applied as `frugal.custom_label` to every metric of that call, including the call-scoped `cardinality_cap_hit` and `model_cap_hit` internal-error points, except the internal_errors setup_failed/emission points, which carry only project, customer and error type.

The vocabulary is closed. A value must match one of the first 20 comma-separated entries of `FRUGAL_CUSTOM_LABEL` (the 20 is a hard cap with no environment override); any other value is reported as `other`, with a warn-once diagnostic per distinct value:

```text
CustomLabel "<value>" is not in the FRUGAL_CUSTOM_LABEL allowlist — coerced to "other". Add it to the env var (first 20 entries are honored) to attribute it.
```

With the variable unset, every provided value reads `other`. An empty `CustomLabel` means no label and the attribute is omitted. The parsing rules:

- Only the first 20 **raw** comma entries are considered; they are then trimmed, blanks dropped, and duplicates removed in order.
- `other` is reserved. An allowlist entry named `other` is dropped with the warn-once `custom_labels_reserved`: `FRUGAL_CUSTOM_LABEL contains the reserved value "other" (the coercion sentinel); it is ignored — rename that label to keep it distinguishable from coerced values.`
- Non-empty entries past the 20th warn once as `custom_labels_truncated`: `FRUGAL_CUSTOM_LABEL has N non-empty entries past the first 20; they are ignored and values matching them are coerced to "other".` Blank positions, such as a trailing comma after the 20th label, never warn.

### Batched calls

`CallInfo.Batched` marks a call submitted through a provider's batch API. It sets `frugal.batched` to `true` on every metric of the call except the `frugal.gen_ai.internal_errors` points; the default is `false`. This SDK never patches a batch client, so you set the flag yourself and report usage per request. A successful batched call that reports no `WithServiceTier` carries `frugal.service_tier="batch"` on `frugal.gen_ai.calls`; an explicit `WithServiceTier` wins.

### Call shape

The call-shape labels, `frugal.history_bucket` and `frugal.structured_output_mode`, and the `frugal.gen_ai.history_depth` histogram come either from values you declare or from the prompt fields you pass (see [Prompt statistics](#prompt-statistics)). A declaration always wins over a derived value:

- **History depth.** `CallInfo.MessageCount` when it is positive; otherwise the length of `CallInfo.Messages` when that encodes to a JSON array, an empty array included (bucket `0`). With neither, no `frugal.gen_ai.history_depth` point and no `frugal.history_bucket` label are emitted. `MessageCount` `0` means "not reported", so an empty conversation is never labelled `0` by accident; a negative value is treated as unset.
- **Structured-output mode.** `CallInfo.StructuredOutputMode` when it is set; otherwise, when at least one prompt field (`Messages`, `SystemPrompt`, `Tools`, `ResponseFormat`) is passed, the mode derived from them: `tools` when `Tools` encodes to a non-empty array, else `json_object` / `json_schema` from `ResponseFormat`'s `type`, else `none`. With neither, `frugal.structured_output_mode` is absent from `frugal.gen_ai.calls` rather than a manufactured `none`. `MaxTokens` alone passes no prompt field, so it adds no mode label. The resolved mode also labels `frugal.gen_ai.output_cap_utilization`, which defaults to `none`; it is never on `gen_ai.client.token.usage`.

When you declare the mode instead of passing the request, declare `tools` when the request carries tools; else `json_schema` for an OpenAI Chat `response_format` / Responses `text.format` of type `json_schema`, an Anthropic (first-party, Vertex, Claude on Bedrock `InvokeModel`) `output_config.format`, or a Bedrock Converse `outputConfig.textFormat`; `json_object` for a JSON-object format; otherwise `none`. An `output_config` carrying only `effort` is not a format.

### Prompt statistics

Pass the request content on `CallInfo` and the SDK derives the prompt statistics described below. Every field is optional and takes the value exactly as you send it to the provider: a `[]frugal.Message`, an OpenAI or Anthropic Go SDK type, a map, or anything else that `encoding/json` can encode.

| Field | Content |
| --- | --- |
| `Messages` | The message list, an array of `{"role", "content", "tool_calls"?}` objects. `content` may be a string or a list of content parts with `text`. |
| `SystemPrompt` | A top-level system prompt (Anthropic style), a string or any JSON-encodable value. |
| `Tools` | The tool definitions. |
| `ResponseFormat` | The `response_format`, for example `map[string]any{"type": "json_schema", ...}`. |
| `PreviousResponseID` | The OpenAI Responses API `previous_response_id` of a stateful call. It creates no prompt input on its own; with `Messages` it is part of the duplicate signature. `Messages` must still be a list, so wrap a string `input` as one user message: a value that is not a list gives no signature, history depth or message-derived statistics. |

```go
call := frugal.StartAICall(frugal.CallInfo{
    Provider:       frugal.ProviderOpenAI,
    Model:          "gpt-4o-mini",
    MaxTokens:      512,
    Messages:       messages, // []frugal.Message or the provider SDK's slice
    SystemPrompt:   "You are a terse assistant.",
    ResponseFormat: map[string]any{"type": "json_object"},
})
```

A typed nil (such as a nil slice) counts as unset. Raw content never leaves the process: only the statistics, the `first_seen` / `repeat_seen` state and the `stable` comparison are exported; hashes and signatures stay in memory.

**Snapshot at Start.** `StartAICall` (and `TrackAICall`, which calls it) encodes every prompt field once, when it runs, into a private JSON snapshot. Changing or appending to your slices afterwards, even from another goroutine, cannot race the emitter and does not change what is recorded. Pass the request as it is sent; messages added to the conversation after the call are the next call's input.

**Failures stay contained.** A field that cannot be JSON-encoded (its `MarshalJSON` returns an error or panics, it is cyclic, or it holds a channel or function) becomes a constant placeholder. The call still records every core metric, plus one `frugal.gen_ai.internal_errors{stage=call_shape}` point and a warn-once `call-shape label derivation failed: …` diagnostic. The placeholder is ignored by the statistics, and such a call gets no duplicate signature, because a constant placeholder would make unrelated requests look identical.

**Sampling.** `frugal.gen_ai.few_shot_count`, `few_shot_tokens`, `noise_ratio`, `structured_output_hint` and `cache_prefix_stable` are analyzer-sampled at `FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE` (default `0.1`) and recorded on successful calls only, never on `Fail`. Sampling is deterministic per `(caller_file, caller_function, minute)`, and the minute is the one in which `StartAICall` ran: within a minute a given call site is either fully sampled or fully skipped, so the comparisons behind `cache_prefix_stable` see contiguous data when active. The decision is a deterministic 32-bit hash of the call site and the minute, compared with the rate. Everything else is 100%: duration, calls, token usage, cap utilization, `frugal.gen_ai.history_depth`, the `frugal.history_bucket` and `frugal.structured_output_mode` labels, and `frugal.gen_ai.duplicate_requests`.

The analyzer statistics carry the call's base attributes and `gen_ai.response.model` when reported, but no `frugal.history_bucket`. They are computed as follows:

- `few_shot_count` is the number of consecutive `(user, assistant)` pairs after the leading system messages and before the final user message. There is no point when the last message is not from the user, or when any message has role `tool` or non-empty `tool_calls` (a real conversation rather than a few-shot prompt). Zero pairs is a genuine `0`.
- `few_shot_tokens` is `ceil(characters / 4)` over the text of those example messages, counted in Unicode code points. It is reported exactly when `few_shot_count` is.
- `noise_ratio` is `min(1, noise / characters)` over the string `SystemPrompt` plus every message's text, where noise is HTML-tag characters, base64 runs of 40 or more characters, and Unicode whitespace runs of 4 or more. No point when there is no text.
- `structured_output_hint` adds 1 when the request has no non-empty `Tools` and no `ResponseFormat` `type`, and the text asks for JSON in prose (`format as JSON`, `return a [JSON] list|array|object`, `respond with a JSON`, `output must be|should be|in JSON`, case-insensitive).
- `cache_prefix_stable` compares each request block (`system`: the `SystemPrompt` plus the content of system-role messages; `user`: the content of user-role messages; `tools`; `schema`: the `ResponseFormat`) with the previous sampled call at the same call site, and records one point per block that both calls had, with `frugal.stable=true` when its hash matches. The previous hashes live in a per-call-site LRU of at most `FRUGAL_MAX_CALL_SITES` entries (500 when the cap is `0`).

**Duplicate detection.** `frugal.gen_ai.duplicate_requests` is 100%, independent of `FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE`, and **on by default**. Each call that passes a `Messages` list is reduced to a SHA-256 signature over the call site, the request model, the message count, `SystemPrompt`, `Tools`, `ResponseFormat`, `MaxTokens`, `PreviousResponseID` (the Responses API stateful-mode handle), the last message and then `Messages`. The call site, model and count are hashed in full; the other fields, the last message and the whole list each get their own 256 KiB canonical-size budget, so an oversized `Tools` never keeps the messages out and an appended turn always changes the signature, even when the history is past the budget. Every input dimension is bounded, not just the total: string leaves over 8 KiB contribute their first 8 KiB plus their total length, base64 `data:` URLs and Anthropic `{"type":"base64","data":…}` blocks contribute only their media type and length, nesting beyond depth 64 collapses to a marker, and at most 10,000 nodes are walked per budgeted part. Requests identical within those bounds collide, an accepted trade-off for a flat per-call cost. The signature is checked against a shared, time- and size-limited rotating Bloom filter and classified `first_seen` or `repeat_seen`. Failed calls are classified and inserted too: a failed call followed by an identical retry is the archetypal duplicate, so the retry reads `repeat_seen`.

- **Denominator rule.** Only calls with a `Messages` list emit a duplicate point, so the repeat-rate denominator is `first_seen + repeat_seen`, **not** `calls`.
- **Retries count as repeats.** Error-path points carry no `frugal.error.type` label (the counter stays two-valued and additive); to net retries out, compare with `frugal.gen_ai.errors` for the same call site.
- **Sampling parameters are ignored.** The signature excludes temperature, top-p, seed, n and tool choice, so best-of-N and self-consistency workloads read as 100% duplicates.
- **Why a separate counter** (rather than a label on `calls`): the signal has its own kill switch and covers a subset of `calls`, so folding it in would make `calls` non-additive across configurations.

**Turning it off.** Set `FRUGAL_DUPLICATE_REQUEST_DETECTION` to `false`, `0`, `no` or `off` (case-insensitive) and restart the process: no filter is allocated, no signature is computed, and the metric is not emitted. Any other non-empty value that is not an on-switch (`1` / `true` / `yes` / `on`) leaves detection on and warns once. The other knobs:

| Variable | Default | Range | Meaning |
| --- | --- | --- | --- |
| `FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE` | `0.1` | `[0, 1]` | Share of `(call site, minute)` buckets whose successful calls are analyzed. A plain or scientific-notation decimal (`0.25`, `.5`, `1e-1`); `0` turns the analyzer statistics off and `1` analyzes every call. Anything else, out of range included, warns once and uses the default. |
| `FRUGAL_DUPLICATE_WINDOW_SECONDS` | `3600` | `(0, 86400]` | Retention window target, fractions allowed. With `G` generations a signature is remembered for **at least `window × (G−1)/G` and at most `window`** seconds (30 to 60 minutes at defaults), a retention band rather than an exact TTL. Above the maximum clamps with a warning; a non-positive value warns and uses the default. |
| `FRUGAL_DUPLICATE_CAPACITY` | `10000` | `[1, 1000000]` | Expected distinct signatures per window (the Bloom sizing target). Past about 50% fill of the union of generations, a warning is emitted: the false-positive rate degrades and `repeat_seen` inflates. |
| `FRUGAL_DUPLICATE_FP_RATE` | `0.01` | `[1e-6, 0.5]` | Target false-positive rate. Values in `[0.5, 1)` clamp to `0.5` and values below `1e-6` clamp to `1e-6`, each with a warning; `>= 1` or `<= 0` warns and uses the default. |
| `FRUGAL_DUPLICATE_GENERATIONS` | `2` | `[1, 16]` | Rotating-Bloom generation count. Above the maximum clamps with a warning; below 1 warns and uses the default. |

The integer knobs accept an optional sign and surrounding whitespace; an unparseable value warns once (`could not parse <NAME>=<value>; using default <N>`) and uses the default. The filter's bit arrays are allocated on the first duplicate check (about 24 KB at the defaults). If they cannot be allocated, duplicate detection latches off for the process, with one `internal_errors{stage=duplicate_detection}` point and one `LevelError` diagnostic, rather than retrying the allocation on every call.

**Overflowed call sites share one key.** Sampling, the duplicate signature and the `cache_prefix_stable` LRU are all keyed by the call site *after* the `FRUGAL_MAX_CALL_SITES` cap. Call sites past the cap report as `(file, <overflow>)` or `(<overflow>, <overflow>)` (see [Call-site cap](#call-site-cap)), so all overflowed sites with the same attribution share one sampling decision, one LRU entry and one signature namespace. Their `cache_prefix_stable` comparisons can then compare unrelated requests; raise the cap if that matters.

**Cost.** Passing a prompt field has a cost on every call, sampled or not: `StartAICall` JSON-encodes and decodes each field (O(size of the request); `encoding/json` cannot be bounded from outside), derives the history depth and mode, and computes the bounded duplicate signature. What a call **retains** is bounded: an unsampled call keeps only the 64-character signature and a few small values, and releases the snapshot before `StartAICall` returns. A sampled call keeps its whole decoded snapshot until `End` or `Fail` (or until the handle is garbage-collected, if you never finish it), and then runs the statistics over the full text, which is also O(size of the request). A call that passes no prompt field does none of this and behaves exactly as before.

## Attributes

### From the GenAI semantic convention

| Attribute | Example |
| --- | --- |
| `gen_ai.system` | `openai` \| `anthropic` \| `aws.bedrock` \| `vertex_ai` \| `az.ai.openai` \| `cohere` \| `mistral_ai` \| `deepseek` \| `groq` \| `perplexity` \| `x_ai` \| `ibm.watsonx.ai` \| `gcp.gemini` \| `custom` (legacy spelling — see below) |
| `gen_ai.provider.name` | `openai` \| `anthropic` \| `aws.bedrock` \| `gcp.vertex_ai` \| `azure.ai.openai` \| `cohere` \| `mistral_ai` \| `deepseek` \| `groq` \| `perplexity` \| `x_ai` \| `ibm.watsonx.ai` \| `gcp.gemini` \| `custom` (current OTel attribute) |
| `gen_ai.operation.name` | `chat` \| `text_completion` \| `embeddings` \| `generate_content` \| `execute_tool` \| `create_agent` \| `invoke_agent` \| `other` (sentinel for an unrecognized operation) |
| `gen_ai.request.model` | `gpt-4o` / `claude-sonnet-4` / … , or `<unknown>` when `CallInfo.Model` is empty |
| `gen_ai.response.model` | Provider-returned model id, when reported through `WithResponseModel` (often identical to the request model) |
| `gen_ai.token.type` | `input` \| `output` (token usage metric only) |

> **Provider attribute migration.** OTel renamed `gen_ai.system` to `gen_ai.provider.name` (some spellings changed, e.g. `vertex_ai` → `gcp.vertex_ai`). The SDK **dual-emits both** during the transition: every metric carries the legacy `gen_ai.system` value (so existing queries and history keep matching) and the new `gen_ai.provider.name` value. `CallInfo.Provider` accepts either spelling. A value outside the well-known set (e.g. a typo like `amazon-bedrock`) is **coerced to `custom`** on both labels — so a wrong label never reaches metrics — and surfaced once through the debug callback (`SetDebugCallback`), per distinct value, bounded at 32 distinct values plus one cap notice so a high-cardinality caller cannot grow the warning set without limit. To keep a legitimate provider that is not in the registry, register it via `FRUGAL_CUSTOM_PROVIDERS` (up to 10) and it passes through verbatim on both labels. An `Operation` outside the accepted set is coerced to the `other` sentinel (NOT `chat`, so a typo cannot inflate the real chat series) with the same one-time warning — the seven listed values plus an explicit `other` pass through unchanged. The exported `Provider*` / `Op*` constants give autocomplete for callers who want it; the `CallInfo` fields stay `string` so a free-form custom value remains legal.

### Frugal-added

| Attribute | Value |
| --- | --- |
| `frugal.customer_id` | From `FRUGAL_CUSTOMER_ID`; omitted when unset |
| `frugal.project_id` | From `FRUGAL_PROJECT_ID` (or `FRUGAL_METRICS_PROJECT_ID`) |
| `frugal.temporality` | Constant resource attribute `delta`, stamped on every export. Select it in queries to skip older cumulative samples that share the same series. |
| `frugal.component` | From each entry in `FRUGAL_COMPONENTS` — present only on the per-component series, absent on the base project series |
| `frugal.caller_file` | Source file repo-relative to `FRUGAL_REPO_ROOT`, or module-relative for a main-module frame outside it (see [Go caller attribution](#go-caller-attribution)) |
| `frugal.caller_function` | Function containing the call site (see [Go caller attribution](#go-caller-attribution)) |
| `frugal.error.type` | Bare Go type name of the failed call's error, or the value of a `frugal.ErrorTyper` in its chain (error-path metrics only). See [Error type](#error-type-frugalerrortype). |
| `frugal.batched` | `true` when the call was marked `CallInfo.Batched`, `false` otherwise (the default). Present on every metric of the call except the `frugal.gen_ai.internal_errors` points. |
| `frugal.structured_output_mode` | `none` \| `json_object` \| `json_schema` \| `tools`: `CallInfo.StructuredOutputMode` when declared, else derived from the prompt fields. Always on `frugal.gen_ai.output_cap_utilization`; on `frugal.gen_ai.calls` (success and error) only when you declared a mode or passed a prompt field. Never on `gen_ai.client.token.usage`. See [Call shape](#call-shape). |
| `frugal.custom_label` | `CallInfo.CustomLabel`, restricted to the `FRUGAL_CUSTOM_LABEL` allowlist plus `other`. On every metric of the call, except the internal_errors setup_failed/emission points, which carry only project, customer and error type; omitted when unset. See [Custom labels](#custom-labels). |
| `frugal.history_bucket` | Bucket of the history depth (`CallInfo.MessageCount` when positive, else the length of `CallInfo.Messages`): `0` \| `1-2` \| `3-5` \| `6-10` \| `11-20` \| `21-50` \| `51+` (edges inclusive; exported as `frugal.HistoryBuckets`). On `frugal.gen_ai.calls` (success and error) and `gen_ai.client.token.usage`; omitted when neither is available. 100%, not analyzer-sampled. |
| `frugal.block` | `system` \| `user` \| `tools` \| `schema` (`frugal.BlockSystem`, …). Only on `frugal.gen_ai.cache_prefix_stable`. |
| `frugal.stable` | `true` when the block's hash matches the previous sampled call at this call site, else `false`. Only on `frugal.gen_ai.cache_prefix_stable`. |
| `frugal.dup_state` | `first_seen` \| `repeat_seen` (`frugal.DupFirstSeen`, `frugal.DupRepeatSeen`): whether this request's signature was already seen within the duplicate-detection window. Only on `frugal.gen_ai.duplicate_requests`. |
| `frugal.finish_reason` | Normalized stop reason: `stop` \| `length` \| `context_window` \| `tool_call` \| `refusal` \| `content_filter` \| `other` (exported as `frugal.FinishReasons`). From `WithFinishReason`. Only on `frugal.gen_ai.calls`, success path only; omitted when not reported. See [Finish reason](#finish-reason-frugalfinish_reason). |
| `frugal.service_tier` | Normalized service tier: `standard` \| `flex` \| `fast` \| `ultrafast` \| `batch` \| `other` (exported as `frugal.ServiceTiers`). From `WithServiceTier`, or `batch` for a `CallInfo.Batched` call that reported none. Only on `frugal.gen_ai.calls`, success path only; omitted otherwise. See [Service tier](#service-tier-frugalservice_tier). |
| `frugal.cache_ttl` | `5m` \| `1h` \| `30m` \| `12h` \| `unknown` (exported as `frugal.CacheTTLs`). Only on `frugal.gen_ai.cache_write_tokens_by_ttl`. See [Cache-write TTL split](#cache-write-ttl-split). |
| `frugal.instrument` | Name of the OTel instrument that overflowed. Only on `frugal.gen_ai.internal_errors{stage=otel_cardinality_overflow}`. |
| `frugal.internal_error.stage` | Which SDK stage failed. Only on `frugal.gen_ai.internal_errors`. |
| `frugal.internal_error.type` | The Go type of the recovered failure, as `%T` renders it (`UnencodablePrompt` for a `call_shape` prompt field that could not be encoded). Only on `frugal.gen_ai.internal_errors`, and omitted for the configuration-condition stages (`cardinality_cap_hit`, `model_cap_hit`, `otel_cardinality_overflow`), which are not typed failures. |

> **The two error-type rules are deliberately different.** `frugal.error.type` is reduced to a **bare type name**: pointer stars are stripped, type arguments are cut at the `[`, and only the segment after the final dot is kept — so `*github.com/acme/billing.RateLimited` becomes `RateLimited`. The label is therefore a short, stable class name. A `nil` error passed to `Fail`, or a panic with an untyped `nil`, is labeled `UnknownError`. A panic recovered inside `TrackAICall` is labeled by what was thrown, not by the SDK's adapter, so `panic("boom")` reports `string`.
>
> `frugal.internal_error.type` keeps the **raw `%T`** rendering, package path and all; the one fixed value is `call_shape`'s `UnencodablePrompt`. It describes the SDK's own bug rather than the customer's error, and the package path is the useful half when you are the one debugging it.

### Error type (`frugal.error.type`)

The bare type name is only useful when the error's type says what happened. `fmt.Errorf` reports `wrapError` and the AWS SDK reports `OperationError` for every failure. To choose the label, implement `frugal.ErrorTyper` on an error in the chain:

```go
type RateLimitError struct{ Status int }

func (e *RateLimitError) Error() string           { return fmt.Sprintf("rate limited: HTTP %d", e.Status) }
func (e *RateLimitError) FrugalErrorType() string { return "RateLimitError" }

call.Fail(fmt.Errorf("vertex generateContent: %w", &RateLimitError{Status: 429}))
// frugal.error.type="RateLimitError"
```

- **Chain walk.** The SDK takes the first `ErrorTyper` that `errors.As` finds in the error passed to `Fail`, so wrapping with `%w` or `errors.Join` keeps the label. With none, the bare-type-name rule above applies to the error passed to `Fail` itself.
- **Bounded.** The value is a metric label, so it must be 1 to 64 ASCII letters, digits or underscores, not starting with a digit — the shape of a class name. Any other value (empty, a message with spaces, a dotted path) is ignored, as is a `FrugalErrorType` that panics, and the error is labeled by its type name instead. The shape check cannot bound how many distinct names you return: return a fixed set of class names, never text built from status codes, messages or IDs.
- **Provider names.** Prefer the names the official provider SDKs use (`RateLimitError`, `AuthenticationError`, `APITimeoutError`, Bedrock's `ThrottlingException`, …), so a raw-HTTP call is labeled like the same failure reported through a provider SDK.

### Finish reason (`frugal.finish_reason`)

The three usage-signal vocabularies (`frugal.FinishReasons`, `frugal.ServiceTiers`, `frugal.CacheTTLs` in `semconv.go`) are fixed vocabularies, and a test pins them. Report the reason with `WithFinishReason`, mapping the raw vendor value through the exported normalizer for its API. A recognized vendor value maps as below; an unrecognized non-empty value maps to `other`; an empty value maps to `""`, which omits the label. `WithFinishReason` itself coerces any value outside the vocabulary to `other`. For a streaming call, read the value from the event that ends the response.

| Value | `frugal.AnthropicFinishReason(stopReason)`: Anthropic / Vertex / Claude on Bedrock InvokeModel `stop_reason` (stream: `message_delta` `delta.stop_reason`) | `frugal.ChatFinishReason(finishReason)`: OpenAI Chat `choices[0].finish_reason` | `frugal.ResponsesFinishReason(status, incompleteReason)`: OpenAI Responses `status` + `incomplete_details.reason` | `frugal.ConverseFinishReason(stopReason)`: Bedrock Converse `stopReason` (stream: `messageStop.stopReason`) |
| --- | --- | --- | --- | --- |
| `stop` | `end_turn`, `stop_sequence` | `stop` | `completed` | `end_turn`, `stop_sequence` |
| `length` | `max_tokens` | `length` | `incomplete` + `max_output_tokens` | `max_tokens` |
| `context_window` | `model_context_window_exceeded` | — | — | `model_context_window_exceeded` |
| `tool_call` | `tool_use` | `tool_calls`, `function_call` | — (a completed response is `stop`) | `tool_use` |
| `refusal` | `refusal` | — | — | — |
| `content_filter` | — | `content_filter` | `incomplete` + `content_filter` | `guardrail_intervened`, `content_filtered` |
| `other` | `pause_turn`, anything else | anything else | `failed`, `cancelled`, other `incomplete` reasons | `malformed_model_output`, `malformed_tool_use`, anything else |

Responses `queued` / `in_progress` are not outcomes and map to `""`. Legacy Completions `choices[0].finish_reason` uses the Chat mapping.

`frugal.GeminiFinishReason(finishReason)` maps a Gemini `generateContent` `candidates[0].finishReason` (Vertex AI or the Gemini API; stream: the last chunk):

| Value | Gemini `finishReason` |
| --- | --- |
| `stop` | `STOP` (also a function-calling turn: Gemini reports `STOP` and the response parts are not inspected) |
| `length` | `MAX_TOKENS` |
| `content_filter` | `SAFETY`, `RECITATION`, `BLOCKLIST`, `PROHIBITED_CONTENT`, `SPII`, `MODEL_ARMOR`, `IMAGE_SAFETY`, `IMAGE_PROHIBITED_CONTENT`, `IMAGE_RECITATION` |
| `other` | `OTHER`, `MALFORMED_FUNCTION_CALL`, `LANGUAGE`, anything else |
| `""` (omitted) | `FINISH_REASON_UNSPECIFIED`, `""` |

```go
call.End(
    frugal.WithOutputTokens(resp.Usage.OutputTokens),
    frugal.WithFinishReason(frugal.AnthropicFinishReason(string(resp.StopReason))),
)
```

### Service tier (`frugal.service_tier`)

Report the tier with `WithServiceTier`, mapped through `frugal.OpenAIServiceTier(serviceTier)`, `frugal.AnthropicServiceTier(responseSpeed, requestSpeed, usageServiceTier)` or `frugal.VertexServiceTier(trafficType)`:

| Value | OpenAI response `service_tier` (Chat, Responses) | Anthropic / Claude on Vertex | Vertex AI `usageMetadata.trafficType` (Gemini) |
| --- | --- | --- | --- |
| `standard` | `default` | `usage.service_tier` `standard` | `ON_DEMAND` |
| `flex` | `flex` | — | `ON_DEMAND_FLEX` |
| `fast` | `priority`, `fast` | response `usage.speed` `fast`; else request `speed: "fast"` when the response has no `usage.speed`; else `usage.service_tier` `priority` | `ON_DEMAND_PRIORITY` |
| `ultrafast` | `ultrafast` | — | — |
| `batch` | — | `usage.service_tier` `batch` | — |
| `other` | `scale`, `auto`, anything else | any other `usage.service_tier` | `PROVISIONED_THROUGHPUT` (reserved capacity, not a price tier), anything else |

`TRAFFIC_TYPE_UNSPECIFIED` and `""` map to `""` (omitted).

A `CallInfo.Batched` call that reports no tier carries `batch`. Claude on Bedrock and Bedrock Converse report no service tier. The label rides the success path only: a failed call never carries it, even when `Fail` is passed `WithServiceTier`.

### Sentinel values for `frugal.caller_file` / `frugal.caller_function`

| Value | Meaning |
| --- | --- |
| `<external>` | No frame of your code was found, in `FRUGAL_REPO_ROOT` or in your main module. The first frame that is not yours, vendored ones included, is reported, with its own function name. |
| `<unknown>` | Could not resolve a caller frame, for example a goroutine whose whole body is the SDK call; see the goroutine note below. |
| `<overflow>` | Cardinality cap exceeded: `FRUGAL_MAX_CALL_SITES` for the caller attributes, `FRUGAL_MAX_MODELS` for the model attributes. See [Cardinality caps](#cardinality-caps). Exported as `frugal.Overflow`. |

`<unknown>` is also the `gen_ai.request.model` value when `CallInfo.Model` is empty. The one spelling means "the SDK could not determine this" everywhere. The shared sentinels are exported as `frugal.Unknown` and `frugal.Overflow`; `CallerFileUnknown`, `CallerOverflow` and `ModelUnknown` remain as aliases.

## Exporter selection

| Variable | Values | Effect |
| --- | --- | --- |
| `FRUGAL_METRICS_EXPORTER` | `otlp` (default), `console` | `console` prints metrics to stdout (health-wrapped like OTLP) and needs only `FRUGAL_PROJECT_ID`; the API key, endpoint and header variables are ignored. Trimmed, case-insensitive; any other value emits one warn-once `could not parse FRUGAL_METRICS_EXPORTER=<value>; using default otlp` and uses `otlp`. |

An empty `FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT` falls through to the default URL (the generic `OTEL_EXPORTER_OTLP_ENDPOINT` is never read); it never selects the console exporter.

## Temporality

Export temporality is pinned in code, not host-tunable: Counter, Histogram and ObservableCounter instruments are exported as OTLP **delta**, every other instrument kind as cumulative. `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE` is ignored, and every export carries the resource attribute `frugal.temporality="delta"`.

Delta delivery is best-effort: the exporter retries transient failures (throttling, gateway errors, network errors). An interval whose export still fails after those retries (for example a long outage), or fails with a non-retryable error such as a rejected token, is dropped, not carried into the next export. A retry after a lost response can occasionally deliver an interval twice. Each run of failed exports surfaces once as a `LevelError` debug diagnostic.

Each export carries only its own interval, so a process that exits without `Shutdown` (or `EnableAutoShutdown`) loses at most its last interval.

## Cardinality caps

Four caps keep label cardinality bounded. Each is first-come-first-served and none changes how your code runs.

| Cap | Variable | Default | Past the cap |
| --- | --- | --- | --- |
| Call sites | `FRUGAL_MAX_CALL_SITES` | `500` (`0` = off) | file and/or function become `<overflow>` |
| Models | `FRUGAL_MAX_MODELS` | `100` (`0` = off) | request and response model become `<overflow>` |
| Series per instrument | `FRUGAL_MAX_SERIES_PER_INSTRUMENT` | `50000` (`0` = unlimited) | OTel merges the excess into one `{otel.metric.overflow=true}` series |
| Components | `FRUGAL_COMPONENTS` | 10 (hard cap) | entries past the 10th are dropped |

The custom-label allowlist is bounded at 20 entries the same way (see [Custom labels](#custom-labels)). Integer variables accept **digits only**: a sign, an exponent (`1e6`), a separator (`50_000`) or trailing junk (`12abc`) is rejected, the default applies, and one warn-once `could not parse <NAME>=<value>; using default <N>` is emitted. `FRUGAL_MAX_CALL_SITES`, `FRUGAL_MAX_MODELS` and `FRUGAL_MAX_SERIES_PER_INSTRUMENT` accept `0`; `FRUGAL_METRIC_EXPORT_INTERVAL_MS` must be between `1` and `2147483647`.

### Call-site cap

Once `FRUGAL_MAX_CALL_SITES` distinct `(file, function)` pairs have been observed, new call sites overflow. Two shapes are possible:

| Attribution | Meaning |
| --- | --- |
| `(real/file.go, <overflow>)` | The file was already seen in the first N pairs; the new function inside that file is bucketed into `<overflow>` |
| `(<overflow>, <overflow>)` | Neither the file nor the function was seen before the cap was reached |

The cap is first-come-first-served: a site registered under the cap stays registered for the life of the process, and a site that overflowed stays overflowed. The first time the cap is hit per process, the library emits a single `frugal.gen_ai.internal_errors{stage=cardinality_cap_hit}` point plus one `warn` diagnostic, so you can see the transition in your dashboard. Setting `FRUGAL_MAX_CALL_SITES=0` disables the cap entirely.

### Model cap

`gen_ai.request.model` and `gen_ai.response.model` share one registry of at most `FRUGAL_MAX_MODELS` distinct strings (default `100`). The first models seen keep their real names; later ones are reported as `<overflow>` on both attributes. `<unknown>`, `<overflow>` and empty values pass through without using a slot. The first time the cap is crossed (by a request or by a response model) the library emits one `frugal.gen_ai.internal_errors{stage=model_cap_hit}` point, carrying the call's `frugal.custom_label` when it has one, plus one warn-once diagnostic:

```text
model cardinality cap hit; further distinct models are attributed to an overflow bucket. Raise FRUGAL_MAX_MODELS if this is unexpected.
```

`FRUGAL_MAX_MODELS=0` disables the cap.

### Series-per-instrument limit

OpenTelemetry Go applies its own limit of 2000 attribute sets per instrument and silently folds the rest into a single `{otel.metric.overflow=true}` series with every other label dropped. A busy service multiplies call sites, models, components and labels well past 2000, which would erase attribution. The SDK therefore raises the limit to `FRUGAL_MAX_SERIES_PER_INSTRUMENT` (default `50000`). **`0` means truly unlimited.** The limit is set once on the private `MeterProvider`, not per view.

If an export still contains an overflow series, the exporter wrapper reports it once per instrument: a debug `error` line (`OTel per-instrument cardinality limit exceeded on <instrument>: further attribute sets are merged into a single {otel.metric.overflow: true} series with every other label dropped. Raise FRUGAL_MAX_SERIES_PER_INSTRUMENT, or lower FRUGAL_MAX_CALL_SITES / FRUGAL_MAX_MODELS.`) and one `frugal.gen_ai.internal_errors{stage=otel_cardinality_overflow, frugal.instrument=<name>}` point carrying the project and customer ids. It is counted only after the point is actually recorded; if the counter does not exist yet it is retried on a later export.

### Components cap

`FRUGAL_COMPONENTS` is de-duplicated (order preserved) and **then** truncated to 10 entries, so repeated names do not consume the budget. Dropped components get no per-component series; the base project series still counts their calls. This warns once as `components_truncated`: `FRUGAL_COMPONENTS lists N entries; only the first 10 are honored and M are dropped (no per-component series for them).`

### Internal-error stages

`frugal.gen_ai.internal_errors` carries a `frugal.internal_error.stage` attribute describing where our own code failed.

| Stage | When it fires |
| --- | --- |
| `setup_failed` | Building the call handle threw (OTel init, caller resolution); the original call continued normally |
| `emission` | Emitting a success or error metric panicked |
| `probe` | Recording a probe point panicked; the call is dropped and the host never sees the failure. Carries `frugal.project_id`, `frugal.customer_id` (when configured) and `frugal.internal_error.type`; also logs `probe emission failed: <Type>` once per process |
| `cardinality_cap_hit` | `FRUGAL_MAX_CALL_SITES` was just reached (once per process) |
| `model_cap_hit` | `FRUGAL_MAX_MODELS` was just reached (once per process); carries `frugal.custom_label` when the call has one |
| `otel_cardinality_overflow` | An instrument exceeded `FRUGAL_MAX_SERIES_PER_INSTRUMENT` and OTel started merging series (once per instrument); labelled with `frugal.instrument` |
| `call_shape` | A prompt field could not be JSON-encoded (`frugal.internal_error.type` `UnencodablePrompt`), or deriving the call-shape values from the prompt fields panicked. The call still records its core metrics; only the prompt-derived values are affected. Also logs `call-shape label derivation failed: <Type> — …` once per process. See [Prompt statistics](#prompt-statistics) |
| `duplicate_detection` | The duplicate-detection path (signature check, Bloom filter) failed, including a filter allocation failure that latches detection off. Also logs `duplicate detection failed: <Type> — …` once per process |

## Probes

A probe is a custom metric you add to your code: a counter or histogram named `frugal.probe.<name>` with bounded labels, the call site, a required identifier (`HypothesisID`) and an expiry. `Probe` creates counter and histogram probes (`Count`, `CountN`, `Observe`); `RepeatRatioProbe` counts how often the same key repeats (`Record`, `RecordString`). Content never leaves the process.

```go
var cacheProbe = frugal.Probe(frugal.ProbeOptions{
	Name:         "rank_items_cache_would_hit",
	HypothesisID: "hyp_0123456789",
	Expires:      "2027-01-31",
	Labels:       map[string][]string{"outcome": {"hit", "miss"}},
	SampleRate:   1,
})

cacheProbe.Count(map[string]string{"outcome": "hit"})         // counter +1
cacheProbe.CountN(map[string]string{"outcome": "hit"}, 3)     // counter +3 (any finite, non-negative float)

var latencyProbe = frugal.Probe(frugal.ProbeOptions{
	Name:         "rank_items_miss_latency_ms",
	HypothesisID: "hyp_0123456789",
	Expires:      "2027-01-31",
	Labels:       map[string][]string{"outcome": {"hit", "miss"}},
})

latencyProbe.Observe(1234, map[string]string{"outcome": "miss"}) // histogram sample, its own name

var repeatProbe = frugal.RepeatRatioProbe(frugal.RepeatRatioProbeOptions{
	Name:          "rank_items_prompt_repeat",
	HypothesisID:  "hyp_0123456789",
	Expires:       "2027-01-31",
	WindowSeconds: 86400,
	MaxKeys:       50_000,
})

repeatProbe.RecordString(prompt) // hashed in-process; counts outcome=hit|miss
repeatProbe.Record(promptBytes)  // the same, from bytes
```

| Name | Kind | Emitted by | Attributes |
| --- | --- | --- | --- |
| `frugal.probe.<name>` | counter (`{event}`, float64) | `Count`, `CountN`, and every `RepeatRatioProbe` `Record` | `frugal.hypothesis_id`, `frugal.caller_file`, `frugal.caller_function`, `frugal.project_id`, `frugal.customer_id` (when configured), `frugal.sample_rate` (sampled probes only), `frugal.probe.<label>` per declared label |
| `frugal.probe.<name>` | histogram (OTel default buckets) | `Observe` | the same set |

`CountN` takes any finite, non-negative number and `Observe` any finite number; other values drop the call.

As on every other metric here, `frugal.project_id` and `frugal.customer_id` are point attributes (the resource carries them too). `<name>` matches `^[a-z0-9_]{1,60}$`. A probe name has one instrument kind per process: the first call that records (`Count`/`CountN`/`Record` for a counter, `Observe` for a histogram) claims it (a dropped or sampled-out call claims nothing), and every later call of the other kind under that name records nothing, with a warn-once debug message. A histogram from `Observe` uses OTel's default bucket boundaries.

- **HypothesisID.** Required; it matches `^hyp_[0-9a-f]{10}$` and is sent on every point as `frugal.hypothesis_id`.
- **Declared values only.** `Labels` maps each label key (`^[a-z][a-z0-9_]{0,39}$`, at most 8) to a non-empty list of allowed values (at most 50, each non-empty and at most 64 UTF-16 code units). A call may use only declared keys and declared values. A call with any other key or value records nothing (the whole call is dropped, never partially recorded) and emits a warn-once debug message; the rejected value is never exported or logged, and the undeclared-key warning does not name the key. A call may leave out a declared label key; that call's series then has no `frugal.probe.<key>` label. This bounds label cardinality by construction. `RepeatRatioProbe` declares one label, `outcome` (`hit` | `miss`), itself.
- **Expiry.** `Expires` is a required ISO date (`YYYY-MM-DD`), at most 366 days after today (the UTC date when the probe is created); a later date gives a no-op probe with a warn-once debug message. The probe records through the end of that UTC day; every later call is a no-op with a warn-once debug message. The date is checked on every call, so a long-running process stops recording when it crosses it.
- **Sampling.** `SampleRate` in `(0, 1]` records a call with that probability; the zero value means unset and records every call (a negative, NaN or greater-than-1 rate is invalid and gives a no-op probe). A sampled-out call records nothing. Sampling thins only the metric points: it never decides whether a paid call of yours runs, so gate that call in your own code and count only what it ran. Points are not scaled; a sampled probe (`SampleRate < 1`) puts the reserved label `frugal.sample_rate` on every point, so a reader divides totals by it to estimate the unsampled count. The label is the rate as a string: plain decimal down to `1e-6` (`"0.1"`, `"0.00001"`), then exponent form with no `+` sign and no leading zeros in the exponent (`"1e-7"`, `"1.5e-7"`). An unsampled probe omits the label. The label sits outside the `frugal.probe.*` namespace, so it never collides with a declared label. Ratio thresholds such as hit / (hit + miss) need no scaling while every point of the name shares one rate; when rates differ (say across deploys), divide each rate group's counts by its rate (an absent label is rate 1) before combining them.
- **No per-component series.** Probe points are not duplicated per `FRUGAL_COMPONENTS` entry and never carry `frugal.component`.
- **Call-site budget.** Probe sites are resolved like any other call site but are neither counted against nor registered in `FRUGAL_MAX_CALL_SITES`, so adding probes never pushes AI calls into `<overflow>`.
- **Repeat ratio.** `RepeatRatioProbe` hashes the key material with SHA-256 in-process (keeping the first 16 bytes of the digest) and counts `frugal.probe.outcome=hit|miss` on the counter `frugal.probe.<name>`. A key seen again within `WindowSeconds` of its last sighting is a hit; every sighting refreshes the key. The hash set is held in memory only, bounded by `MaxKeys` (oldest evicted first, expired entries evicted too), and the key material is never exported or logged. Sampling thins the counted points only; the hash set always updates. After expiry `Record` is a no-op and leaves the set alone.
- **Per-process window.** The key set lives in the handle, in one process. A repeat seen by a different process or pod is a miss there, so the hit rate understates cross-process repetition; a handle made per request counts every call as a miss. Create a probe once, as a package-level variable.
- **Never panics.** Invalid options (bad name, hypothesis id, expiry or one past the 366-day horizon, `SampleRate`, labels, `WindowSeconds`, `MaxKeys`) return a no-op probe with a warn-once debug message. Every method is guarded, so no failure reaches the host; an emission failure counts on `frugal.gen_ai.internal_errors{stage=probe}`. A nil handle is a no-op, and probes are also no-ops when the SDK is unconfigured or disabled.
## Go caller attribution

Attribution is resolved by walking the current goroutine's stack with `runtime.Callers` + `runtime.CallersFrames` and returning the first frame of your code that is neither SDK-internal nor block-listed: a frame inside `FRUGAL_REPO_ROOT`, or a frame of your main module whose file is not under that root (see the untrimmed-build note below). Other frames outside the repo root (the standard library, dependencies) do not end the walk, and neither do vendored dependency frames under a `vendor/` directory inside it, so an SDK call made inside a hook a library calls back into — an `http.RoundTripper`, middleware, a library callback — is attributed to your code further out rather than to `net/http` or the library. Only when the walk finds no frame of yours does it report the first frame it passed that is not yours (including vendored ones): `<external>` for the file, that frame's function for `frugal.caller_function`. The walk looks at most 32 frames above the SDK entry; a call site further out than that falls back the same way. The call-site cap (`FRUGAL_MAX_CALL_SITES`) counts only the site finally reported, never a frame the walk passed. Inlined calls are expanded back into their own frames, so an inlined call site is attributed to itself rather than to whatever the compiler folded it into.

**`frugal.caller_function` format.** The runtime symbol verbatim, minus the building module's import path. A function `github.com/acme/app/handlers.Serve` in module `github.com/acme/app` is reported as `handlers.Serve`; a method is `handlers.(*Server).Serve`; a closure keeps its runtime suffix, `handlers.Serve.func1`. Symbols from outside the main module — including package `main`'s own `main.main` — pass through unchanged. The value is stable across machines and unique within a project, which is what "function within project" has to mean for the platform to join on it.

**`-trimpath` builds.** A `-trimpath` build records main-module source files as `<module path>/<file>` rather than as absolute paths. The SDK strips the repo root first and, failing that, strips the main module's import path (read once from `runtime/debug.ReadBuildInfo`), so both build modes yield the same repo-relative string when `go.mod` is at the repository root and `FRUGAL_REPO_ROOT` is that root (the default if the untrimmed binary starts there). For a module nested in a monorepo, the `-trimpath` value is module-relative. Measured: a `-trimpath` binary whose module is `example.com/app` and whose call site is at the module root reports `frugal.caller_file = "main.go"` — byte-identical to the same source built without `-trimpath` and run with `FRUGAL_REPO_ROOT` pointing at the source tree, and identical across repeated builds. `testdata/trimpath-app` plus `TestTrimpathCallerFileIsStable` hold that contract.

Three consequences worth knowing:

- Under `-trimpath`, files from **dependency** modules are recorded as `<module path>@<version>/<file>`, which matches neither strip prefix. The walk passes those frames on its way to your code; a call from a published library with none of your code above it on the stack reports `<external>` — correct, since that code is not in your repo.
- `FRUGAL_REPO_ROOT` remains the explicit override, and it is what gives an untrimmed build repo-relative paths. It is resolved through `filepath.EvalSymlinks`, so a macOS `/var/...` root matches the runtime's `/private/var/...` paths.
- An untrimmed build run outside its source tree (built in one Docker stage, run from another directory, `FRUGAL_REPO_ROOT` unset) matches neither strip prefix. A call from a function in your main module still reports its file relative to the module root, as a `-trimpath` build does (for example `pkg/workflows/explain/openai.go`), not `<external>`. For paths relative to the repository rather than the module (a module nested in a monorepo), set `FRUGAL_REPO_ROOT` to the build stage's source root. `TestUntrimmedBuildOutsideRepoRootIsModuleRelative` holds this contract.

**Goroutine truncation.** `runtime.Callers` only sees the current goroutine's stack. If the SDK call is the entire body of a freshly spawned goroutine —

```go
go func() { frugal.TrackAICall(info, doWork) }()
```

— there is no caller frame above it and the walk exhausts to `<unknown>` for both attributes. When your own function spawns the goroutine and calls the SDK from inside a named function, attribution lands on that function as expected.

**Block list.** `FRUGAL_PATH_BLOCK_LIST` entries are repo-relative prefixes (leading and trailing slashes trimmed) matched against the relativized file, so a helper package between your business code and the provider client can be skipped. A main-module frame outside the repo root is matched by its module-relative file, the same value a `-trimpath` build reports. Any other frame outside the repo root is never block-listed — the walk already passes it.

## Provider coverage

There are no wrappers to install and no per-provider integration: any provider is instrumentable, because you describe the call yourself. `CallInfo.Provider` accepts either OTel spelling and is dual-emitted.

| `CallInfo.Provider` (either accepted) | `gen_ai.system` | `gen_ai.provider.name` | Constant |
| --- | --- | --- | --- |
| `openai` | `openai` | `openai` | `frugal.ProviderOpenAI` |
| `anthropic` | `anthropic` | `anthropic` | `frugal.ProviderAnthropic` |
| `aws.bedrock` | `aws.bedrock` | `aws.bedrock` | `frugal.ProviderAWSBedrock` |
| `vertex_ai` or `gcp.vertex_ai` | `vertex_ai` | `gcp.vertex_ai` | `frugal.ProviderVertexAI` / `frugal.ProviderGCPVertexAI` |
| `az.ai.openai` or `azure.ai.openai` | `az.ai.openai` | `azure.ai.openai` | `frugal.ProviderAzureOpenAI` / `frugal.ProviderAzureAIOpenAI` |
| `cohere` | `cohere` | `cohere` | `frugal.ProviderCohere` |
| `mistral_ai` | `mistral_ai` | `mistral_ai` | `frugal.ProviderMistralAI` |
| `deepseek` | `deepseek` | `deepseek` | `frugal.ProviderDeepSeek` |
| `groq` | `groq` | `groq` | `frugal.ProviderGroq` |
| `perplexity` | `perplexity` | `perplexity` | `frugal.ProviderPerplexity` |
| `x_ai` | `x_ai` | `x_ai` | `frugal.ProviderXAI` |
| `ibm.watsonx.ai` | `ibm.watsonx.ai` | `ibm.watsonx.ai` | `frugal.ProviderIBMWatsonxAI` |
| `gcp.gemini` | `gcp.gemini` | `gcp.gemini` | `frugal.ProviderGCPGemini` |
| unset, or `custom` | `custom` | `custom` | `frugal.ProviderCustom` |

The registry is exported as `frugal.Providers` (treat it as read-only). Lookup accepts either column, so annotating with the legacy or the current spelling produces identical output.

**Anything else.** A value not in the registry is coerced to `custom` on both labels with one bounded warning. To keep it verbatim, list it in `FRUGAL_CUSTOM_PROVIDERS`:

```bash
export FRUGAL_CUSTOM_PROVIDERS="together_ai,fireworks"
```

Registered names pass through unchanged on **both** `gen_ai.system` and `gen_ai.provider.name`. The list is de-duplicated with first-seen order preserved and capped at 10; over the cap, the extras are dropped and coerced to `custom`, with a one-time `custom_providers_truncated` warning.

Because instrumentation is manual, provider-side details are yours to supply: Bedrock cross-region inference-profile prefixes stay verbatim in `gen_ai.request.model` if you pass them that way, and reasoning tokens reach `frugal.gen_ai.reasoning_tokens` only if you call `WithReasoningTokens`. Likewise the finish reason, service tier and cache-write TTL split appear only when you report them with `WithFinishReason`, `WithServiceTier` and `WithCacheWriteTokensByTTL`.
