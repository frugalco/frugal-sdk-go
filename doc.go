// Package frugal emits per-call-site GenAI telemetry as OpenTelemetry metrics.
//
// It exports OTLP/HTTP protobuf metrics to Frugal (or any OTLP collector),
// uses semantic-convention GenAI attributes, and follows a strict "never crash
// the host application" discipline: every public entry point is guarded so a
// failure inside the SDK degrades telemetry rather than the caller.
//
// # Manual instrumentation only
//
// This package does not wrap provider clients and takes no dependency on any
// provider SDK. Callers instrument their own AI calls explicitly:
//
//	call := frugal.StartAICall(frugal.CallInfo{
//	    Provider:  "openai",
//	    Operation: "chat",
//	    Model:     "gpt-4o-mini",
//	})
//	resp, err := client.Do(ctx, req)
//	if err != nil {
//	    call.Fail(err)
//	    return err
//	}
//	call.End(
//	    frugal.WithResponseModel(resp.Model),
//	    frugal.WithInputTokens(resp.Usage.InputTokens),
//	    frugal.WithOutputTokens(resp.Usage.OutputTokens),
//	)
//
// # Configuration
//
// Configuration is environment-variable-only; there is no init API.
// Configuration is read from the environment once per process, the first time
// the SDK needs it, and kept until the process exits.
// A change to any FRUGAL_* variable, FRUGAL_DISABLED included, takes effect on
// the next restart.
// If the required variables are missing at that point, the SDK stays a no-op
// until the process restarts and logs one warning.
//
//	FRUGAL_PROJECT_ID   required; missing disables the SDK (with one warning)
//	FRUGAL_API_KEY      builds the Authorization header unless explicit
//	                    FRUGAL_OTEL_EXPORTER_OTLP_HEADERS is set. Endpoint and
//	                    auth come only from FRUGAL_ variables; the generic
//	                    OTEL_EXPORTER_OTLP_ENDPOINT/HEADERS are never read
//	FRUGAL_CUSTOMER_ID  optional customer label
//	FRUGAL_COMPONENTS   optional CSV; fans each AI-call metric out per
//	                    component (de-duplicated, capped at 10; probes excluded)
//	FRUGAL_CUSTOM_LABEL optional CSV allowlist for CallInfo.CustomLabel
//	                    (first 20 entries; other values report as "other")
//	FRUGAL_MAX_CALL_SITES, FRUGAL_MAX_MODELS,
//	FRUGAL_MAX_SERIES_PER_INSTRUMENT
//	                    cardinality caps (defaults 500, 100, 50000; 0 turns
//	                    the cap off, and for the series limit means unlimited)
//	FRUGAL_DISABLED     kill switch (1|true|yes|on); restart to turn the SDK off
//	FRUGAL_PROMPT_ANALYSIS_SAMPLE_RATE
//	                    share of (call site, minute) buckets analyzed for the
//	                    sampled prompt statistics (default 0.1)
//	FRUGAL_DUPLICATE_REQUEST_DETECTION
//	                    duplicate-request detection, on by default;
//	                    0|false|no|off turns it off
//	FRUGAL_DUPLICATE_WINDOW_SECONDS, FRUGAL_DUPLICATE_CAPACITY,
//	FRUGAL_DUPLICATE_FP_RATE, FRUGAL_DUPLICATE_GENERATIONS
//	                    duplicate filter tuning (defaults 3600, 10000, 0.01, 2)
//
// See docs/quickstart.md for the full table. FRUGAL_METRICS_PROJECT_ID and
// FRUGAL_METRICS_API_KEY are namespaced overrides that take precedence over
// the bare names.
//
// When the SDK is disabled, every entry point becomes a no-op: StartAICall
// still returns a usable handle, and its methods do nothing.
//
// # Agents, labels and batches
//
// Mark an agent run with Operation OpInvokeAgent and report its turn count with
// WithAgentTurns; add token options only when the agent's inner model calls are
// not also tracked, or tokens are counted twice. To record the billed usage of
// a failed call, pass it to Fail itself (call.Fail(err, frugal.WithInputTokens(n)));
// a bare Fail(err) records no tokens. CallInfo.CustomLabel tags every
// metric of the call except the frugal.gen_ai.internal_errors setup_failed /
// emission points (restricted to the FRUGAL_CUSTOM_LABEL allowlist),
// CallInfo.Batched sets frugal.batched on every metric of the call except the
// frugal.gen_ai.internal_errors points, and
// CallInfo.MessageCount feeds frugal.gen_ai.history_depth and the
// frugal.history_bucket label.
//
// # Prompt statistics
//
// Pass the request content on CallInfo (Messages, SystemPrompt, Tools,
// ResponseFormat, each exactly as sent to the provider: a []Message, a provider
// SDK type, or any JSON-encodable value) and the SDK derives prompt
// statistics. On every call, success or error, it
// records the history depth and bucket, the derived structured-output mode, and
// frugal.gen_ai.duplicate_requests (first_seen or repeat_seen, when Messages is
// a list). On successful calls of a sampled share of (call site, minute)
// buckets it also records few_shot_count, few_shot_tokens, noise_ratio,
// structured_output_hint and cache_prefix_stable.
//
// A positive MessageCount and a non-empty StructuredOutputMode win over the
// derived values, and MaxTokens alone derives nothing. StartAICall snapshots the
// fields once, when it runs, so later changes to the caller's values cannot
// race the SDK. The snapshot costs time linear in the request size on every
// call that passes a prompt field; an unsampled call then keeps only a bounded
// signature, and a sampled one keeps its snapshot until End or Fail. Request
// content, hashes and signatures never leave the process. A field that cannot
// be JSON-encoded is counted as frugal.gen_ai.internal_errors{stage=call_shape}
// without affecting the call's other metrics. Duplicate detection is on by
// default; FRUGAL_DUPLICATE_REQUEST_DETECTION=false turns it off.
//
// # Probes
//
// Probe and RepeatRatioProbe add a custom metric, frugal.probe.<name>, with
// declared-value labels, the call site, a required HypothesisID
// (^hyp_[0-9a-f]{10}$, sent as frugal.hypothesis_id) and an expiry at most 366
// days ahead. Probe handles record with Count, CountN and Observe;
// RepeatRatio handles count repeated keys with Record and RecordString.
// Create each probe once, as a package-level variable:
//
//	var cacheProbe = frugal.Probe(frugal.ProbeOptions{
//	    Name:         "rank_items_cache_would_hit",
//	    HypothesisID: "hyp_0123456789",
//	    Expires:      "2027-01-31",
//	    Labels:       map[string][]string{"outcome": {"hit", "miss"}},
//	})
//	cacheProbe.Count(map[string]string{"outcome": "hit"})
//
// Invalid options give a no-op probe, and a call with an undeclared label key
// or value records nothing. The first call that records claims the probe
// name's instrument kind, counter or histogram (a dropped or sampled-out call
// claims nothing). A probe never panics into the caller, and is a no-op while
// the SDK is unconfigured or disabled. See docs/metrics-reference.md for the
// contract.
//
// # Shutdown
//
// Metrics are exported by a periodic reader, so a process that exits without
// flushing loses its final batch (exports are delta, so at most the last
// interval). Go has no atexit hook, so the documented
// pattern is an explicit defer in main:
//
//	func main() {
//	    ctx := context.Background()
//	    defer frugal.Shutdown(ctx)
//	    ...
//	}
//
// Long-running services that do not control their own termination can opt into
// signal-driven shutdown with EnableAutoShutdown.
//
// # Caller attribution
//
// Every metric point carries the file and function of the call site, resolved
// by walking the current goroutine's stack past all SDK frames. Files are
// reported relative to the repository root (FRUGAL_REPO_ROOT, defaulting to
// the working directory), so they join against source control. A frame of the
// main module whose file is not under that root (an untrimmed binary run
// outside its build directory) is reported relative to the module root. The
// walk passes standard-library and dependency frames, vendored ones under a
// vendor/ directory included, and stops at the first frame of your own code
// (in the repository, or in the main module when its file is not under the
// root), so a call made from inside a library callback is attributed to the
// code of yours further out. Only when none is found does it report the first
// frame it passed, with the file sentinel "<external>" and that frame's
// function; an exhausted walk reports "<unknown>"; sites beyond the
// cardinality cap report "<overflow>".
//
// Because the walk only sees the current goroutine, a call made as the entire
// body of a freshly spawned goroutine — with no intervening caller frame —
// resolves to "<unknown>". Calling the SDK from a named function inside the
// goroutine attributes correctly.
package frugal
