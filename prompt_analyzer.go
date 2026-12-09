// Lightweight per-request analyzer.
//
// It inspects the messages, system prompt, tools and response format of a
// request to derive low-cardinality signals for the AI cost-trap catalogue. It
// never emits raw request content: it produces statistics and (in-process-only)
// hashes that the instrument layer turns into metrics. The semantics are a port
// of the Python SDK's prompt_analyzer.py, cross-checked against the Node SDK's
// prompt-analyzer.ts.
//
// Go sees request content as arbitrary values (typed structs, provider SDK
// types, maps), so each field is snapshotted once into a generic JSON tree by
// buildPayload; every analysis below runs on that tree and so cannot race a
// caller that mutates its slices afterwards.
//
// Hashes and signatures never leave the process, so they only need to be stable
// within one process, not identical to the sibling SDKs'. The statistics
// (few-shot count and tokens, noise ratio, hint, mode, depth) and the sampling
// decision do match the siblings; golden vectors generated from the Python SDK
// pin them.

package frugal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Bounds for hashing a snapshot. The signature runs on 100% of calls, so its
// cost must not depend on payload size beyond the (unavoidable) snapshot itself:
// depth, node count and single-string length are each capped, and the signature
// stops at a byte budget. Past a cap the value degrades to a stable placeholder,
// so equal payloads still hash identically.
const (
	maxNormalizeDepth  = 64
	maxNormalizeNodes  = 10_000
	maxStringLeafBytes = 8 * 1024
	maxSignatureBytes  = 256 * 1024
	// dataURLProbeLimit is how much of a string's head is inspected for a base64
	// data URL prefix.
	dataURLProbeLimit = 128
	// sampleBucketMs is the sampling bucket width: one minute.
	sampleBucketMs = 60_000
)

// promptInput is the raw request content the analyzer is built from. It is the
// internal counterpart of the prompt fields on CallInfo: any field may be nil,
// and a field that cannot be JSON-encoded degrades to a placeholder.
type promptInput struct {
	Messages       any
	System         any
	Tools          any
	ResponseFormat any
	// MaxTokens is the output cap; zero means none was declared.
	MaxTokens int
	// PreviousResponseID is the OpenAI Responses API stateful-mode handle.
	PreviousResponseID string
}

// requestPayload is the normalized snapshot of a request: each field is a
// generic JSON tree (nil, bool, json.Number, string, []any, map[string]any).
// A nil field is absent.
type requestPayload struct {
	messages       any
	system         any
	tools          any
	responseFormat any
	maxTokens      int
	previousRespID string
}

// analysisResult is what analyzeRequest derives from a payload. Hashes are
// empty strings when the block is absent; the pointer fields are nil when the
// statistic does not apply.
type analysisResult struct {
	systemHash           string
	userHash             string
	toolsHash            string
	schemaHash           string
	fewShotCount         *int
	fewShotTokens        *int
	noiseRatio           *float64
	structuredOutputHint bool
}

// buildPayload snapshots in into a requestPayload. It returns a nil payload
// when none of Messages, System, Tools or ResponseFormat is set (MaxTokens and
// PreviousResponseID alone do not create one). degraded reports that at least
// one field could not be encoded and was replaced by a placeholder, which the
// caller counts as a call_shape failure. It never panics.
func buildPayload(in promptInput) (payload *requestPayload, degraded bool) {
	defer func() {
		if recover() != nil {
			payload, degraded = nil, true
		}
	}()
	p := &requestPayload{maxTokens: in.MaxTokens, previousRespID: in.PreviousResponseID}
	fields := []struct {
		src any
		dst *any
	}{
		{in.Messages, &p.messages},
		{in.System, &p.system},
		{in.Tools, &p.tools},
		{in.ResponseFormat, &p.responseFormat},
	}
	for _, f := range fields {
		tree, ok := normalizeField(f.src)
		*f.dst = tree
		if !ok {
			degraded = true
		}
	}
	if !degraded && p.messages == nil && p.system == nil && p.tools == nil && p.responseFormat == nil {
		return nil, false
	}
	return p, degraded
}

