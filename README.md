# Frugal SDK for Go

Instrument your AI API calls and get per-call-site metrics — token usage, latency, call counts — exported via OpenTelemetry to any collector.

This is the Go sibling of the Frugal Node and Python SDKs. It emits the same metrics under the same names and attributes, with one deliberate difference: **it is manual-instrumentation only.** It does not wrap provider clients and it takes no dependency on any provider SDK, so adding it to a service cannot change how that service talks to OpenAI, Anthropic, Bedrock, or anything else.

> This repository is a published mirror of the SDK and does not accept issues or pull requests; for help, contact Frugal support via [frugal.co](https://frugal.co).

## Install

```bash
go get github.com/frugalco/frugal-sdk-go
```

Requires Go 1.26 or newer. The only dependencies are `go.opentelemetry.io/otel/*`.

## Quick start

```go
package main

import (
    "context"

    frugal "github.com/frugalco/frugal-sdk-go"
)

func main() {
    ctx := context.Background()
    // Metrics leave the process on a periodic reader. Go has no atexit hook,
    // so this line is what ships the final batch.
    defer frugal.Shutdown(ctx)

    askTheModel(ctx)
}

func askTheModel(ctx context.Context) {
    call := frugal.StartAICall(frugal.CallInfo{
        Provider:  frugal.ProviderOpenAI,
        Operation: frugal.OpChat,
        Model:     "gpt-4o-mini",
        MaxTokens: 1024,
    })

    resp, err := chatCompletion(ctx) // your provider client, untouched
    if err != nil {
        call.Fail(err)
        return
    }

    call.End(
        frugal.WithResponseModel(resp.Model),
        frugal.WithInputTokens(resp.InputTokens),
        frugal.WithOutputTokens(resp.OutputTokens),
    )
}
```

Set two environment variables and you are done:

```bash
export FRUGAL_API_KEY="..."          # issued by Frugal
export FRUGAL_PROJECT_ID="my-service"
```

No `init()` call, no configuration object. If those variables are unset the SDK disables itself: `StartAICall` still returns a usable handle, every method on it does nothing, and your code runs exactly as it did before.

> `defer frugal.Shutdown(ctx)` at the top of `main` is the pattern to internalize. Everything else in this SDK degrades quietly; a missing shutdown is the one mistake that silently costs you your last minute of data.

## Configuration

Environment variables only. Configuration is read from the environment once per process, the first time the SDK needs it, and kept until the process exits. A change to any `FRUGAL_*` variable, `FRUGAL_DISABLED` included, takes effect on the next restart. If the required variables are missing at that point, the SDK stays a no-op until the process restarts and logs one warning.

### Required

Console mode (`FRUGAL_METRICS_EXPORTER=console`) needs only `FRUGAL_PROJECT_ID`; every other mode needs both.

| Var | Value |
| --- | --- |
| `FRUGAL_API_KEY` | Per-customer bearer token issued by Frugal; builds the export `Authorization` header. (Or supply the bearer yourself via `FRUGAL_OTEL_EXPORTER_OTLP_HEADERS`.) |
| `FRUGAL_PROJECT_ID` | The Frugal project this deployment belongs to. Stats are attributed per project, so the same repo deployed across microservices does not collide. |

### Optional

| Var | Purpose |
| --- | --- |
| `FRUGAL_CUSTOMER_ID` | Customer ID issued by Frugal. When unset, the tenant label (injected server-side by VMAuth from the bearer token) identifies the customer and `frugal.customer_id` is omitted. |
| `FRUGAL_REPO_ROOT` | Absolute path to the source root; the strip prefix for `frugal.caller_file`. Defaults to the process working directory. |
| `FRUGAL_COMPONENTS` | Comma-separated logical components (e.g. `ai-handler,reco`). When set, each AI-call metric is ALSO emitted once per component (tagged `frugal.component`) on top of the base project series; [probe](#probes) metrics are not. De-duplicated, then capped at 10. |
| `FRUGAL_CUSTOM_LABEL` | Comma-separated allowlist for `CallInfo.CustomLabel` (first 20 entries; a hard cap). A value outside it is reported as `other`. |
| `FRUGAL_CUSTOM_PROVIDERS` | Comma-separated allowlist of provider names beyond the built-in registry (e.g. `together_ai,fireworks`). They pass through verbatim on both provider labels instead of being coerced to `custom`. Capped at 10. |
| `FRUGAL_PATH_BLOCK_LIST` | Comma-separated repo-relative paths to skip when attributing the caller. |
| `FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT` | Frugal-specific OTLP collector URL, used verbatim. Defaults to `https://metrics.frugal.co/opentelemetry/v1/metrics`; an empty value is treated as unset. Ignored when `FRUGAL_METRICS_EXPORTER=console`. |
| `FRUGAL_METRICS_EXPORTER` | `otlp` (default) or `console`. `console` prints metrics to stdout on the export interval instead of shipping them; console mode needs only `FRUGAL_PROJECT_ID`; the API key, endpoint and header variables are ignored. Trimmed and case-insensitive; any other value warns once and uses `otlp`. |
| `FRUGAL_OTEL_EXPORTER_OTLP_HEADERS` | Export auth headers (`k1=v1,k2=v2`; values are percent-decoded, a value that fails to decode is kept as-is). Overrides the header built from `FRUGAL_API_KEY`, which is trimmed of surrounding whitespace and otherwise used verbatim (never decoded). A blank value is treated as unset; a non-blank value that parses to no `k=v` pair counts as missing auth. |
| `FRUGAL_METRIC_EXPORT_INTERVAL_MS` | Export cadence in milliseconds. Default `60000`; digits only, `1` to `2147483647` (anything else warns once and uses the default). |
| `FRUGAL_MAX_CALL_SITES` | Cardinality cap — max distinct `(caller_file, caller_function)` pairs to attribute before overflow. Default `500`, set to `0` to disable. |
| `FRUGAL_MAX_MODELS` | Cardinality cap — max distinct model strings (request and response combined) before `<overflow>`. Default `100`, set to `0` to disable. |
| `FRUGAL_MAX_SERIES_PER_INSTRUMENT` | Per-instrument OpenTelemetry series limit. Default `50000`; `0` means unlimited. OTel Go's own default is 2000, which a busy service would exceed. |
| `FRUGAL_METRICS_PROJECT_ID` / `FRUGAL_METRICS_API_KEY` | Namespaced overrides that take precedence over the bare names. Use them when the host application already owns `FRUGAL_PROJECT_ID` / `FRUGAL_API_KEY` for its own configuration. An empty override falls through rather than blanking the value. |
| `FRUGAL_DISABLED` | Kill switch. Set to `1` (or `true` / `yes` / `on`) and restart the process to turn the SDK off without a code change or a new release. |
| `FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE` | Share of `(call site, minute)` buckets whose successful calls feed the sampled [prompt statistics](docs/metrics-reference.md#prompt-statistics). Default `0.1`, within `[0, 1]`. |
| `FRUGAL_DUPLICATE_REQUEST_DETECTION` | Duplicate-request detection, **on by default**; `false` / `0` / `no` / `off` turns it off. |
| `FRUGAL_DUPLICATE_WINDOW_SECONDS` / `FRUGAL_DUPLICATE_CAPACITY` / `FRUGAL_DUPLICATE_FP_RATE` / `FRUGAL_DUPLICATE_GENERATIONS` | Duplicate filter tuning: window `3600` s (max `86400`), capacity `10000` (max `1000000`), false-positive rate `0.01` (clamped to `[1e-6, 0.5]`), generations `2` (max `16`). |

Endpoint and authentication come only from `FRUGAL_`-prefixed variables, so the SDK never crosses wires with the host's own OTel pipeline: the generic `OTEL_EXPORTER_OTLP_ENDPOINT` and `OTEL_EXPORTER_OTLP_HEADERS` are never read. TLS, compression and timeout stay host-tunable through the standard `OTEL_EXPORTER_OTLP_*` variables, which the OpenTelemetry exporter reads itself.

Export temporality is pinned by the SDK: Counter, Histogram and ObservableCounter instruments are exported as OTLP **delta**, everything else as cumulative. `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE` is ignored, and every export carries the resource attribute `frugal.temporality="delta"`.

**Querying:** use `sum_over_time` / `rate_over_sum`, not `increase` / `rate`, and select `frugal.temporality="delta"`.

Delta delivery is best-effort: the exporter retries transient failures (throttling, gateway errors, network errors). An interval whose export still fails after those retries (for example a long outage), or fails with a non-retryable error such as a rejected token, is dropped, not carried into the next export. A retry after a lost response can occasionally deliver an interval twice. Each run of failed exports surfaces once as a `LevelError` debug diagnostic.

Integer variables are digits only (`+5`, `1e6`, `50_000` and `12abc` fall back to the default with one warning), except the `FRUGAL_DUPLICATE_*` integers, which follow the Python SDK's grammar. See [Cardinality caps](docs/quickstart.md#cardinality-caps).

## Instrumenting a call

Two shapes, same metrics. Pick whichever fits the call site.

**Handle form** — start before the call, finish on exactly one path:

```go
call := frugal.StartAICall(frugal.CallInfo{
    Provider:             frugal.ProviderAnthropic,
    Operation:            frugal.OpChat,
    Model:                "claude-sonnet-4",
    MaxTokens:            4096,
    StructuredOutputMode: frugal.StructuredOutputTools,
})

resp, err := client.Messages(ctx, req)
if err != nil {
    call.Fail(err)
    return err
}

call.End(
    frugal.WithResponseModel(resp.Model),
    frugal.WithInputTokens(resp.Usage.InputTokens),
    frugal.WithOutputTokens(resp.Usage.OutputTokens),
    frugal.WithCacheReadTokens(resp.Usage.CacheReadInputTokens),
    frugal.WithCacheWriteTokens(resp.Usage.CacheCreationInputTokens),
)
```

**Wrapper form** — `TrackAICall` finishes the call for you and passes your value and error straight through:

```go
answer, err := frugal.TrackAICall(
    frugal.CallInfo{Provider: frugal.ProviderOpenAI, Model: "gpt-4o-mini", MaxTokens: 512},
    func(report func(...frugal.UsageOption)) (string, error) {
        resp, err := chatCompletion(ctx)
        if err != nil {
            return "", err
        }
        report(
            frugal.WithInputTokens(resp.InputTokens),
            frugal.WithOutputTokens(resp.OutputTokens),
        )
        return resp.Text, nil
    },
)
```

`CallInfo` fields, all optional: `Provider` (default `custom`), `Operation` (default `chat`), `Model` (default `<unknown>`), `MaxTokens` (enables the output-cap-utilization histogram; on `invoke_agent`, also needs `WithAgentTurns`), `StructuredOutputMode` (labels `output_cap_utilization`, default `none`; labels `frugal.gen_ai.calls` when you set it or pass a prompt field, and wins over the derived mode), `CustomLabel`, `Batched`, `MessageCount` (wins over the length of `Messages`), the prompt fields `Messages`, `SystemPrompt`, `Tools` and `ResponseFormat`, and `PreviousResponseID` (a stateful Responses call's handle, part of the duplicate signature; `Messages` must still be a list) (see [Prompt statistics](docs/metrics-reference.md#prompt-statistics)).

Usage options: `WithInputTokens`, `WithOutputTokens`, `WithCacheReadTokens`, `WithCacheWriteTokens`, `WithCacheWriteTokensByTTL`, `WithReasoningTokens` (also Anthropic thinking tokens), `WithFinishReason`, `WithServiceTier`, `WithResponseModel`, `WithAgentTurns`. Map raw vendor stop reasons and tiers with `AnthropicFinishReason`, `ChatFinishReason`, `ResponsesFinishReason`, `ConverseFinishReason`, `GeminiFinishReason`, `OpenAIServiceTier`, `AnthropicServiceTier` and `VertexServiceTier`. **Applying an option is what marks a field as reported** — a field you never report emits no point at all, while `WithOutputTokens(0)` emits a genuine zero. You can report incrementally with `call.SetUsage(...)`; reports merge per field, last write wins.

**Input tokens follow the provider label, not the wire format.** The Frugal platform reads `WithInputTokens` by the call's `Provider`: for the OpenAI family (`openai`, `az.ai.openai`, `azure.ai.openai`) input is **cache-inclusive** (it includes cached tokens, like OpenAI's `prompt_tokens`); for every other provider it is **cache-exclusive** (like Anthropic's `input_tokens`). Normalize to the convention of the label you emit, whatever the response reports, and always report the cached part with `WithCacheReadTokens`. Vertex AI Gemini (`promptTokenCount`) and Vertex OpenAI-compatible endpoints (`prompt_tokens`) include their cached tokens but are labeled `gcp.vertex_ai`, so subtract the cache:

```go
usage := resp.UsageMetadata // Gemini generateContent
prompt, cached := int64(usage.PromptTokenCount), int64(usage.CachedContentTokenCount)
call.End(
    frugal.WithInputTokens(max(0, prompt-cached)), // gcp.vertex_ai: cache-exclusive
    frugal.WithCacheReadTokens(cached),
)
```

Getting this backwards makes input read near zero (an inclusive-label call reporting the uncached remainder) or double-counts the cache. See [Input-token convention](docs/metrics-reference.md#input-token-convention).

`End` and `Fail` finalize exactly once and are idempotent, so a `defer call.End()` alongside an explicit `call.Fail(err)` cannot double-count. `Fail(err)` records no token usage; to record what a failed call was billed for, pass usage to `Fail` itself: `call.Fail(err, frugal.WithInputTokens(in), frugal.WithOutputTokens(out))`. When they report at least one token field, the options merge over earlier `SetUsage` reports and are emitted with `frugal.error.type` (turns and output-cap utilization are never recorded on failure). `TrackAICall` finishes a failed call with a bare `Fail`, so it records no usage on failure; use `StartAICall` when you need it. `frugal.error.type` is the bare Go type name of the error, unless an error in its chain implements `frugal.ErrorTyper` (`FrugalErrorType() string`), whose value is used instead, so a raw-HTTP caller can report provider-style names such as `RateLimitError` without wrapper types leaking into the label (see [`frugal.error.type`](docs/metrics-reference.md#error-type-frugalerrortype)). A panic inside a `TrackAICall` function is recorded as a failure and then **re-panicked** — instrumentation observes your control flow, it never changes it.

**Agent invocations.** Set `Operation: frugal.OpInvokeAgent` and report the number of model turns with `WithAgentTurns`. It is recorded only on success, for a positive count:

```go
call := frugal.StartAICall(frugal.CallInfo{
    Provider:  frugal.ProviderAnthropic,
    Operation: frugal.OpInvokeAgent,
    Model:     "claude-sonnet-4",
})
result, turns, err := runAgent(ctx, task) // your agent loop
if err != nil {
    call.Fail(err)
    return err
}
call.End(frugal.WithAgentTurns(int64(turns)))
```

Report turns only by default. Add token options to an agent call only when the inner model calls are **not** also tracked with `StartAICall` / `TrackAICall`; otherwise every token is counted twice.

**Custom labels.** `CallInfo.CustomLabel` tags every metric of the call except the `frugal.gen_ai.internal_errors` setup_failed / emission points with `frugal.custom_label`. The vocabulary is the `FRUGAL_CUSTOM_LABEL` allowlist (first 20 entries); anything else is reported as `other`.

```bash
export FRUGAL_CUSTOM_LABEL="search,recommendations,support"
```

```go
call := frugal.StartAICall(frugal.CallInfo{Provider: frugal.ProviderOpenAI, Model: "gpt-4o-mini", CustomLabel: "search"})
```

**Batched and call shape.** `Batched: true` sets `frugal.batched="true"` on every metric of the call except the `frugal.gen_ai.internal_errors` points; a successful batched call with no `WithServiceTier` carries `frugal.service_tier="batch"` on `frugal.gen_ai.calls`. `MessageCount` (the number of messages in the request) records `frugal.gen_ai.history_depth` and the `frugal.history_bucket` label; `0` means not reported, and the length of `Messages` is used instead when you pass it.

**Prompt statistics.** Pass the request content (`Messages`, `SystemPrompt`, `Tools`, `ResponseFormat`, each exactly as sent: a `[]frugal.Message`, a provider Go SDK type, or any JSON-encodable value) and the SDK emits the same prompt statistics as the Node and Python SDKs:

```go
call := frugal.StartAICall(frugal.CallInfo{
    Provider:       frugal.ProviderOpenAI,
    Model:          "gpt-4o-mini",
    Messages:       messages,
    SystemPrompt:   "You are a terse assistant.",
    ResponseFormat: map[string]any{"type": "json_object"},
})
```

- The history depth and bucket, the derived `frugal.structured_output_mode`, and `frugal.gen_ai.duplicate_requests` are recorded on every call (success and error). The few-shot, noise, structured-output-hint and cache-prefix statistics run on successful calls of a sampled share of `(call site, minute)` buckets (`FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE`, default `0.1`).
- A positive `MessageCount` and a non-empty `StructuredOutputMode` win over the derived values; `MaxTokens` alone adds no derived label.
- `StartAICall` snapshots the fields once, when it runs, so later changes to your slices cannot race the SDK.
- Duplicate detection is on by default; `FRUGAL_DUPLICATE_REQUEST_DETECTION=false` turns it off.
- Encoding the fields costs time linear in the request size on every call that passes them. An unsampled call keeps only a bounded signature; a sampled call keeps its snapshot until `End` or `Fail`.
- Request content, hashes and signatures never leave the process.

See [docs/metrics-reference.md](docs/metrics-reference.md#prompt-statistics) for the rules.

## What gets captured

| Name | Kind | Description | Additional attributes |
| --- | --- | --- | --- |
| `gen_ai.client.operation.duration` | histogram | End-to-end call latency, in seconds | — |
| `gen_ai.client.token.usage` | histogram | Prompt and completion tokens | `gen_ai.token.type`, `frugal.history_bucket` |
| `frugal.gen_ai.calls` | counter | Every call, success or error | `frugal.history_bucket`, `frugal.structured_output_mode` (when declared or a prompt field is passed), `frugal.finish_reason` and `frugal.service_tier` (success, when reported, or `batch` for a `Batched` call that reports none) |
| `frugal.gen_ai.cache_read_tokens` | histogram | Tokens served from the provider's prompt cache | — |
| `frugal.gen_ai.cache_write_tokens` | histogram | Tokens written to the provider's prompt cache | — |
| `frugal.gen_ai.cache_write_tokens_by_ttl` | counter | Prompt cache-write tokens split by cache TTL | `frugal.cache_ttl` (`5m` \| `1h` \| `30m` \| `12h` \| `unknown`) |
| `frugal.gen_ai.reasoning_tokens` | histogram | OpenAI reasoning tokens, Anthropic thinking tokens | — |
| `frugal.gen_ai.errors` | counter | Failed calls | `frugal.error.type` |
| `frugal.gen_ai.internal_errors` | counter | The SDK's own failures | `frugal.internal_error.stage`, `frugal.internal_error.type`, `frugal.instrument` |
| `frugal.gen_ai.output_cap_utilization` | histogram | `outputTokens / MaxTokens`, clamped to 1; for `invoke_agent`, the per-response mean `outputTokens / (MaxTokens × turns)`, and no point without a valid turn count | `frugal.structured_output_mode` |
| `frugal.gen_ai.agent.turns` | histogram | Model turns in a successful `invoke_agent` call | — |
| `frugal.gen_ai.history_depth` | histogram | Messages in the request (`MessageCount`, else the length of `Messages`) | — |
| `frugal.gen_ai.few_shot_count` | histogram | Sampled: `(user, assistant)` example pairs before the final user message | — |
| `frugal.gen_ai.few_shot_tokens` | histogram | Sampled: approximate token size of those examples | — |
| `frugal.gen_ai.noise_ratio` | histogram | Sampled: share of HTML, base64 and whitespace-run characters in the prompt text | — |
| `frugal.gen_ai.structured_output_hint` | counter | Sampled: prompts asking for JSON in prose without `Tools` or `ResponseFormat` | — |
| `frugal.gen_ai.cache_prefix_stable` | counter | Sampled: whether each request block matches the previous sampled call at the same call site | `frugal.block`, `frugal.stable` |
| `frugal.gen_ai.duplicate_requests` | counter | Every call with `Messages`, success or error: first-seen or repeated request | `frugal.dup_state` |

Every point carries: `frugal.project_id` (and `frugal.customer_id` when set), `frugal.caller_file` + `frugal.caller_function`, the dual-emitted `gen_ai.system` + `gen_ai.provider.name` pair, `gen_ai.request.model` (and `gen_ai.response.model` when reported), `gen_ai.operation.name`, `frugal.batched` (`false` unless you set `CallInfo.Batched`), and `frugal.custom_label` when set. Probe points are the exception: they carry only the attributes listed under [Probes](#probes).

Metrics are aggregated per export interval, not sent per call, so network overhead is flat regardless of call volume. See [docs/metrics-reference.md](docs/metrics-reference.md) for the full attribute and sentinel vocabulary.

**Not emitted.** The provider client and batch-API wrappers of the Node and Python SDKs: this SDK wraps no client, so pass the prompt fields and set `Batched` yourself. The `internal_errors` stages include `model_cap_hit`, `otel_cardinality_overflow`, `call_shape` (a prompt field could not be encoded) and `duplicate_detection`.

## Supported providers

Constants are provided for autocomplete, but `CallInfo.Provider` is a plain `string` and either OTel spelling is accepted:

`frugal.ProviderOpenAI`, `ProviderAnthropic`, `ProviderAWSBedrock`, `ProviderVertexAI` / `ProviderGCPVertexAI`, `ProviderAzureOpenAI` / `ProviderAzureAIOpenAI`, `ProviderCohere`, `ProviderMistralAI`, `ProviderDeepSeek`, `ProviderGroq`, `ProviderPerplexity`, `ProviderXAI`, `ProviderIBMWatsonxAI`, `ProviderGCPGemini`, `ProviderCustom`.

A value outside the registry is coerced to `custom` on both labels — so a typo never reaches your dashboards as a new provider — and surfaced once through the debug callback. To keep a legitimate provider that is not in the registry, register it via `FRUGAL_CUSTOM_PROVIDERS` and it passes through verbatim.

Operations: `OpChat` (the default), `OpTextCompletion`, `OpEmbeddings`, `OpGenerateContent`, `OpExecuteTool`, `OpCreateAgent`, `OpInvokeAgent`, `OpOther`. An unrecognized operation is coerced to `other`, never to `chat`, so a typo cannot inflate the real chat series.

## Caller attribution

Every metric point is tagged with the file and function that made the call, resolved by walking the current goroutine's stack past all SDK frames. Files are reported relative to `FRUGAL_REPO_ROOT` (defaulting to the working directory), so they join against source control.

If your AI calls go through an internal helper, block it out so attribution lands on the business code that actually issued the call:

```bash
export FRUGAL_PATH_BLOCK_LIST="internal/aihelpers,pkg/llmutil"
```

Two Go-specific notes:

- **`-trimpath` is fine.** Trimmed builds record main-module files as `<module path>/<file>` rather than as absolute paths; the SDK recognizes that form and produces the same repo-relative value either way, so a CI binary and a local one agree byte-for-byte.
- **A goroutine whose entire body is the SDK call has no caller to attribute to** and resolves to `<unknown>`. Call the SDK from a named function inside the goroutine and attribution lands correctly.

See [docs/metrics-reference.md](docs/metrics-reference.md#go-caller-attribution) for the function-name format and the overflow sentinels.

## Probes

A probe is a metric you add to test a cost hypothesis, with bounded labels, the call site, a hypothesis id and an expiry. Content never leaves the process.

```go
// frugal-hypothesis: hyp_0123456789
var cacheProbe = frugal.Probe(frugal.ProbeOptions{
	Name:         "rank_items_cache_would_hit",
	HypothesisID: "hyp_0123456789",
	Expires:      "2027-01-31",
	Labels:       map[string][]string{"outcome": {"hit", "miss"}},
	SampleRate:   1,
})

cacheProbe.Count(map[string]string{"outcome": "hit"})      // counter +1
cacheProbe.CountN(map[string]string{"outcome": "hit"}, 3)  // counter +3

// frugal-hypothesis: hyp_0123456789
var latencyProbe = frugal.Probe(frugal.ProbeOptions{
	Name:         "rank_items_miss_latency_ms",
	HypothesisID: "hyp_0123456789",
	Expires:      "2027-01-31",
	Labels:       map[string][]string{"outcome": {"hit", "miss"}},
})

latencyProbe.Observe(1234, map[string]string{"outcome": "miss"}) // histogram, its own name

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

- Metrics are `frugal.probe.<name>` (name `^[a-z0-9_]{1,60}$`), a counter for `Count` / `CountN` and a histogram for `Observe`. Points carry `frugal.hypothesis_id`, `frugal.caller_file`, `frugal.caller_function`, `frugal.project_id`, `frugal.customer_id` (when set), `frugal.sample_rate` when sampled, and one `frugal.probe.<label>` per declared label.
- An `Observe` histogram is stored in VictoriaMetrics as `frugal.probe.<name>_bucket`, `_sum` and `_count`, using OTel's default bucket boundaries. A name has one kind per process: the first call that records claims counter (`Count`, `CountN`, `RepeatRatioProbe`) or histogram (`Observe`), and later calls of the other kind under that name are dropped with a warn-once debug message. A dropped or sampled-out call claims nothing.
- Labels take declared values only. A call with an undeclared key or value records nothing and emits a warn-once debug message; the value is never exported. A call may leave out a declared label key; that call's series then has no `frugal.probe.<key>` label.
- Create a probe once, as a package-level variable, never inside a request handler. A repeat-ratio probe's key set lives in the handle, so a handle made per request counts every call as a miss. The window is per process: repeats across processes or pods are not seen.
- `Expires` (ISO date) is required and at most 366 days after today (UTC, at creation; a later date gives a no-op probe); the probe records through the end of that UTC day and is a no-op afterwards.
- `SampleRate` in `(0, 1]` records that fraction of calls; the zero value means unset and records every call. Sampled-out calls record nothing. Points are not scaled: a sampled probe (`SampleRate < 1`) adds the reserved label `frugal.sample_rate` (the rate as a string, e.g. `"0.1"`) to every point so readers can scale totals by it; an unsampled probe omits it. Ratio thresholds such as hit / (hit + miss) need no scaling while every point of the name shares one rate; when rates differ, divide each rate group's counts by its rate (an absent label is rate 1) before combining them. Sampling never decides whether a paid shadow call runs: gate that call in your own code.
- Probes emit no per-component duplicate series and do not use up the `FRUGAL_MAX_CALL_SITES` budget.
- Probes never panic into your code: invalid options give a no-op probe plus a debug message. A probe is a no-op while the SDK is unconfigured or disabled.
- Keep the hypothesis id literal in the source with a `// frugal-hypothesis: hyp_…` comment so a later scan finds it.
- On Datadog, tag your own metric `frugal_hypothesis:<id>` instead.

See [docs/metrics-reference.md](docs/metrics-reference.md#probes) for the full contract.

## Safety guarantees

- **Unset environment variables mean zero overhead.** `StartAICall` returns a shared no-op handle that allocates nothing and does nothing.
- **No SDK failure reaches your code.** Every public entry point is guarded; a failure inside the SDK is recorded as a `frugal.gen_ai.internal_errors` point and swallowed. No exported function panics, and none returns an error you have to handle except `Flush` and `Shutdown`, whose errors are informational.
- **Your panics stay yours.** A panic inside a `TrackAICall` function is re-panicked unchanged after being recorded.
- **The SDK never touches the global OpenTelemetry provider.** It builds a private `MeterProvider`, so it cannot conflict with your own instrumentation.

## Debugging

The SDK is silent by design, which means a misconfigured one is silent too. Register a callback to route its diagnostics into your logger:

```go
frugal.SetDebugCallback(func(level frugal.LogLevel, message string, context map[string]any) {
    log.Printf("frugal-metrics [%s] %s %v", level, message, context)
})
```

It is a structural-diagnostics hook, not a per-call trace: missing configuration, setup failures, cardinality-cap hits, and persistently failing exports (one de-duplicated `error`, re-armed on the next success). Diagnostics emitted before you register are replayed in order on registration, so registering early in `main` loses nothing. A panicking callback is recovered and ignored. Pass `nil` to clear it.

## Flushing and graceful shutdown

Export runs on an interval (default 60s), so a process that exits between ticks loses its last batch.

```go
// Force an export now, keep recording.
if err := frugal.Flush(ctx); err != nil {
    log.Printf("frugal-metrics: flush: %v", err)
}

// Flush and tear down. Idempotent; the pipeline rebuilds lazily if you
// record again afterwards.
defer frugal.Shutdown(ctx)
```

Both are safe no-ops when the SDK is disabled or was never initialized, and neither ever panics.

Exports are delta: each carries only its own interval, so a skipped final flush loses at most the last interval.

For long-running services that are terminated by a signal rather than by `main` returning, `frugal.EnableAutoShutdown()` installs SIGTERM/SIGINT handlers that flush, stop listening, and then re-raise the signal so the default disposition still terminates the process. It is **opt-in** because installing signal handlers is intrusive, and idempotent. If you already handle signals, install your own handler and call `Shutdown` from it instead.

## Verifying the setup

Opt in to the console exporter and metrics print to stdout instead of shipping. To test against a local collector instead, leave `FRUGAL_METRICS_EXPORTER` unset and point `FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT` at it; an empty endpoint variable falls through to the default URL.

```bash
export FRUGAL_PROJECT_ID=my-project
export FRUGAL_METRICS_EXPORTER=console
export FRUGAL_METRIC_EXPORT_INTERVAL_MS=5000
go run ./cmd/my-service
```

The export tick after each instrumented call prints JSON metric records carrying `gen_ai.*` and `frugal.*` attributes. Counters and histograms are exported as delta, so an idle interval prints no counter or histogram points: make a call, then watch the next tick.

## Documentation

- [docs/quickstart.md](docs/quickstart.md) — install, configure, instrument, verify.
- [docs/metrics-reference.md](docs/metrics-reference.md) — every metric, attribute, sentinel, and internal-error stage.

## Releases

`Version` in `version.go` is the OpenTelemetry instrumentation-scope version on every point. It is currently `0.9.0`, and the constant is bumped to match the tag at release time, the way the Node and Python SDKs take their version from the release tag.

## License

This project is licensed under the [Apache License 2.0](https://www.apache.org/licenses/LICENSE-2.0). A copy is included in the root of the repository.
