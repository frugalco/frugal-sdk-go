// Canonical provider registry + sentinel normalization.
//
// gen_ai.system is the OpenTelemetry GenAI semantic-convention attribute that
// identifies the provider/platform a model runs on. OTel has since renamed it to
// gen_ai.provider.name, with a few new value spellings (e.g. vertex_ai →
// gcp.vertex_ai). Both attributes are dual-emitted: the legacy gen_ai.system
// value (unchanged for the providers Frugal already supported, so existing
// queries and historical series keep matching) plus the new gen_ai.provider.name
// value. Consumers migrate to the new attribute at their own pace; the old one
// is dropped afterward.
//
// Any value outside the well-known set is a bug (a typo like amazon-bedrock
// silently produces a series no query ever matches). Such values are coerced to
// the custom sentinel — a wrong label never reaches metrics — and surfaced once
// through the debug channel. Everything here is pure and never panics: the SDK
// is safe by construction.

package frugal

import (
	"fmt"
	"strings"
	"sync"
)

// ProviderEntry is a provider's legacy and current attribute spellings.
type ProviderEntry struct {
	// System is the legacy gen_ai.system value, kept for back-compat.
	System string
	// ProviderName is the current OTel gen_ai.provider.name value.
	ProviderName string
}

// Accepted provider values, both spellings. NormalizeProvider accepts either,
// so a strict caller can annotate with the legacy or the current form.
const (
	// ProviderOpenAI is OpenAI's first-party API.
	ProviderOpenAI = "openai"
	// ProviderAnthropic is Anthropic's first-party API.
	ProviderAnthropic = "anthropic"
	// ProviderAWSBedrock is Amazon Bedrock.
	ProviderAWSBedrock = "aws.bedrock"
	// ProviderVertexAI is the legacy spelling of Google Cloud Vertex AI.
	ProviderVertexAI = "vertex_ai"
	// ProviderGCPVertexAI is the current OTel spelling of Google Cloud Vertex AI.
	ProviderGCPVertexAI = "gcp.vertex_ai"
	// ProviderAzureOpenAI is the legacy spelling of Azure OpenAI.
	ProviderAzureOpenAI = "az.ai.openai"
	// ProviderAzureAIOpenAI is the current OTel spelling of Azure OpenAI.
	ProviderAzureAIOpenAI = "azure.ai.openai"
	// ProviderCohere is Cohere.
	ProviderCohere = "cohere"
	// ProviderMistralAI is Mistral AI.
	ProviderMistralAI = "mistral_ai"
	// ProviderDeepSeek is DeepSeek.
	ProviderDeepSeek = "deepseek"
	// ProviderGroq is Groq.
	ProviderGroq = "groq"
	// ProviderPerplexity is Perplexity.
	ProviderPerplexity = "perplexity"
	// ProviderXAI is xAI.
	ProviderXAI = "x_ai"
	// ProviderIBMWatsonxAI is IBM watsonx.ai.
	ProviderIBMWatsonxAI = "ibm.watsonx.ai"
	// ProviderGCPGemini is the Google Gemini API.
	ProviderGCPGemini = "gcp.gemini"
	// ProviderCustom is the sentinel for hand-instrumented calls with no
	// well-known provider, and the coercion target for unknown values.
	ProviderCustom = "custom"
)

// Accepted gen_ai.operation.name values.
const (
	// OpChat is a chat-completion call; the default when unspecified.
	OpChat = "chat"
	// OpTextCompletion is a legacy text-completion call.
	OpTextCompletion = "text_completion"
	// OpEmbeddings is an embedding call.
	OpEmbeddings = "embeddings"
	// OpGenerateContent is Gemini-style content generation.
	OpGenerateContent = "generate_content"
	// OpExecuteTool is a tool execution.
	OpExecuteTool = "execute_tool"
	// OpCreateAgent is an agent-creation call.
	OpCreateAgent = "create_agent"
	// OpInvokeAgent is an agent-invocation call.
	OpInvokeAgent = "invoke_agent"
	// OpOther is the sentinel for an operation outside the accepted set. It
	// parallels ProviderCustom so a typo lands in a distinguishable bucket
	// instead of corrupting the real chat series.
	OpOther = "other"
)