// degradedPlaceholder is the tree a field that could not be encoded becomes. It
// hashes like the string it holds but is ignored by the statistics.
type degradedPlaceholder string

// normalizeField converts one request field into a generic JSON tree: it is
// encoded with encoding/json (which honors the provider SDK types' MarshalJSON
// and struct tags) and decoded again with numbers preserved. A value that fails
// to encode, panics while encoding, or is cyclic becomes a stable
// "<unmarshalable:TYPE>" degradedPlaceholder and ok is false. A JSON null (such
// as a typed nil slice or pointer) becomes nil, an absent field.
//
// Encoding and decoding are O(size of the input); json.Marshal cannot be bounded
// from outside. The depth, node and string caps apply when the tree is hashed.
func normalizeField(value any) (tree any, ok bool) {
	if value == nil {
		return nil, true
	}
	placeholder := fmt.Sprintf("<unmarshalable:%T>", value)
	defer func() {
		if recover() != nil {
			tree, ok = degradedPlaceholder(placeholder), false
		}
	}()
	encoded, err := json.Marshal(value)
	if err != nil {
		return degradedPlaceholder(placeholder), false
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var out any
	if err := decoder.Decode(&out); err != nil {
		return degradedPlaceholder(placeholder), false
	}
	return out, true
}

// guarded runs fn and returns fallback if it panics, mirroring the siblings'
// safe helper: an analyzer failure means "absent", never a failed call.
func guarded[T any](fn func() T, fallback T) (out T) {
	defer func() {
		if recover() != nil {
			out = fallback
		}
	}()
	return fn()
}

// analyzeRequest derives every statistic and block hash from a payload. Each
// one runs under its own recover, so one failing derivation leaves the others
// intact.
func analyzeRequest(p *requestPayload) analysisResult {
	if p == nil {
		return analysisResult{}
	}
	text := guarded(func() string { return collectText(p) }, "")
	return analysisResult{
		systemHash:           guarded(func() string { return hashSystemBlock(p) }, ""),
		userHash:             guarded(func() string { return hashUserBlock(p) }, ""),
		toolsHash:            guarded(func() string { return hashJSON(p.tools) }, ""),
		schemaHash:           guarded(func() string { return hashJSON(p.responseFormat) }, ""),
		fewShotCount:         guarded(func() *int { return fewShotCount(p) }, nil),
		fewShotTokens:        guarded(func() *int { return fewShotTokens(p) }, nil),
		noiseRatio:           guarded(func() *float64 { return noiseRatio(text) }, nil),
		structuredOutputHint: guarded(func() bool { return structuredOutputHint(p, text) }, false),
	}
}

// structuredOutputMode classifies the request's structured-output mode: a
// non-empty tools array wins, then response_format.type, else none.
func structuredOutputMode(p *requestPayload) string {
	if p == nil {
		return StructuredOutputNone
	}
	if tools, ok := p.tools.([]any); ok && len(tools) > 0 {
		return StructuredOutputTools
	}
	switch attr(p.responseFormat, "type") {
	case StructuredOutputJSONObject:
		return StructuredOutputJSONObject
	case StructuredOutputJSONSchema:
		return StructuredOutputJSONSchema
	}
	return StructuredOutputNone
}

// attr reads a key from a map node; anything else (including nil) yields nil.
func attr(node any, name string) any {
	if m, ok := node.(map[string]any); ok {
		return m[name]
	}
	return nil
}

// --- hashing ---------------------------------------------------------------

// dataURLBase64 matches the head of a base64 data URL. OpenAI embeds images as
// data: URLs; like raw bytes they contribute type and length only.
var dataURLBase64 = regexp.MustCompile(`^data:([^;,]{0,64});base64,`)

// canonWriter streams canonical JSON (sorted keys, bounded depth, node count and
// string length) into a hash under an optional byte budget.
type canonWriter struct {
	digest hash.Hash
	// remaining is the byte budget; negative means unlimited.
	remaining int
	nodes     int
}

func newCanonWriter(digest hash.Hash, budget int) *canonWriter {
	return &canonWriter{digest: digest, remaining: budget, nodes: maxNormalizeNodes}
}

// emit feeds data to the digest. It returns false once the budget is exhausted,
// after folding in the truncation marker.
func (c *canonWriter) emit(data string) bool {
	if c.remaining < 0 {
		c.digest.Write([]byte(data))
		return true
	}
	if len(data) >= c.remaining {
		c.digest.Write([]byte(data[:c.remaining]))
		c.digest.Write([]byte("<truncated>"))
		c.remaining = 0
		return false
	}
	c.digest.Write([]byte(data))
	c.remaining -= len(data)
	return true
}

func (c *canonWriter) emitString(s string) bool {
	encoded, err := json.Marshal(s)
	if err != nil {
		encoded = []byte(`"<unencodable>"`)
	}
	return c.emit(string(encoded))
}

// value writes one tree node; false means the budget ran out and the walk must
// stop.
func (c *canonWriter) value(v any, depth int) bool {
	if c.nodes <= 0 {
		return c.emitString("<max-nodes>")
	}
	c.nodes--
	switch t := v.(type) {
	case nil:
		return c.emit("null")
	case bool:
		return c.emit(strconv.FormatBool(t))
	case json.Number:
		return c.emit(t.String())
	case string:
		return c.emitString(boundString(t))
	case degradedPlaceholder:
		return c.emitString(string(t))
	}
	if depth >= maxNormalizeDepth {
		return c.emitString("<maxdepth>")
	}
	switch t := v.(type) {
	case []any:
		if !c.emit("[") {
			return false
		}
		for i, item := range t {
			if i > 0 && !c.emit(",") {
				return false
			}
			if c.nodes <= 0 {
				// One marker stands in for the rest, so a huge array costs O(1)
				// past the node budget.
				if !c.emitString("<max-nodes>") {
					return false
				}
				break
			}
			if !c.value(item, depth+1) {
				return false
			}
		}
		return c.emit("]")
	case map[string]any:
		_, hasData := t["data"].(string)
		base64Data := hasData && t["type"] == "base64"
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !c.emit("{") {
			return false
		}
		for i, k := range keys {
			if i > 0 && !c.emit(",") {
				return false
			}
			if !c.emitString(k) || !c.emit(":") {
				return false
			}
			if base64Data && k == "data" {
				// Anthropic base64 source block: keep the shape and media type,
				// replace the payload with its length.
				if !c.emitString("<base64:" + strconv.Itoa(len(t[k].(string))) + ">") {
					return false
				}
				continue
			}
			if c.nodes <= 0 {
				if !c.emitString("<max-nodes>") {
					return false
				}
				break
			}
			if !c.value(t[k], depth+1) {
				return false
			}
		}
		return c.emit("}")
	}
	return c.emitString("<unsupported>")
}

// boundString caps a string leaf: a base64 data URL reduces to its media type
// and length, and anything over the leaf cap contributes its head plus its total
// length, so equal prefixes of different lengths still differ.
func boundString(s string) string {
	if strings.HasPrefix(s, "data:") {
		head := s
		if len(head) > dataURLProbeLimit {
			head = head[:dataURLProbeLimit]
		}
		if m := dataURLBase64.FindStringSubmatch(head); m != nil {
			return "<data-url:" + m[1] + ":" + strconv.Itoa(len(s)) + ">"
		}
	}
	if len(s) > maxStringLeafBytes {
		cut := maxStringLeafBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut] + "<str:" + strconv.Itoa(len(s)) + ">"
	}
	return s
}

