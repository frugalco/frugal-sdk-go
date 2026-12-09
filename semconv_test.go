package frugal_test

import (
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

// TestProviderAndSemconvConstantValues pins the wire vocabulary. These strings
// are what the Frugal platform queries on, so a rename here is a breaking
// change that must be deliberate — hence the literal expectations rather than
// references to the constants themselves.
func TestProviderAndSemconvConstantValues(t *testing.T) {
	cases := map[string]struct{ got, want string }{
		"AttrGenAISystem":                {frugal.AttrGenAISystem, "gen_ai.system"},
		"AttrGenAIProviderName":          {frugal.AttrGenAIProviderName, "gen_ai.provider.name"},
		"AttrGenAIRequestModel":          {frugal.AttrGenAIRequestModel, "gen_ai.request.model"},
		"AttrGenAIResponseModel":         {frugal.AttrGenAIResponseModel, "gen_ai.response.model"},
		"AttrGenAIOperationName":         {frugal.AttrGenAIOperationName, "gen_ai.operation.name"},
		"AttrGenAITokenType":             {frugal.AttrGenAITokenType, "gen_ai.token.type"},
		"TokenInput":                     {frugal.TokenInput, "input"},
		"TokenOutput":                    {frugal.TokenOutput, "output"},
		"MetricOperationDuration":        {frugal.MetricOperationDuration, "gen_ai.client.operation.duration"},
		"MetricTokenUsage":               {frugal.MetricTokenUsage, "gen_ai.client.token.usage"},
		"MetricCalls":                    {frugal.MetricCalls, "frugal.gen_ai.calls"},
		"MetricCacheReadTokens":          {frugal.MetricCacheReadTokens, "frugal.gen_ai.cache_read_tokens"},
		"MetricCacheWriteTokens":         {frugal.MetricCacheWriteTokens, "frugal.gen_ai.cache_write_tokens"},
		"MetricReasoningTokens":          {frugal.MetricReasoningTokens, "frugal.gen_ai.reasoning_tokens"},
		"MetricErrors":                   {frugal.MetricErrors, "frugal.gen_ai.errors"},
		"MetricInternalErrors":           {frugal.MetricInternalErrors, "frugal.gen_ai.internal_errors"},
		"MetricOutputCapUtilization":     {frugal.MetricOutputCapUtilization, "frugal.gen_ai.output_cap_utilization"},
		"AttrFrugalCustomerID":           {frugal.AttrFrugalCustomerID, "frugal.customer_id"},
		"AttrFrugalProjectID":            {frugal.AttrFrugalProjectID, "frugal.project_id"},
		"AttrFrugalComponent":            {frugal.AttrFrugalComponent, "frugal.component"},
		"AttrFrugalCallerFile":           {frugal.AttrFrugalCallerFile, "frugal.caller_file"},
		"AttrFrugalCallerFunction":       {frugal.AttrFrugalCallerFunction, "frugal.caller_function"},
		"AttrFrugalErrorType":            {frugal.AttrFrugalErrorType, "frugal.error.type"},
		"AttrFrugalBatched":              {frugal.AttrFrugalBatched, "frugal.batched"},
		"AttrFrugalStructuredOutputMode": {frugal.AttrFrugalStructuredOutputMode, "frugal.structured_output_mode"},
		"AttrFrugalInternalErrorStage":   {frugal.AttrFrugalInternalErrorStage, "frugal.internal_error.stage"},
		"AttrFrugalInternalErrorType":    {frugal.AttrFrugalInternalErrorType, "frugal.internal_error.type"},
		"StageSetupFailed":               {frugal.StageSetupFailed, "setup_failed"},
		"StageEmission":                  {frugal.StageEmission, "emission"},
		"StageCardinalityCapHit":         {frugal.StageCardinalityCapHit, "cardinality_cap_hit"},
		"StageModelCapHit":               {frugal.StageModelCapHit, "model_cap_hit"},
		"StageOTelCardinalityOverflow":   {frugal.StageOTelCardinalityOverflow, "otel_cardinality_overflow"},
		"AttrFrugalInstrument":           {frugal.AttrFrugalInstrument, "frugal.instrument"},
		"StructuredOutputNone":           {frugal.StructuredOutputNone, "none"},
		"StructuredOutputJSONObject":     {frugal.StructuredOutputJSONObject, "json_object"},
		"StructuredOutputJSONSchema":     {frugal.StructuredOutputJSONSchema, "json_schema"},
		"StructuredOutputTools":          {frugal.StructuredOutputTools, "tools"},
		"UnitSeconds":                    {frugal.UnitSeconds, "s"},
		"UnitToken":                      {frugal.UnitToken, "{token}"},
		"UnitCall":                       {frugal.UnitCall, "{call}"},
		"UnitError":                      {frugal.UnitError, "{error}"},
		"UnitRatio":                      {frugal.UnitRatio, "1"},
		"UnitTurn":                       {frugal.UnitTurn, "{turn}"},
		"MetricAgentTurns":               {frugal.MetricAgentTurns, "frugal.gen_ai.agent.turns"},
		"AttrFrugalCustomLabel":          {frugal.AttrFrugalCustomLabel, "frugal.custom_label"},
		"CustomLabelOther":               {frugal.CustomLabelOther, "other"},
		"MetricHistoryDepth":             {frugal.MetricHistoryDepth, "frugal.gen_ai.history_depth"},
		"AttrFrugalHistoryBucket":        {frugal.AttrFrugalHistoryBucket, "frugal.history_bucket"},
		"UnitMessage":                    {frugal.UnitMessage, "{message}"},
		"CallerFileExternal":             {frugal.CallerFileExternal, "<external>"},
		"CallerFileUnknown":              {frugal.CallerFileUnknown, "<unknown>"},
		"CallerOverflow":                 {frugal.CallerOverflow, "<overflow>"},
		"Unknown":                        {frugal.Unknown, "<unknown>"},
		"Overflow":                       {frugal.Overflow, "<overflow>"},
		"ModelUnknown":                   {frugal.ModelUnknown, "<unknown>"},
		"ProviderCustom":                 {frugal.ProviderCustom, "custom"},
		"OpChat":                         {frugal.OpChat, "chat"},
		"OpOther":                        {frugal.OpOther, "other"},
		"MetricCacheWriteTokensByTTL":    {frugal.MetricCacheWriteTokensByTTL, "frugal.gen_ai.cache_write_tokens_by_ttl"},
		"AttrFrugalFinishReason":         {frugal.AttrFrugalFinishReason, "frugal.finish_reason"},
		"AttrFrugalServiceTier":          {frugal.AttrFrugalServiceTier, "frugal.service_tier"},
		"AttrFrugalCacheTTL":             {frugal.AttrFrugalCacheTTL, "frugal.cache_ttl"},
		"FinishReasonStop":               {frugal.FinishReasonStop, "stop"},
		"FinishReasonLength":             {frugal.FinishReasonLength, "length"},
		"FinishReasonContextWindow":      {frugal.FinishReasonContextWindow, "context_window"},
		"FinishReasonToolCall":           {frugal.FinishReasonToolCall, "tool_call"},
		"FinishReasonRefusal":            {frugal.FinishReasonRefusal, "refusal"},
		"FinishReasonContentFilter":      {frugal.FinishReasonContentFilter, "content_filter"},
		"FinishReasonOther":              {frugal.FinishReasonOther, "other"},
		"ServiceTierStandard":            {frugal.ServiceTierStandard, "standard"},
		"ServiceTierFlex":                {frugal.ServiceTierFlex, "flex"},
		"ServiceTierFast":                {frugal.ServiceTierFast, "fast"},
		"ServiceTierUltrafast":           {frugal.ServiceTierUltrafast, "ultrafast"},
		"ServiceTierBatch":               {frugal.ServiceTierBatch, "batch"},
		"ServiceTierOther":               {frugal.ServiceTierOther, "other"},
		"CacheTTL5m":                     {frugal.CacheTTL5m, "5m"},
		"CacheTTL1h":                     {frugal.CacheTTL1h, "1h"},
		"CacheTTL30m":                    {frugal.CacheTTL30m, "30m"},
		"CacheTTL12h":                    {frugal.CacheTTL12h, "12h"},
		"CacheTTLUnknown":                {frugal.CacheTTLUnknown, "unknown"},
	}
	for name, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", name, tc.got, tc.want)
		}
	}
}