// Providers is the single source of truth for the provider registry. System
// preserves the spelling Frugal already emitted for the providers it
// historically supported (so existing dashboards and history keep matching);
// ProviderName is the current OTel spelling. For providers never emitted
// before, both columns carry the same OTel string.
//
// Treat this as read-only; mutating it corrupts normalization for the process.
var Providers = []ProviderEntry{
	{System: ProviderOpenAI, ProviderName: ProviderOpenAI},
	{System: ProviderAnthropic, ProviderName: ProviderAnthropic},
	{System: ProviderAWSBedrock, ProviderName: ProviderAWSBedrock},
	{System: ProviderVertexAI, ProviderName: ProviderGCPVertexAI},
	{System: ProviderAzureOpenAI, ProviderName: ProviderAzureAIOpenAI},
	{System: ProviderCohere, ProviderName: ProviderCohere},
	{System: ProviderMistralAI, ProviderName: ProviderMistralAI},
	{System: ProviderDeepSeek, ProviderName: ProviderDeepSeek},
	{System: ProviderGroq, ProviderName: ProviderGroq},
	{System: ProviderPerplexity, ProviderName: ProviderPerplexity},
	{System: ProviderXAI, ProviderName: ProviderXAI},
	{System: ProviderIBMWatsonxAI, ProviderName: ProviderIBMWatsonxAI},
	{System: ProviderGCPGemini, ProviderName: ProviderGCPGemini},
}

// operationsOrdered lists the operations accepted without warning. The order is
// shared with the Node and Python SDKs so all three emit an identical "use one
// of" diagnostic; operationSet is derived from it for O(1) membership.
var operationsOrdered = []string{
	OpChat,
	OpTextCompletion,
	OpEmbeddings,
	OpGenerateContent,
	OpExecuteTool,
	OpCreateAgent,
	OpInvokeAgent,
}

var (
	customEntry = ProviderEntry{System: ProviderCustom, ProviderName: ProviderCustom}

	// providerByValue indexes the registry under both spellings, so
	// NormalizeProvider stays O(1) instead of scanning on every call.
	providerByValue = func() map[string]ProviderEntry {
		byValue := make(map[string]ProviderEntry, len(Providers)*2)
		for _, entry := range Providers {
			byValue[entry.System] = entry
			byValue[entry.ProviderName] = entry
		}
		return byValue
	}()

	operationSet = func() map[string]struct{} {
		set := make(map[string]struct{}, len(operationsOrdered))
		for _, op := range operationsOrdered {
			set[op] = struct{}{}
		}
		return set
	}()
)

// maxTrackedInvalid bounds each warn-once channel: each distinct invalid
// provider/operation (or custom_label) value is surfaced once, but only this many distinct values
// are tracked, so a high-cardinality caller (e.g. a gateway labeling calls from
// request data) cannot grow the set without bound. Past the cap, further
// unknown values are coerced silently after a single generic notice.
//
// De-duplication is done here rather than through emitLogOnce so the cap is
// enforced in one place — and so every distinct typo is surfaced, not just the
// first one.
const maxTrackedInvalid = 32

// warnChannel is one independent bounded warn-once budget: its own tracked
// set and its own cap notice. Provider/operation values and custom_label values
// each get a channel, so a flood of one cannot silence warnings for the other.
type warnChannel struct {
	mu         sync.Mutex
	warned     map[string]struct{}
	capNoticed bool
	capMessage string
}

func newWarnChannel(capMessage string) *warnChannel {
	return &warnChannel{warned: make(map[string]struct{}), capMessage: capMessage}
}