func sha256Hex(digest hash.Hash) string {
	return hex.EncodeToString(digest.Sum(nil))
}

// hashJSON is the SHA-256 of a tree's canonical JSON; absent values hash to "".
func hashJSON(value any) string {
	if value == nil {
		return ""
	}
	if _, bad := value.(degradedPlaceholder); bad {
		return ""
	}
	digest := sha256.New()
	newCanonWriter(digest, -1).value(value, 0)
	return sha256Hex(digest)
}

// hashSystemBlock hashes the top-level system prompt plus the content of every
// system-role message; "" when there is neither.
func hashSystemBlock(p *requestPayload) string {
	if _, bad := p.system.(degradedPlaceholder); bad {
		return ""
	}
	var blocks []any
	if p.system != nil {
		blocks = append(blocks, p.system)
	}
	if msgs, ok := p.messages.([]any); ok {
		for _, m := range msgs {
			if attr(m, "role") == "system" {
				blocks = append(blocks, attr(m, "content"))
			}
		}
	}
	if len(blocks) == 0 {
		return ""
	}
	return hashJSON(blocks)
}

// hashUserBlock hashes the content of every user-role message; "" when there
// are none or messages is not a list.
func hashUserBlock(p *requestPayload) string {
	msgs, ok := p.messages.([]any)
	if !ok {
		return ""
	}
	var blocks []any
	for _, m := range msgs {
		if attr(m, "role") == "user" {
			blocks = append(blocks, attr(m, "content"))
		}
	}
	if len(blocks) == 0 {
		return ""
	}
	return hashJSON(blocks)
}