// TestProviderConstantsCoverTheRegistry guards the exported provider constants
// against drift from the registry: every spelling the registry accepts must
// have a named constant, and vice versa.
func TestProviderConstantsCoverTheRegistry(t *testing.T) {
	constants := []string{
		frugal.ProviderOpenAI,
		frugal.ProviderAnthropic,
		frugal.ProviderAWSBedrock,
		frugal.ProviderVertexAI,
		frugal.ProviderGCPVertexAI,
		frugal.ProviderAzureOpenAI,
		frugal.ProviderAzureAIOpenAI,
		frugal.ProviderCohere,
		frugal.ProviderMistralAI,
		frugal.ProviderDeepSeek,
		frugal.ProviderGroq,
		frugal.ProviderPerplexity,
		frugal.ProviderXAI,
		frugal.ProviderIBMWatsonxAI,
		frugal.ProviderGCPGemini,
	}

	spellings := make(map[string]bool)
	for _, entry := range frugal.Providers {
		spellings[entry.System] = true
		spellings[entry.ProviderName] = true
	}
	if len(constants) != len(spellings) {
		t.Fatalf("%d provider constants for %d registry spellings", len(constants), len(spellings))
	}
	for _, value := range constants {
		if !spellings[value] {
			t.Errorf("constant %q is not a registry spelling", value)
		}
	}
}