// warnOnce emits message the first time key is seen, until the tracked set hits
// its cap. The decision is made under the lock; the emission happens outside it
// so a slow debug callback cannot serialize normalization.
func (c *warnChannel) warnOnce(key, message string) {
	var emit string
	c.mu.Lock()
	if _, seen := c.warned[key]; seen {
		c.mu.Unlock()
		return
	}
	if len(c.warned) >= maxTrackedInvalid {
		if c.capNoticed {
			c.mu.Unlock()
			return
		}
		c.capNoticed = true
		emit = c.capMessage
	} else {
		c.warned[key] = struct{}{}
		emit = message
	}
	c.mu.Unlock()

	emitLog(LevelWarn, emit, nil)
}

func (c *warnChannel) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.warned)
	c.capNoticed = false
}

var (
	invalidChannel = newWarnChannel(fmt.Sprintf(
		"frugal-metrics: %d+ distinct invalid provider/operation values seen; "+
			"further unknown values are coerced to the sentinel without an "+
			"individual warning.", maxTrackedInvalid))
	customLabelChannel = newWarnChannel(fmt.Sprintf(
		"frugal-metrics: %d+ distinct unlisted custom_label values seen; "+
			"further values are coerced to \"other\" without an "+
			"individual warning.", maxTrackedInvalid))
)

// warnInvalidOnce is the provider/operation warn-once channel.
func warnInvalidOnce(key, message string) { invalidChannel.warnOnce(key, message) }

// warnCustomLabelOnce is the custom_label warn-once channel, independent of
// the provider/operation budget.
func warnCustomLabelOnce(key, message string) { customLabelChannel.warnOnce(key, message) }

// resetProviderWarningsForTests clears both bounded warn-once channels.
func resetProviderWarningsForTests() {
	invalidChannel.reset()
	customLabelChannel.reset()
}

// NormalizeProvider resolves a caller-supplied provider string to its canonical
// {System, ProviderName} pair.
//
// Either spelling is accepted (legacy gen_ai.system or current
// gen_ai.provider.name). A value the customer registered through
// FRUGAL_CUSTOM_PROVIDERS passes through verbatim in both labels. Any other
// unknown value is coerced to the custom sentinel and reported once through the
// debug channel (bounded). An empty value, or an explicit "custom", resolves to
// the custom sentinel silently — that is the intended default. Never panics.
func NormalizeProvider(value string, customProviders []string) ProviderEntry {
	if value == "" || value == ProviderCustom {
		return customEntry
	}
	if entry, ok := providerByValue[value]; ok {
		return entry
	}
	// Customer-registered passthrough: no OTel mapping, so both labels carry the
	// raw name. The set is capped at config-load time, so cardinality stays bounded.
	for _, custom := range customProviders {
		if custom == value {
			return ProviderEntry{System: value, ProviderName: value}
		}
	}
	warnInvalidOnce(
		"provider:"+value,
		fmt.Sprintf(`unknown gen_ai provider %q -- coerced to "custom". Use a `+
			`well-known OpenTelemetry GenAI provider value (e.g. "aws.bedrock", `+
			`"vertex_ai", "anthropic", "openai"), or register it via `+
			`FRUGAL_CUSTOM_PROVIDERS.`, value),
	)
	return customEntry
}

// NormalizeOperation resolves a caller-supplied operation string.
//
// An empty value resolves to "chat" (the default). Accepted operations and an
// explicit "other" pass through unchanged. Anything else is coerced to the
// "other" sentinel — NOT to "chat", so a typo lands in a distinguishable bucket
// instead of inflating the real chat series — and reported once through the
// debug channel (bounded). Never panics.
func NormalizeOperation(value string) string {
	if value == "" {
		return OpChat
	}
	if value == OpOther {
		return value
	}
	if _, ok := operationSet[value]; ok {
		return value
	}
	warnInvalidOnce(
		"operation:"+value,
		fmt.Sprintf(`unknown gen_ai.operation.name %q -- coerced to "other". `+
			`Use one of: %s.`, value, strings.Join(operationsOrdered, ", ")),
	)
	return OpOther
}