// --- structural counts -----------------------------------------------------

// historyDepth is the message count; ok is false when messages is not a list.
func historyDepth(p *requestPayload) (depth int, ok bool) {
	if p == nil {
		return 0, false
	}
	msgs, isList := p.messages.([]any)
	if !isList {
		return 0, false
	}
	return len(msgs), true
}

// fewShotSpan identifies the few-shot example messages shared by the count and
// the token size, so both derive from one traversal and cannot drift. It returns
// the example messages (empty for zero pairs, a valid count of 0) and ok=false
// for shapes that are not a single-turn few-shot prompt: not a list, no final
// user turn, or any tool turn (a real conversation).
func fewShotSpan(p *requestPayload) (span []any, ok bool) {
	all, isList := p.messages.([]any)
	if !isList {
		return nil, false
	}
	msgs := make([]any, 0, len(all))
	for _, m := range all {
		if m != nil {
			msgs = append(msgs, m)
		}
	}
	if len(msgs) == 0 || attr(msgs[len(msgs)-1], "role") != "user" {
		return nil, false
	}
	for _, m := range msgs {
		if attr(m, "role") == "tool" {
			return nil, false
		}
		if calls, isCalls := attr(m, "tool_calls").([]any); isCalls && len(calls) > 0 {
			return nil, false
		}
	}
	i := 0
	for i < len(msgs) && attr(msgs[i], "role") == "system" {
		i++
	}
	span = []any{}
	last := len(msgs) - 1
	for i+1 < last {
		if attr(msgs[i], "role") == "user" && attr(msgs[i+1], "role") == "assistant" {
			span = append(span, msgs[i], msgs[i+1])
			i += 2
		} else {
			break
		}
	}
	return span, true
}

func fewShotCount(p *requestPayload) *int {
	span, ok := fewShotSpan(p)
	if !ok {
		return nil
	}
	n := len(span) / 2
	return &n
}

// fewShotTokens is the token size of the few-shot example block: the same span
// as fewShotCount, so the two are always reported together or not at all.
func fewShotTokens(p *requestPayload) *int {
	span, ok := fewShotSpan(p)
	if !ok {
		return nil
	}
	n := estimateTokens(messagesText(span))
	return &n
}

// estimateTokens approximates the token count as ceil(code points / 4), with no
// tokenizer dependency. Code points, not bytes or UTF-16 units, as in Python.
func estimateTokens(text string) int {
	return (utf8.RuneCountInString(text) + 3) / 4
}