// TestProviderOperationConstantsMatchAcceptedSet guards the exported operation
// constants against drift from the runtime-accepted vocabulary.
func TestProviderOperationConstantsMatchAcceptedSet(t *testing.T) {
	constants := []string{
		frugal.OpChat,
		frugal.OpTextCompletion,
		frugal.OpEmbeddings,
		frugal.OpGenerateContent,
		frugal.OpExecuteTool,
		frugal.OpCreateAgent,
		frugal.OpInvokeAgent,
	}
	if !equalStrings(constants, frugal.OperationsOrdered) {
		t.Errorf("operation constants = %v, want %v", constants, frugal.OperationsOrdered)
	}
}

// TestUsageSignalVocabularies pins the three usage-signal label vocabularies
// to the literal cross-SDK lists (the Node and Python SDKs declare the same
// values in the same order). A change here is a wire-contract change and must
// land in all three SDKs and the server-side detectors together.
func TestUsageSignalVocabularies(t *testing.T) {
	wantFinish := [...]string{"stop", "length", "context_window", "tool_call", "refusal", "content_filter", "other"}
	if frugal.FinishReasons != wantFinish {
		t.Errorf("FinishReasons = %v, want %v", frugal.FinishReasons, wantFinish)
	}
	wantTiers := [...]string{"standard", "flex", "fast", "ultrafast", "batch", "other"}
	if frugal.ServiceTiers != wantTiers {
		t.Errorf("ServiceTiers = %v, want %v", frugal.ServiceTiers, wantTiers)
	}
	wantTTLs := [...]string{"5m", "1h", "30m", "12h", "unknown"}
	if frugal.CacheTTLs != wantTTLs {
		t.Errorf("CacheTTLs = %v, want %v", frugal.CacheTTLs, wantTTLs)
	}
}

// TestHistogramBucketBoundaries pins the explicit view boundaries shared with
// the Node and Python SDKs.
func TestHistogramBucketBoundaries(t *testing.T) {
	wantDuration := [...]float64{0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 7.5, 10, 15, 20, 30, 60}
	if frugal.OperationDurationBoundaries != wantDuration {
		t.Errorf("OperationDurationBoundaries = %v, want %v", frugal.OperationDurationBoundaries, wantDuration)
	}
	wantCap := [...]float64{0.1, 0.25, 0.5, 0.75, 0.9, 0.95, 0.98, 0.99, 1.0}
	if frugal.OutputCapUtilizationBoundaries != wantCap {
		t.Errorf("OutputCapUtilizationBoundaries = %v, want %v", frugal.OutputCapUtilizationBoundaries, wantCap)
	}
	wantTokens := [...]float64{
		1, 4, 16, 64, 256, 1024, 4096, 16384, 32768, 65536,
		100000, 131072, 200000, 272000, 524288, 1048576, 2097152,
	}
	if frugal.TokenUsageBoundaries != wantTokens {
		t.Errorf("TokenUsageBoundaries = %v, want %v", frugal.TokenUsageBoundaries, wantTokens)
	}
}
