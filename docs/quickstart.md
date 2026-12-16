# Quickstart

## Install

```bash
go get github.com/frugalco/frugal-sdk-go
```

Requires Go 1.26 or newer. The SDK's only dependencies are `go.opentelemetry.io/otel/*` — it deliberately depends on no provider SDK, so it cannot influence how your service talks to a model provider.

The package is named `frugal`, not after its directory:

```go
import frugal "github.com/frugalco/frugal-sdk-go"
```

## Configure (env vars only)

There is no `Init()` and no configuration struct. Required — the library silently no-ops if a required variable is unset. Console mode (`FRUGAL_METRICS_EXPORTER=console`) needs only `FRUGAL_PROJECT_ID`; every other mode needs both:

| Var | Value |
| --- | --- |
| `FRUGAL_API_KEY` | Per-customer bearer token issued by Frugal; builds the export `Authorization` header. (Or supply the bearer yourself via `FRUGAL_OTEL_EXPORTER_OTLP_HEADERS`.) |
| `FRUGAL_PROJECT_ID` | The Frugal project this deployment belongs to. Stats are attributed per project, so a shared repo across microservices no longer collides. |

Optional:

| Var | Purpose |
| --- | --- |
| `FRUGAL_CUSTOMER_ID` | Customer ID issued by Frugal. When unset, Frugal identifies you from your API key and `frugal.customer_id` is omitted. |
| `FRUGAL_REPO_ROOT` | Absolute path to the source root; the strip prefix for `caller_file`. Defaults to the process working directory. Symlinks are resolved, so a macOS `/var` root matches the runtime's `/private/var` paths. In a multi-stage Docker build, set it to the build stage's source root; see [Running in Docker](#running-in-docker). |
| `FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT` | Frugal-specific OTLP collector URL. Defaults to `https://metrics.frugal.co/opentelemetry/v1/metrics`; an empty value falls through to the default. Used **verbatim** — no path is appended. |
| `FRUGAL_METRICS_EXPORTER` | `otlp` (default) or `console` (print metrics to stdout). Console mode needs only `FRUGAL_PROJECT_ID`; the API key, endpoint and header variables are ignored. Any other value warns once and uses `otlp`. |
| `FRUGAL_OTEL_EXPORTER_OTLP_HEADERS` | Export auth headers (e.g. `Authorization=Bearer ...`; values are percent-decoded, a value that fails to decode is kept as-is). Overrides the header built from `FRUGAL_API_KEY`, which is trimmed of surrounding whitespace and otherwise used verbatim (never decoded). A blank value is treated as unset; a non-blank value that parses to no `k=v` pair counts as missing auth. |
| `FRUGAL_COMPONENTS` | Comma-separated logical components (e.g. `ai-handler,reco`). When set, each AI-call metric is ALSO emitted once per component (tagged `frugal.component`) on top of the base project series (probe metrics are not), so usage can be viewed for the whole project or split by component. De-duplicated, then capped at 10 (a hard cap). |
| `FRUGAL_CUSTOM_LABEL` | Comma-separated allowlist for `CallInfo.CustomLabel` (first 20 entries; a hard cap). A value outside it is reported as `other`. See [Custom labels](#custom-labels). |
| `FRUGAL_CUSTOM_PROVIDERS` | Comma-separated allowlist of provider names beyond the built-in registry (e.g. `together_ai,fireworks`); they pass through verbatim on `gen_ai.system` / `gen_ai.provider.name` instead of being coerced to `custom`. Capped at 10 (extras are coerced) to keep label cardinality bounded. |
| `FRUGAL_PATH_BLOCK_LIST` | Comma-separated repo-relative paths to skip when attributing the caller (see below). |
| `FRUGAL_METRIC_EXPORT_INTERVAL_MS` | Export cadence in milliseconds. Default `60000`; digits only, `1` to `2147483647` (anything else warns once and falls back to the default). |
| `FRUGAL_MAX_CALL_SITES` | Cardinality cap — max distinct `(caller_file, caller_function)` pairs to attribute before overflow. Default `500`, set to `0` to disable. See [Cardinality caps](#cardinality-caps). |
| `FRUGAL_MAX_MODELS` | Cardinality cap — max distinct model strings across request and response model before `<overflow>`. Default `100`, set to `0` to disable. |
| `FRUGAL_MAX_SERIES_PER_INSTRUMENT` | Per-instrument OpenTelemetry series limit. Default `50000`; `0` means unlimited. Raises OTel Go's built-in limit of 2000. |
| `FRUGAL_DISABLED` | Kill switch. Set to `1` (or `true` / `yes` / `on`) and restart the process to turn the SDK off without a code change or a new release. |
| `FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE` | Share of `(call site, minute)` buckets whose successful calls feed the sampled prompt statistics (`few_shot_count`, `few_shot_tokens`, `noise_ratio`, `structured_output_hint`, `cache_prefix_stable`). Default `0.1`; a decimal within `[0, 1]` (`0` turns them off, `1` analyzes every call). Anything else warns once and uses the default. See [Prompt statistics](#prompt-statistics). |
| `FRUGAL_DUPLICATE_REQUEST_DETECTION` | Duplicate-request detection (`frugal.gen_ai.duplicate_requests`). **On by default**; `false` / `0` / `no` / `off` turns it off. Any other unrecognized value warns once and leaves it on. |
| `FRUGAL_DUPLICATE_WINDOW_SECONDS` | How long a request signature is remembered. Default `3600`, at most `86400` (clamped with a warning). |
| `FRUGAL_DUPLICATE_CAPACITY` | Expected distinct requests per window (the Bloom filter's sizing target). Default `10000`, at most `1000000`. |
| `FRUGAL_DUPLICATE_FP_RATE` | Target false-positive rate of the duplicate filter. Default `0.01`, clamped to `[1e-6, 0.5]` with a warning; `>= 1` uses the default. |
| `FRUGAL_DUPLICATE_GENERATIONS` | Rotating-filter generation count. Default `2`, at most `16`. |

Namespaced overrides, for embedding the SDK in an application that already owns the bare names for its own configuration:

| Var | Purpose |
| --- | --- |
| `FRUGAL_METRICS_PROJECT_ID` | Takes precedence over `FRUGAL_PROJECT_ID`. An empty value falls through to the bare name rather than blanking it. |
| `FRUGAL_METRICS_API_KEY` | Takes precedence over `FRUGAL_API_KEY`, with the same empty-value fallthrough. |

Endpoint and authentication come only from `FRUGAL_`-prefixed variables, so the SDK never crosses wires with the host's own OTel pipeline: the generic `OTEL_EXPORTER_OTLP_ENDPOINT` and `OTEL_EXPORTER_OTLP_HEADERS` are never read. TLS, compression and timeout stay host-tunable through the standard `OTEL_EXPORTER_OTLP_*` variables, which the OpenTelemetry exporter reads itself.

Export temporality is pinned by the SDK: Counter, Histogram and ObservableCounter instruments are exported as OTLP **delta**, everything else as cumulative. `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE` is ignored, and every export carries the resource attribute `frugal.temporality="delta"`.

Delta delivery is best-effort: the exporter retries transient failures (throttling, gateway errors, network errors). An interval whose export still fails after those retries (for example a long outage), or fails with a non-retryable error such as a rejected token, is dropped, not carried into the next export. A retry after a lost response can occasionally deliver an interval twice. Each run of failed exports surfaces once as a `LevelError` debug diagnostic.

Configuration is read from the environment once per process, the first time the SDK needs it, and kept until the process exits. A change to any `FRUGAL_*` variable, `FRUGAL_DISABLED` included, takes effect on the next restart. If the required variables are missing at that point, the SDK stays a no-op until the process restarts and logs one warning.

Integer variables are **digits only**: `+5`, `1e6`, `50_000` or `12abc` are rejected, the default applies, and a single `could not parse <NAME>=<value>; using default <N>` warning is emitted. The exception is the `FRUGAL_DUPLICATE_*` integers, which also accept a sign and surrounding whitespace; a value out of range warns once and uses the default or the bound. See [metrics-reference.md](metrics-reference.md#prompt-statistics) for every rule.

## Custom call sites

Every call site in this SDK is a custom call site — there are no client wrappers to install. Mark the call yourself and you get the full metric set, caller attribution and the safety guarantees described in the README.

**Handle form.** Start before the call, finish on exactly one path:

```go
import (
    "context"

    frugal "github.com/frugalco/frugal-sdk-go"
)

func summarize(ctx context.Context, text string) (string, error) {
    call := frugal.StartAICall(frugal.CallInfo{
        Provider:  frugal.ProviderOpenAI,
        Operation: frugal.OpChat,
        Model:     "gpt-4o-mini",
        MaxTokens: 512,
    })

    resp, err := client.Chat(ctx, text)
    if err != nil {
        call.Fail(err)
        return "", err
    }

    call.End(
        frugal.WithResponseModel(resp.Model),
        frugal.WithInputTokens(resp.InputTokens),
        frugal.WithOutputTokens(resp.OutputTokens),
    )
    return resp.Text, nil
}
```

`StartAICall` never returns `nil` and never fails in a way you have to handle: if the SDK is disabled or misconfigured you get a no-op handle whose methods do nothing. There is no error to check and no nil guard to write.

**Wrapper form.** `TrackAICall` finishes the call for you — successfully when your function returns a nil error, as a failure otherwise — and returns your value and error untouched:

```go
answer, err := frugal.TrackAICall(
    frugal.CallInfo{
        Provider:             frugal.ProviderAnthropic,
        Model:                "claude-sonnet-4",
        MaxTokens:            4096,
        StructuredOutputMode: frugal.StructuredOutputTools,
    },
    func(report func(...frugal.UsageOption)) (string, error) {
        resp, err := client.Messages(ctx, req)
        if err != nil {
            return "", err
        }
        report(
            frugal.WithInputTokens(resp.InputTokens),
            frugal.WithOutputTokens(resp.OutputTokens),
            frugal.WithCacheReadTokens(resp.CacheReadTokens),
        )
        return resp.Text, nil
    },
)
```

A panic inside the function is recorded as a failure and then re-panicked; a `runtime.Goexit` (what `t.Fatal` does) unwinds undisturbed.

**Call metadata** — the `CallInfo` fields, all optional:

| Field | Meaning |
| --- | --- |
| `Provider` | `gen_ai.system` / `gen_ai.provider.name`. Default `custom`. Either OTel spelling is accepted; constants such as `frugal.ProviderOpenAI` exist for autocomplete. |
| `Operation` | `gen_ai.operation.name`. Default `chat` (`frugal.OpChat`). |
| `Model` | `gen_ai.request.model`. Default `<unknown>`. |
| `MaxTokens` | The output-token cap the request carried. Above zero, it enables `frugal.gen_ai.output_cap_utilization` (on `invoke_agent`, also needs `WithAgentTurns`; see [Agent invocations](#agent-invocations)). |
| `StructuredOutputMode` | One of `none` / `json_object` / `json_schema` / `tools`. When you pass `Tools` or `ResponseFormat` the SDK derives it; a mode you set wins over the derived one. It always labels `output_cap_utilization` (default `none`); it labels `frugal.gen_ai.calls` only when you set it or pass a prompt field, so a call site with neither stays "absent". |
| `CustomLabel` | A caller-defined tag, reported as `frugal.custom_label` on every metric of the call except the `frugal.gen_ai.internal_errors` setup_failed / emission points. Must be in the `FRUGAL_CUSTOM_LABEL` allowlist or it becomes `other`. See [Custom labels](#custom-labels). |
| `Batched` | `true` when the call goes through a provider batch API; sets `frugal.batched` on every metric of the call except the `frugal.gen_ai.internal_errors` points. Default `false`. See [Batched calls](#batched-calls). |
| `MessageCount` | The number of messages in the request. Above zero, it records `frugal.gen_ai.history_depth` and labels calls and token usage with `frugal.history_bucket`, and it wins over the length of `Messages`. `0` means not reported. |
| `Messages` | The request's message list, as sent: a `[]frugal.Message`, the provider Go SDK's message slice, or anything that JSON-encodes to `{"role", "content", "tool_calls"?}` objects. Drives the history depth (unless `MessageCount` is positive), duplicate-request detection and the sampled prompt statistics. |
| `SystemPrompt` | A top-level system prompt (Anthropic style), a string or any JSON-encodable value. |
| `Tools` | The request's tool definitions. A non-empty array implies the `tools` mode unless `StructuredOutputMode` is set. |
| `ResponseFormat` | The request's `response_format`, e.g. `map[string]any{"type": "json_schema", ...}`. Its `type` implies the mode unless `StructuredOutputMode` is set. |
| `PreviousResponseID` | The OpenAI Responses API `previous_response_id` of a stateful call. Its history lives on the server and `Messages` holds only the new input, so the handle is part of the duplicate-request signature. `Messages` must still be a list: wrap a string `input` as one user message. |

**Usage** — reported through functional options, accepted by `SetUsage`, `End`, `Fail`, and `TrackAICall`'s `report` callback:

`WithInputTokens`, `WithOutputTokens`, `WithCacheReadTokens`, `WithCacheWriteTokens`, `WithCacheWriteTokensByTTL`, `WithReasoningTokens`, `WithFinishReason`, `WithServiceTier`, `WithResponseModel`, `WithAgentTurns`. See [metrics-reference.md](metrics-reference.md) for the finish-reason, service-tier and cache-TTL vocabularies and the vendor normalizers.

Applying an option is what marks a field as **reported**. A field you never report emits no point at all; `WithOutputTokens(0)` emits a real zero. That distinction is the whole reason for the option shape — collapsing it would turn "we don't know" into "it was free".

Reports merge per field and last write wins, so you can accumulate:

```go
call.SetUsage(frugal.WithInputTokens(1240))
// ... later, once the response is complete
call.End(frugal.WithOutputTokens(96))
```

`End` and `Fail` finalize exactly once and are idempotent — extra calls are ignored, so a `defer call.End()` alongside an explicit `call.Fail(err)` cannot double-count. If you never report usage at all you still get a call count and a latency point.

`Fail(err)` records no token usage, even after `SetUsage`. To record what a failed call was billed for, pass usage to `Fail` itself: `call.Fail(err, frugal.WithInputTokens(in), frugal.WithOutputTokens(out))`. `TrackAICall` finishes a failed call with a bare `Fail`, so use `StartAICall` when you need usage on failure. See [metrics-reference.md](metrics-reference.md).

## Prompt statistics

Pass the request content and the SDK emits prompt statistics: `frugal.gen_ai.duplicate_requests` and the history depth on every call, and `few_shot_count`, `few_shot_tokens`, `noise_ratio`, `structured_output_hint` and `cache_prefix_stable` on a sampled share of successful calls (`FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE`, default `0.1`).

```go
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
    callModel, // func(report func(...frugal.UsageOption)) (string, error)
)
```

- **Snapshot at Start.** `StartAICall` (and `TrackAICall`) encodes the prompt fields once, when it runs, so changing your slices afterwards cannot race the SDK or change what is recorded.
- **Precedence.** A positive `MessageCount` and a non-empty `StructuredOutputMode` win over the values derived from `Messages`, `Tools` and `ResponseFormat`. `MaxTokens` alone passes no prompt content and adds no derived label.
- **Duplicate detection is on by default.** Every call with a `Messages` list is counted `first_seen` or `repeat_seen`; set `FRUGAL_DUPLICATE_REQUEST_DETECTION=false` and restart to turn it off.
- **Cost.** Each call that passes a prompt field JSON-encodes it at Start, which is linear in the request size, but an unsampled call keeps only a bounded signature. A sampled call keeps its snapshot until `End` or `Fail`.
- **Content stays in the process.** Only statistics and two-valued states are exported, never text or hashes. A field that cannot be JSON-encoded is counted in `internal_errors{stage=call_shape}` (with one warning per process) and left out of the statistics; the call's core metrics are unaffected.

See [metrics-reference.md](metrics-reference.md#prompt-statistics) for the full rules, including how overflowed call sites share one key.

## Agent invocations

Mark an agent run with `Operation: frugal.OpInvokeAgent` and report how many model turns it took with `WithAgentTurns`:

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

This records `frugal.gen_ai.agent.turns` (unit `{turn}`) on **success** only, for `invoke_agent` calls with a positive count; the last report wins. When `MaxTokens` is set, the turn count also scales `frugal.gen_ai.output_cap_utilization` to the per-response mean, `outputTokens / (MaxTokens × turns)`, and an agent call without a positive turn count records no cap-utilization point (see [metrics-reference.md](metrics-reference.md#output-cap-utilization)).

**Report turns only by default.** Add token options to the agent call only when the agent's inner model calls are **not** also tracked with `StartAICall` / `TrackAICall`. If they are, the inner calls already emit the token usage and repeating it on the agent call counts every token twice.

## Custom labels

Tag a call with a business unit or feature, and slice cost by it:

```bash
export FRUGAL_CUSTOM_LABEL="search,recommendations,support"
```

```go
call := frugal.StartAICall(frugal.CallInfo{
    Provider:    frugal.ProviderOpenAI,
    Model:       "gpt-4o-mini",
    CustomLabel: "search",
})
```

`frugal.custom_label` is added to every metric of the call except the `frugal.gen_ai.internal_errors` setup_failed / emission points. The vocabulary is closed: only the first 20 raw entries of `FRUGAL_CUSTOM_LABEL` count (a hard cap), and any other value is reported as `other` with a warn-once diagnostic. `other` is reserved; an allowlist entry of that name is ignored with a warning. With the variable unset, every provided value reads `other`. An empty `CustomLabel` means no label. Exact warning texts are in [metrics-reference.md](metrics-reference.md#custom-labels).

## Batched calls

Set `Batched: true` for a call submitted through a provider's batch API. Every metric of the call except the `frugal.gen_ai.internal_errors` points carries `frugal.batched="true"`; the default is `false`. A successful batched call that reports no `WithServiceTier` carries `frugal.service_tier="batch"` on `frugal.gen_ai.calls`. The SDK does not patch batch clients, so describe each request yourself and report its usage:

```go
call := frugal.StartAICall(frugal.CallInfo{
    Provider: frugal.ProviderOpenAI,
    Model:    "gpt-4o-mini",
    Batched:  true,
})
```

## Attributing the right caller

By default we walk the current goroutine's stack and pick the first frame that is:

1. not inside this SDK,
2. inside your repository (`FRUGAL_REPO_ROOT`), or in your main module when its file is not under that root (see the Go notes below),
3. not under any path in `FRUGAL_PATH_BLOCK_LIST`.

Standard-library and dependency frames (vendored ones under a `vendor/` directory included) are passed over, so a call made inside a hook a library calls back into (an `http.RoundTripper`, middleware) is attributed to your code further out. When no frame of yours is found, the first outside frame is reported, with `<external>` as the file.

If your AI calls go through an internal helper package, that helper is what gets attributed — which tells you nothing you did not already know. Block it out:

```bash
export FRUGAL_PATH_BLOCK_LIST="internal/aihelpers,pkg/llmutil"
```

Paths are repo-relative (rooted at `FRUGAL_REPO_ROOT`) and match any file under the given prefix. A main-module file outside the repo root (a `-trimpath` build, or an untrimmed binary run outside its build directory; see the Go notes below) is matched by its module-relative path. For a module nested in a monorepo, write those entries relative to the module root. Leading and trailing slashes are trimmed, so `/internal/aihelpers/` and `internal/aihelpers` are the same entry.

Three things specific to Go:

- **`-trimpath` is safe when `go.mod` is at the repository root.** A trimmed build reports main-module files relative to the module root. An untrimmed build reports the same value when `FRUGAL_REPO_ROOT` is the repository root (the default if you start the binary there), so `frugal.caller_file` is identical between a CI binary and a local one. For a module nested in a monorepo the two differ, so build CI and local binaries the same way. Frugal joins call sites on this string, so a mismatch splits one call site into two.
- **An untrimmed binary run outside its build directory** (a Docker multi-stage build with `FRUGAL_REPO_ROOT` unset) reports your main module's files relative to the module root, the same value a `-trimpath` build produces. For a module nested in a monorepo, set `FRUGAL_REPO_ROOT` to the build stage's source root to get repo-relative paths.
- **A bare goroutine has no caller.** `runtime.Callers` only sees the current goroutine's stack, so `go func() { frugal.TrackAICall(...) }()` — with no intervening function of yours — can exhaust the walk and resolve to `<unknown>`. Calling the SDK from a named function inside the goroutine attributes correctly.

See [metrics-reference.md](metrics-reference.md#go-caller-attribution) for the exact `frugal.caller_function` format.

### Running in Docker

A Go binary built without `-trimpath` records the absolute path of each source file. In a multi-stage Docker build those paths start with the build stage's directory (for example `/src`), but `FRUGAL_REPO_ROOT` defaults to the runtime stage's working directory (for example `/app`). The prefix does not match, so the SDK reports files relative to your module root, not your repository root. To get repository-relative paths, set `FRUGAL_REPO_ROOT` in the runtime stage to the directory the build stage copied your repository into:

```dockerfile
FROM golang:1.26 AS build
WORKDIR /src
COPY . .
RUN go build -o /out/server ./services/server

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/server /server
# Compiled paths are /src/<repo path>, so caller_file is repo-relative.
ENV FRUGAL_REPO_ROOT=/src
ENTRYPOINT ["/server"]
```

The directory does not need to exist in the runtime image: the SDK only strips it from the recorded paths. To find it for an existing binary, search the binary for one of your source files (`strings server | grep 'internal/handlers/chat.go'`); the part of the printed path before your repository's top-level directory is the value to set.

Building with `-trimpath` needs no environment variable, but files are then reported relative to your module root. That matches repository-relative paths only when `go.mod` is at the repository root.

## Cardinality caps

Four caps keep label cardinality bounded. All are first-come-first-served: the first values seen keep their real names and later ones overflow.

| Cap | Variable | Default |
| --- | --- | --- |
| Call sites | `FRUGAL_MAX_CALL_SITES` | `500` (`0` disables) |
| Models | `FRUGAL_MAX_MODELS` | `100` (`0` disables) |
| Series per instrument | `FRUGAL_MAX_SERIES_PER_INSTRUMENT` | `50000` (`0` = unlimited) |
| Components | `FRUGAL_COMPONENTS` | 10, hard cap |

OpenTelemetry Go limits each instrument to 2000 attribute sets and merges the rest into one `{otel.metric.overflow=true}` series, which loses all attribution. The SDK raises that to `FRUGAL_MAX_SERIES_PER_INSTRUMENT`, and `0` means truly unlimited in Go. If a limit is still hit, you get one `frugal.gen_ai.internal_errors{stage=otel_cardinality_overflow, frugal.instrument=<name>}` point per instrument. The model cap reports `internal_errors{stage=model_cap_hit}` once and replaces further models with `<overflow>` on `gen_ai.request.model` and `gen_ai.response.model`. See [metrics-reference.md](metrics-reference.md#cardinality-caps) for every warning text.

### Call-site cap

We cap the number of distinct `(caller_file, caller_function)` pairs attributed per process. Default **500**, configurable via `FRUGAL_MAX_CALL_SITES`.

**First-come-first-served**: the first N unique call sites observed are always reported with their real names. Additional call sites overflow:

- **Soft overflow** — if the file has already been seen, the new function becomes `<overflow>` but the file is preserved: `(internal/known/file.go, <overflow>)`. You still know which file is the culprit.
- **Full overflow** — if the file is also new, both become `<overflow>`: `(<overflow>, <overflow>)`.

When the cap first triggers, we emit one `frugal.gen_ai.internal_errors{stage=cardinality_cap_hit}` point and one `warn` diagnostic through the debug callback — watch for it on the Errors panel of your dashboard.

```bash
export FRUGAL_MAX_CALL_SITES=0   # disable; you vouch that your cardinality is bounded
```

## See why nothing is exporting (debug callback)

The SDK is silent by design, so a no-op gives you no feedback. Register a callback once at startup and its structural diagnostics — missing configuration, setup failures, cardinality-cap hits, persistent export failures — reach your own logger:

```go
frugal.SetDebugCallback(func(level frugal.LogLevel, message string, context map[string]any) {
    log.Printf("frugal-metrics [%s] %s %v", level, message, context)
})
```

`level` is `frugal.LevelInfo`, `LevelWarn`, or `LevelError`. It is a structural-diagnostics hook, not a per-call trace: transient provider errors are never emitted here, and a failing exporter produces one de-duplicated `error` that re-arms on the next success. A panicking callback is swallowed, and diagnostics emitted before you register are replayed in order on registration — so register early. Pass `nil` to clear it.

## Flush on shutdown

Export runs on an interval, so a short-lived process can exit before the final batch ships. **Go has no atexit hook**, which makes this the one part of the SDK your application has to call:

```go
func main() {
    ctx := context.Background()
    defer frugal.Shutdown(ctx)

    run(ctx)
}
```

- `frugal.Flush(ctx)` forces an immediate export and keeps recording.
- `frugal.Shutdown(ctx)` flushes and tears the pipeline down. It is idempotent, and recording afterwards is not an error — the pipeline rebuilds lazily — which is what makes it safe to defer without auditing every path that might still emit.

Both are safe no-ops when the SDK was never initialized, and neither panics; their returned errors are informational.

For a service that is terminated by a signal rather than by `main` returning:

```go
frugal.EnableAutoShutdown()
```

That installs SIGTERM/SIGINT handlers which flush, stop listening, and then re-raise the same signal so the default disposition still terminates the process — it delays termination by one flush, it never prevents it. It is opt-in and idempotent. If you manage your own signal handling, skip it and call `Shutdown` from your handler so shutdown ordering stays yours.

## Verifying the setup

Point `FRUGAL_OTEL_EXPORTER_OTLP_ENDPOINT` at a local collector, or set `FRUGAL_METRICS_EXPORTER=console` to print to the console on the export interval:

```bash
export FRUGAL_PROJECT_ID=my-project
export FRUGAL_METRICS_EXPORTER=console
export FRUGAL_METRIC_EXPORT_INTERVAL_MS=5000
go run ./cmd/my-service
```

An **empty** endpoint variable is treated like an unset one: it falls through to the Frugal default (the generic `OTEL_EXPORTER_OTLP_ENDPOINT` is never read). Only `FRUGAL_METRICS_EXPORTER=console` selects the stdout exporter, and it needs only `FRUGAL_PROJECT_ID`; the API key, endpoint and header variables are ignored.

The export tick after each instrumented call prints JSON metric records carrying `gen_ai.*` and `frugal.*` attributes. Counters and histograms are exported as delta, so an idle interval prints no counter or histogram points: make a call, then watch the next tick. Confirm that `frugal.caller_file` and `frugal.caller_function` point at your business code rather than at a helper package; if they do not, add the helper to `FRUGAL_PATH_BLOCK_LIST`.