// messageTexts appends the text content of one message: a string content, or
// the text of each content part.
func messageTexts(parts []string, m any) []string {
	switch content := attr(m, "content").(type) {
	case string:
		parts = append(parts, content)
	case []any:
		for _, c := range content {
			if text, ok := attr(c, "text").(string); ok {
				parts = append(parts, text)
			}
		}
	}
	return parts
}

// messagesText extracts the text content of a message list.
func messagesText(messages []any) string {
	var parts []string
	for _, m := range messages {
		parts = messageTexts(parts, m)
	}
	return strings.Join(parts, "\n")
}

// --- request signature -----------------------------------------------------

// requestSignature is a canonical hash of the request fields that determine the
// response: model, system, messages, tools, response format and max tokens, plus
// the previous response id for stateful calls, with the call site folded in so a
// shared duplicate filter never merges distinct sites' requests. Sampling
// parameters are deliberately not captured. Object keys are sorted; list order
// is preserved. It returns "" when there is no messages list. The call site,
// model and message count are hashed unbudgeted; the other fields, the last
// message and the whole message list each get their own byte and node budget,
// so neither an oversized head nor a long history past the budget can hide an
// appended turn. A panic reaches preparePrompt, which reports it.
func requestSignature(p *requestPayload, model, callSiteID string) string {
	if p == nil {
		return ""
	}
	msgs, ok := p.messages.([]any)
	if !ok {
		return ""
	}
	head := map[string]any{
		"system":         p.system,
		"tools":          p.tools,
		"responseFormat": p.responseFormat,
		"maxTokens":      nil,
	}
	if p.maxTokens != 0 {
		head["maxTokens"] = json.Number(strconv.Itoa(p.maxTokens))
	}
	if p.previousRespID != "" {
		head["previousResponseId"] = p.previousRespID
	}
	digest := sha256.New()
	newCanonWriter(digest, -1).value(map[string]any{
		"site":         callSiteID,
		"model":        model,
		"messageCount": json.Number(strconv.Itoa(len(msgs))),
	}, 0)
	newCanonWriter(digest, maxSignatureBytes).value(head, 0)
	if len(msgs) > 0 {
		newCanonWriter(digest, maxSignatureBytes).value(msgs[len(msgs)-1], 0)
	}
	newCanonWriter(digest, maxSignatureBytes).value(msgs, 0)
	return sha256Hex(digest)
}

// --- noise ratio -----------------------------------------------------------

// pyWhitespace is the class of characters Python's \s matches in a str pattern
// (Unicode whitespace). RE2's \s is ASCII-only, so the class is spelled out; it
// is what lets the Go statistics match the Python SDK on non-ASCII text.
const pyWhitespace = `\t-\r\x{1c}-\x{1f} \x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`

// isPyWhitespace reports whether r is in the pyWhitespace class.
func isPyWhitespace(r rune) bool {
	switch {
	case r >= '\t' && r <= '\r', r >= 0x1c && r <= 0x1f, r >= 0x2000 && r <= 0x200a:
		return true
	}
	switch r {
	case ' ', 0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return false
}

// htmlTagNoise is the rune count of the leftmost non-overlapping matches of
// `<[^>]+>`, in one linear pass.
func htmlTagNoise(text string) int {
	noise := 0
	for i := 0; i < len(text); {
		if text[i] != '<' || i+1 >= len(text) || text[i+1] == '>' {
			i++
			continue
		}
		end := strings.IndexByte(text[i+2:], '>')
		if end < 0 {
			break
		}
		end += i + 3
		noise += utf8.RuneCountInString(text[i:end])
		i = end
	}
	return noise
}

func isBase64Byte(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '+' || b == '/'
}

// base64RunNoise is the length of the leftmost non-overlapping matches of
// `[A-Za-z0-9+/]{40,}={0,2}`, in one linear pass.
func base64RunNoise(text string) int {
	noise := 0
	for i := 0; i < len(text); {
		if !isBase64Byte(text[i]) {
			i++
			continue
		}
		j := i
		for j < len(text) && isBase64Byte(text[j]) {
			j++
		}
		if j-i >= 40 {
			for pad := 0; pad < 2 && j < len(text) && text[j] == '='; pad++ {
				j++
			}
			noise += j - i
		}
		i = j
	}
	return noise
}

// whitespaceRunNoise is the rune count of the runs of four or more pyWhitespace
// runes, in one linear pass.
func whitespaceRunNoise(text string) int {
	noise, run := 0, 0
	for _, r := range text {
		if isPyWhitespace(r) {
			run++
			continue
		}
		if run >= 4 {
			noise += run
		}
		run = 0
	}
	if run >= 4 {
		noise += run
	}
	return noise
}

// noiseRatio is the share of text made of HTML tags, base64 runs and whitespace
// runs, capped at 1 (the classes can overlap). nil when there is no text.
func noiseRatio(text string) *float64 {
	if text == "" {
		return nil
	}
	noise := htmlTagNoise(text) + base64RunNoise(text) + whitespaceRunNoise(text)
	ratio := float64(noise) / float64(utf8.RuneCountInString(text))
	if ratio > 1 {
		ratio = 1
	}
	return &ratio
}

// collectText joins the string system prompt and every message's text content
// with newlines.
func collectText(p *requestPayload) string {
	var parts []string
	if system, ok := p.system.(string); ok {
		parts = append(parts, system)
	}
	if msgs, ok := p.messages.([]any); ok {
		for _, m := range msgs {
			if m == nil {
				continue
			}
			parts = messageTexts(parts, m)
		}
	}
	return strings.Join(parts, "\n")
}

// --- structured output hint ------------------------------------------------

var structuredHintREs = []*regexp.Regexp{
	regexp.MustCompile(`(?i)format[` + pyWhitespace + `]+as[` + pyWhitespace + `]+JSON`),
	regexp.MustCompile(`(?i)return[` + pyWhitespace + `]+a[` + pyWhitespace + `]+(JSON[` + pyWhitespace + `]+)?(list|array|object)`),
	regexp.MustCompile(`(?i)respond[` + pyWhitespace + `]+with[` + pyWhitespace + `]+a[` + pyWhitespace + `]+JSON`),
	regexp.MustCompile(`(?i)output[` + pyWhitespace + `]+(must[` + pyWhitespace + `]+be|should[` + pyWhitespace + `]+be|in)[` + pyWhitespace + `]+JSON`),
}

// structuredOutputHint reports whether the text asks for JSON although the
// request declares neither tools nor a response_format type. A field that
// degraded to a placeholder counts as declared.
func structuredOutputHint(p *requestPayload, text string) bool {
	if tools, ok := p.tools.([]any); ok && len(tools) > 0 {
		return false
	}
	if _, bad := p.tools.(degradedPlaceholder); bad {
		return false
	}
	if _, bad := p.responseFormat.(degradedPlaceholder); bad {
		return false
	}
	if attr(p.responseFormat, "type") != nil {
		return false
	}
	if text == "" {
		return false
	}
	for _, re := range structuredHintREs {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// --- sampling --------------------------------------------------------------

// shouldSample is the deterministic per-(call site, minute) sampling decision:
// an FNV-1a style 32-bit hash over the UTF-8 bytes of "<id>:<minute bucket>",
// compared with the rate. It matches the Python SDK byte for byte (and the Node
// SDK for ASCII ids).
func shouldSample(callSiteID string, rate float64, nowMs int64) bool {
	if rate >= 1 {
		return true
	}
	if rate <= 0 {
		return false
	}
	bucket := nowMs / sampleBucketMs
	if nowMs%sampleBucketMs < 0 {
		bucket--
	}
	key := callSiteID + ":" + strconv.FormatInt(bucket, 10)
	h := uint32(0x811C9DC5)
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h = h + (h << 1) + (h << 4) + (h << 7) + (h << 8) + (h << 24)
	}
	return float64(h)/0xFFFFFFFF < rate
}
