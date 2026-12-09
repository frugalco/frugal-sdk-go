package frugal_test

// Prompt analyzer tests.
//
// The table-driven cases port the Node SDK's tests/prompt-analyzer.test.ts and
// are cross-checked against the Python SDK's test_prompt_analyzer.py and
// test_wrap_openai_analyzer.py; the Go-specific cases cover typed structs,
// failing and panicking json.Marshalers, cyclic pointers, huge strings, base64
// payloads, very long histories and key-order independence.
//
// TestPromptAnalyzerGoldenVectors checks Go against
// testdata/prompt_analyzer_vectors.json, which was generated ONCE by running the
// Python SDK's analyzer functions (Python is the reference for Unicode: rune
// counts and a Unicode whitespace class). To regenerate, from the repository
// root:
//
//	env PYTHONPATH=<python-sdk>/src python3 -I testdata/gen_prompt_vectors.py \
//	    <python-sdk>/src testdata/prompt_analyzer_vectors.json
//
// where <python-sdk> is a checkout of the Python SDK. The generator loads
// prompt_analyzer.py through a stub package, so OpenTelemetry need not be
// installed. Regenerating is only needed when the sibling analyzer's semantics
// change.

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	frugal "github.com/frugalco/frugal-sdk-go"
)

type obj = map[string]any

func msg(role, content string) obj { return obj{"role": role, "content": content} }

func intVal(t *testing.T, p *int) int {
	t.Helper()
	if p == nil {
		t.Fatal("got nil, want a value")
	}
	return *p
}

func analyze(messages ...obj) frugal.AnalysisForTests {
	list := make([]any, len(messages))
	for i, m := range messages {
		list[i] = m
	}
	return frugal.AnalyzeForTests(frugal.PromptInput{Messages: list})
}

func sig(in frugal.PromptInput) string {
	return frugal.RequestSignatureForTests(in, "gpt-4o", "src/handler.go:ask")
}

func userMessages(content string) frugal.PromptInput {
	return frugal.PromptInput{Messages: []any{msg("user", content)}}
}

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestPromptAnalyzerEmptyPayload(t *testing.T) {
	r := frugal.AnalyzeForTests(frugal.PromptInput{})
	if r.Present || r.Degraded {
		t.Errorf("Present/Degraded = %v/%v, want false/false", r.Present, r.Degraded)
	}
	if r.SystemHash != "" || r.UserHash != "" || r.ToolsHash != "" || r.SchemaHash != "" {
		t.Errorf("hashes = %+v, want all empty", r)
	}
	if r.FewShotCount != nil || r.FewShotTokens != nil || r.NoiseRatio != nil {
		t.Errorf("stats = %+v, want all nil", r)
	}
	if r.StructuredOutputHint || r.Mode != frugal.StructuredOutputNone || r.HasHistoryDepth {
		t.Errorf("hint/mode/depth = %v/%q/%v", r.StructuredOutputHint, r.Mode, r.HasHistoryDepth)
	}
}

func TestPromptAnalyzerMaxTokensAloneCreatesNoPayload(t *testing.T) {
	r := frugal.AnalyzeForTests(frugal.PromptInput{MaxTokens: 100, PreviousResponseID: "resp_1"})
	if r.Present {
		t.Error("MaxTokens/PreviousResponseID alone must not create a payload")
	}
}

func TestPromptAnalyzerHashing(t *testing.T) {
	base := analyze(msg("system", "You are helpful."), msg("user", "Hi."))
	t.Run("deterministic across calls", func(t *testing.T) {
		again := analyze(msg("system", "You are helpful."), msg("user", "Hi."))
		if base.SystemHash == "" || base.SystemHash != again.SystemHash || base.UserHash != again.UserHash {
			t.Errorf("hashes differ across identical payloads: %+v vs %+v", base, again)
		}
	})
	t.Run("differ when a block differs", func(t *testing.T) {
		other := analyze(msg("system", "You are helpful as of 2026-01-01."), msg("user", "Hi."))
		if other.SystemHash == base.SystemHash {
			t.Error("system hash did not change with the system content")
		}
		if other.UserHash != base.UserHash {
			t.Error("user hash changed although the user content did not")
		}
	})
	t.Run("top-level system prompt feeds the system hash", func(t *testing.T) {
		r := frugal.AnalyzeForTests(frugal.PromptInput{
			System:   "You are helpful.",
			Messages: []any{msg("user", "Hi.")},
		})
		if r.SystemHash == "" || r.UserHash == "" {
			t.Errorf("hashes = %q/%q, want both set", r.SystemHash, r.UserHash)
		}
	})
	t.Run("tools and schema hash independently of messages", func(t *testing.T) {
		with := func(tools, format any) frugal.AnalysisForTests {
			return frugal.AnalyzeForTests(frugal.PromptInput{
				Messages: []any{msg("user", "Hi")}, Tools: tools, ResponseFormat: format,
			})
		}
		a := with([]any{obj{"name": "x"}}, obj{"type": "json_object"})
		b := with([]any{obj{"name": "y"}}, obj{"type": "json_schema"})
		if a.ToolsHash == "" || a.ToolsHash == b.ToolsHash {
			t.Error("tools hash must be set and vary with tools")
		}
		if a.SchemaHash == "" || a.SchemaHash == b.SchemaHash {
			t.Error("schema hash must be set and vary with the response format")
		}
		if a.UserHash != b.UserHash {
			t.Error("user hash must not depend on tools or schema")
		}
	})
	t.Run("user block absent without user messages", func(t *testing.T) {
		if r := analyze(msg("assistant", "x")); r.UserHash != "" || r.SystemHash != "" {
			t.Errorf("hashes = %q/%q, want empty", r.UserHash, r.SystemHash)
		}
	})
}

func TestPromptAnalyzerFewShot(t *testing.T) {
	forty := strings.Repeat("x", 40)
	tests := []struct {
		name       string
		messages   []obj
		wantCount  int
		wantTokens int
		wantNil    bool
	}{
		{
			name: "counts pairs preceding the final user",
			messages: []obj{
				msg("system", "Be helpful."), msg("user", "Q1"), msg("assistant", "A1"),
				msg("user", "Q2"), msg("assistant", "A2"), msg("user", "Q3"),
			},
			wantCount: 2, wantTokens: 3,
		},
		{
			name: "sizes the example block in tokens",
			messages: []obj{
				msg("system", "Be helpful."), msg("user", forty), msg("assistant", forty),
				msg("user", forty), msg("assistant", forty), msg("user", "the real question"),
			},
			wantCount: 2, wantTokens: 41,
		},
		{
			name:      "zero pairs is a count of zero, not absent",
			messages:  []obj{msg("system", "Be helpful."), msg("user", "just one question")},
			wantCount: 0, wantTokens: 0,
		},
		{
			name: "tool turns mean a real conversation",
			messages: []obj{
				msg("user", "Q1"),
				{"role": "assistant", "content": "A1", "tool_calls": []any{obj{"id": "t1"}}},
				msg("tool", "result"), msg("user", "Q2"),
			},
			wantNil: true,
		},
		{
			name:     "not ending on a user turn",
			messages: []obj{msg("user", "Q1"), msg("assistant", "A1")},
			wantNil:  true,
		},
		{
			name: "content-block arrays",
			messages: []obj{
				{"role": "user", "content": []any{obj{"type": "text", "text": "Great product, love it!"}}},
				{"role": "assistant", "content": []any{obj{"type": "text", "text": "positive"}}},
				{"role": "user", "content": []any{obj{"type": "text", "text": "Classify this new review."}}},
			},
			wantCount: 1, wantTokens: 8,
		},
		{
			name: "an empty tool_calls list is not a tool turn",
			messages: []obj{
				msg("user", "a"), {"role": "assistant", "content": "b", "tool_calls": []any{}}, msg("user", "c"),
			},
			wantCount: 1, wantTokens: 1,
		},
		{
			name:      "a broken pair chain stops counting",
			messages:  []obj{msg("user", "a"), msg("assistant", "b"), msg("user", "c"), msg("user", "d"), msg("user", "e")},
			wantCount: 1, wantTokens: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := analyze(tt.messages...)
			if tt.wantNil {
				if r.FewShotCount != nil || r.FewShotTokens != nil {
					t.Errorf("count/tokens = %v/%v, want nil/nil", r.FewShotCount, r.FewShotTokens)
				}
				return
			}
			if got := intVal(t, r.FewShotCount); got != tt.wantCount {
				t.Errorf("few_shot_count = %d, want %d", got, tt.wantCount)
			}
			if got := intVal(t, r.FewShotTokens); got != tt.wantTokens {
				t.Errorf("few_shot_tokens = %d, want %d", got, tt.wantTokens)
			}
		})
	}
	t.Run("null message entries are skipped", func(t *testing.T) {
		r := frugal.AnalyzeForTests(frugal.PromptInput{Messages: []any{
			nil, msg("user", "a"), nil, msg("assistant", "b"), msg("user", "c"),
		}})
		if got := intVal(t, r.FewShotCount); got != 1 {
			t.Errorf("few_shot_count = %d, want 1", got)
		}
	})
}

func TestPromptAnalyzerNoiseRatio(t *testing.T) {
	ratio := func(t *testing.T, in frugal.PromptInput) float64 {
		t.Helper()
		r := frugal.AnalyzeForTests(in).NoiseRatio
		if r == nil {
			t.Fatal("noise ratio is nil")
		}
		return *r
	}
	t.Run("HTML-heavy payloads", func(t *testing.T) {
		got := ratio(t, userMessages("<div><p>"+strings.Repeat("x", 20)+"</p></div>"))
		if got <= 0 || got > 1 {
			t.Errorf("noise ratio = %v, want in (0, 1]", got)
		}
	})
	t.Run("clean prose is zero", func(t *testing.T) {
		got := ratio(t, userMessages("Please summarise the latest quarterly earnings report in two paragraphs."))
		if got != 0 {
			t.Errorf("noise ratio = %v, want 0", got)
		}
	})
	t.Run("absent for empty text", func(t *testing.T) {
		if r := frugal.AnalyzeForTests(userMessages("")); r.NoiseRatio != nil {
			t.Errorf("noise ratio = %v, want nil", *r.NoiseRatio)
		}
	})
	t.Run("capped at one when classes overlap", func(t *testing.T) {
		if got := ratio(t, userMessages("<"+strings.Repeat(" ", 10)+">")); got > 1 {
			t.Errorf("noise ratio = %v, want <= 1", got)
		}
	})
	t.Run("counts code points, not bytes", func(t *testing.T) {
		// 4 runes of noise ("<b>" is 3, plus none) over 8 runes of text.
		got := ratio(t, userMessages("\U0001F600\U0001F600<b>\U0001F600\U0001F600\U0001F600"))
		if math.Abs(got-3.0/8.0) > 1e-12 {
			t.Errorf("noise ratio = %v, want %v", got, 3.0/8.0)
		}
	})
	t.Run("a Unicode whitespace run is noise (RE2 backslash-s is ASCII-only)", func(t *testing.T) {
		got := ratio(t, userMessages("a    b"))
		if math.Abs(got-4.0/6.0) > 1e-12 {
			t.Errorf("noise ratio = %v, want %v", got, 4.0/6.0)
		}
	})
	t.Run("zero-width space is not whitespace", func(t *testing.T) {
		if got := ratio(t, userMessages("a​​​​b")); got != 0 {
			t.Errorf("noise ratio = %v, want 0", got)
		}
	})
	t.Run("system prompt counts as text", func(t *testing.T) {
		got := ratio(t, frugal.PromptInput{System: "<i>sys</i>", Messages: []any{msg("user", "x")}})
		if got <= 0 {
			t.Errorf("noise ratio = %v, want > 0", got)
		}
	})
}

func TestPromptAnalyzerStructuredOutputHint(t *testing.T) {
	askJSON := "Please return a JSON object with fields name and age."
	tests := []struct {
		name string
		in   frugal.PromptInput
		want bool
	}{
		{"prompt asks for JSON without a response format", userMessages(askJSON), true},
		{"response_format type set", frugal.PromptInput{
			Messages: []any{msg("user", "Return a JSON object.")}, ResponseFormat: obj{"type": "json_object"},
		}, false},
		{"tools present", frugal.PromptInput{
			Messages: []any{msg("user", "Return a JSON object.")}, Tools: []any{obj{"name": "get_weather"}},
		}, false},
		{"empty tools do not suppress the hint", frugal.PromptInput{
			Messages: []any{msg("user", "Return a JSON object.")}, Tools: []any{},
		}, true},
		{"response format without a type does not suppress it", frugal.PromptInput{
			Messages: []any{msg("user", "Return a JSON object.")}, ResponseFormat: obj{"strict": true},
		}, true},
		{"hint in the system prompt", frugal.PromptInput{
			System: "You must format as JSON.", Messages: []any{msg("user", "hi")},
		}, true},
		{"case-insensitive", userMessages("RESPOND WITH A json payload"), true},
		{"Unicode whitespace between words", userMessages("format as JSON"), true},
		{"output in JSON", userMessages("The output must be JSON."), true},
		{"no hint", userMessages("no hint at all"), false},
		{"no text", userMessages(""), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := frugal.AnalyzeForTests(tt.in).StructuredOutputHint; got != tt.want {
				t.Errorf("hint = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPromptAnalyzerStructuredOutputMode(t *testing.T) {
	tests := []struct {
		name string
		in   frugal.PromptInput
		want string
	}{
		{"non-empty tools", frugal.PromptInput{Tools: []any{obj{"name": "x"}}}, frugal.StructuredOutputTools},
		{"json_schema", frugal.PromptInput{ResponseFormat: obj{"type": "json_schema"}}, frugal.StructuredOutputJSONSchema},
		{"json_object", frugal.PromptInput{ResponseFormat: obj{"type": "json_object"}}, frugal.StructuredOutputJSONObject},
		{"nothing", frugal.PromptInput{}, frugal.StructuredOutputNone},
		{"empty tools", frugal.PromptInput{Tools: []any{}}, frugal.StructuredOutputNone},
		{"tools not a list", frugal.PromptInput{Tools: obj{"name": "x"}}, frugal.StructuredOutputNone},
		{"unknown type", frugal.PromptInput{ResponseFormat: obj{"type": "text"}}, frugal.StructuredOutputNone},
		{"response format not an object", frugal.PromptInput{ResponseFormat: "json_object"}, frugal.StructuredOutputNone},
		{"tools beat response format", frugal.PromptInput{
			Tools: []any{obj{"name": "x"}}, ResponseFormat: obj{"type": "json_schema"},
		}, frugal.StructuredOutputTools},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := frugal.AnalyzeForTests(tt.in).Mode; got != tt.want {
				t.Errorf("mode = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPromptAnalyzerHistoryDepth(t *testing.T) {
	tests := []struct {
		name     string
		messages any
		want     int
		wantOK   bool
	}{
		{"three messages", []any{obj{}, obj{}, obj{}}, 3, true},
		{"empty list", []any{}, 0, true},
		{"null entries count", []any{nil, nil, msg("user", "x")}, 3, true},
		{"not a list", "not-an-array", 0, false},
		{"absent", nil, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := frugal.AnalyzeForTests(frugal.PromptInput{Messages: tt.messages, System: "s"})
			if r.HasHistoryDepth != tt.wantOK || r.HistoryDepth != tt.want {
				t.Errorf("depth = %d (ok=%v), want %d (ok=%v)", r.HistoryDepth, r.HasHistoryDepth, tt.want, tt.wantOK)
			}
		})
	}
}

func TestPromptAnalyzerHistoryBucket(t *testing.T) {
	tests := map[int]string{
		0: "0", 1: "1-2", 2: "1-2", 3: "3-5", 5: "3-5", 6: "6-10", 10: "6-10",
		11: "11-20", 20: "11-20", 21: "21-50", 50: "21-50", 51: "51+", 500: "51+",
	}
	for n, want := range tests {
		if got := frugal.HistoryBucket(n); got != want {
			t.Errorf("HistoryBucket(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestPromptAnalyzerEstimateTokens(t *testing.T) {
	tests := []struct {
		text string
		want int
	}{
		{"", 0}, {"a", 1}, {"abcd", 1}, {"abcde", 2},
		{"\U0001F600\U0001F600\U0001F600\U0001F600\U0001F600", 2},
		{"日本語テ", 1},
	}
	for _, tt := range tests {
		if got := frugal.EstimateTokensForTests(tt.text); got != tt.want {
			t.Errorf("estimateTokens(%q) = %d, want %d", tt.text, got, tt.want)
		}
	}
}

func TestPromptAnalyzerRequestSignature(t *testing.T) {
	base := userMessages("hi")
	ref := sig(base)

	t.Run("empty when there is no messages list", func(t *testing.T) {
		if got := sig(frugal.PromptInput{}); got != "" {
			t.Errorf("signature = %q, want empty", got)
		}
		if got := sig(frugal.PromptInput{System: "s"}); got != "" {
			t.Errorf("signature without messages = %q, want empty", got)
		}
	})
	t.Run("stable 64-char hex for identical requests", func(t *testing.T) {
		if !hex64.MatchString(ref) || ref != sig(userMessages("hi")) {
			t.Errorf("signature %q is not stable hex", ref)
		}
	})
	t.Run("differs on model, call site and content", func(t *testing.T) {
		if frugal.RequestSignatureForTests(base, "gpt-4o-mini", "src/handler.go:ask") == ref {
			t.Error("model not in the signature")
		}
		if frugal.RequestSignatureForTests(base, "gpt-4o", "src/other.go:ask") == ref {
			t.Error("call site not in the signature")
		}
		if sig(userMessages("bye")) == ref {
			t.Error("content not in the signature")
		}
	})
	t.Run("call site and model survive an exhausted byte budget", func(t *testing.T) {
		leaf := strings.Repeat("x", 8000)
		tools := make([]any, 60)
		for i := range tools {
			tools[i] = leaf
		}
		in := frugal.PromptInput{Messages: base.Messages, Tools: tools}
		a := frugal.RequestSignatureForTests(in, "gpt-4o", "src/a.go:ask")
		b := frugal.RequestSignatureForTests(in, "gpt-4o", "src/b.go:ask")
		c := frugal.RequestSignatureForTests(in, "gpt-4o-mini", "src/a.go:ask")
		if a == b || a == c {
			t.Error("oversized payload must not hide call site or model")
		}
	})
	t.Run("preserves message order", func(t *testing.T) {
		a := sig(frugal.PromptInput{Messages: []any{msg("user", "1"), msg("assistant", "2")}})
		b := sig(frugal.PromptInput{Messages: []any{msg("assistant", "2"), msg("user", "1")}})
		if a == b {
			t.Error("reordered conversation hashed identically")
		}
	})
	t.Run("varies on each captured field", func(t *testing.T) {
		variants := map[string]frugal.PromptInput{
			"system":             {Messages: base.Messages, System: "Be terse."},
			"tools":              {Messages: base.Messages, Tools: []any{obj{"type": "function"}}},
			"response format":    {Messages: base.Messages, ResponseFormat: obj{"type": "json_object"}},
			"max tokens":         {Messages: base.Messages, MaxTokens: 100},
			"previous response":  {Messages: base.Messages, PreviousResponseID: "resp_123"},
			"max tokens differs": {Messages: base.Messages, MaxTokens: 101},
		}
		seen := map[string]string{"": ref}
		for name, in := range variants {
			got := sig(in)
			if prior, dup := seen[got]; dup {
				t.Errorf("%s collides with %q", name, prior)
			}
			seen[got] = name
		}
	})
	t.Run("an omitted optional field hashes like an absent key", func(t *testing.T) {
		type withName struct {
			Role    string  `json:"role"`
			Content string  `json:"content"`
			Name    *string `json:"name,omitempty"`
		}
		omitted := sig(frugal.PromptInput{Messages: []any{withName{Role: "user", Content: "hi"}}})
		plain := sig(frugal.PromptInput{Messages: []any{msg("user", "hi")}})
		if omitted != plain {
			t.Error("an omitted optional field must hash like an absent key")
		}
	})
	t.Run("caps hashing cost for oversized payloads", func(t *testing.T) {
		big := strings.Repeat("x", 300*1024)
		a := sig(userMessages(big))
		b := sig(userMessages(strings.Repeat("x", 300*1024)))
		if !hex64.MatchString(a) || a != b {
			t.Error("oversized payload must hash deterministically")
		}
		c := sig(frugal.PromptInput{Messages: []any{msg("user", big), msg("user", big)}})
		if c == a {
			t.Error("a different message count should distinguish oversized payloads")
		}
	})
	t.Run("payloads differing only past the byte budget collide", func(t *testing.T) {
		build := func(first, beforeLast, last string) frugal.PromptInput {
			messages := []any{msg("user", first+strings.Repeat("x", 6000))}
			for i := 0; i < 58; i++ {
				messages = append(messages, msg("user", "m"+string(rune('a'+i%26))+strings.Repeat("x", 6000)))
			}
			messages = append(messages, msg("user", beforeLast+strings.Repeat("x", 6000)))
			messages = append(messages, msg("user", last+strings.Repeat("x", 6000)))
			return frugal.PromptInput{Messages: messages}
		}
		a := sig(build("A", "MID1", "END"))
		if sig(build("A", "MID2", "END")) != a {
			t.Error("difference confined to a middle message past the budget should collide")
		}
		if sig(build("B", "MID1", "END")) == a {
			t.Error("difference within the budget must be distinguished")
		}
		if sig(build("A", "MID1", "END2")) == a {
			t.Error("a different last message must be distinguished past the budget")
		}
		appended := build("A", "MID1", "END")
		appended.Messages = append(appended.Messages.([]any), msg("user", "next turn"))
		if sig(appended) == a {
			t.Error("an appended turn must change the signature past the budget")
		}
	})
	t.Run("an oversized head does not hide the messages", func(t *testing.T) {
		tools := []any{}
		for i := 0; i < 40; i++ {
			tools = append(tools, map[string]any{"name": "t" + string(rune('a'+i%26)), "description": strings.Repeat("d", 8000)})
		}
		a := sig(frugal.PromptInput{Tools: tools, Messages: []any{msg("user", "one"), msg("user", "first")}})
		b := sig(frugal.PromptInput{Tools: tools, Messages: []any{msg("user", "two"), msg("user", "first")}})
		if a == b {
			t.Error("messages must be hashed even when the head exhausts its budget")
		}
	})
	t.Run("string leaves hash by head plus total length", func(t *testing.T) {
		head := strings.Repeat("A", 16*1024)
		a := sig(userMessages(head + "1"))
		if sig(userMessages(head+"2")) != a {
			t.Error("same length, difference past the leaf cap, should collide")
		}
		if sig(userMessages(head+"22")) == a {
			t.Error("a different total length must be distinguished")
		}
		if sig(userMessages("X"+head)) == a {
			t.Error("a difference within the head must be distinguished")
		}
	})
	t.Run("a base64 data URL contributes media type and length only", func(t *testing.T) {
		url := func(body string) string { return "data:image/png;base64," + body }
		a := sig(userMessages(url(strings.Repeat("A", 1000))))
		if sig(userMessages(url(strings.Repeat("B", 1000)))) != a {
			t.Error("same length, different bytes should collide")
		}
		if sig(userMessages(url(strings.Repeat("A", 1001)))) == a {
			t.Error("a different length must be distinguished")
		}
		if sig(userMessages("data:image/jpeg;base64,"+strings.Repeat("A", 1000-1))) == a {
			t.Error("a different media type must be distinguished")
		}
	})
	t.Run("an Anthropic base64 block contributes type and length only", func(t *testing.T) {
		block := func(media, data string) frugal.PromptInput {
			return frugal.PromptInput{Messages: []any{obj{"role": "user", "content": []any{obj{
				"type": "image", "source": obj{"type": "base64", "media_type": media, "data": data},
			}}}}}
		}
		a := sig(block("image/png", strings.Repeat("A", 500)))
		if sig(block("image/png", strings.Repeat("B", 500))) != a {
			t.Error("same length, different data should collide")
		}
		if sig(block("image/png", strings.Repeat("A", 501))) == a {
			t.Error("a different data length must be distinguished")
		}
		if sig(block("image/jpeg", strings.Repeat("A", 500))) == a {
			t.Error("a different media type must be distinguished")
		}
	})
	t.Run("a 10 MB string is bounded", func(t *testing.T) {
		start := time.Now()
		got := sig(userMessages(strings.Repeat("A", 10*1024*1024)))
		if !hex64.MatchString(got) {
			t.Errorf("signature = %q", got)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("took %v, want a bounded cost", elapsed)
		}
	})
	t.Run("recursion depth is capped", func(t *testing.T) {
		nest := func(leaf string) any {
			var v any = leaf
			for i := 0; i < 5000; i++ {
				v = obj{"a": v}
			}
			return v
		}
		a := sig(frugal.PromptInput{Messages: []any{obj{"role": "user", "content": nest("leaf")}}})
		b := sig(frugal.PromptInput{Messages: []any{obj{"role": "user", "content": nest("other-leaf")}}})
		if !hex64.MatchString(a) || a != b {
			t.Error("payloads differing only below the depth cap should collide")
		}
	})
	t.Run("a nesting too deep to decode degrades instead of failing", func(t *testing.T) {
		var v any = "leaf"
		for i := 0; i < 100_000; i++ {
			v = obj{"a": v}
		}
		r := frugal.AnalyzeForTests(frugal.PromptInput{Messages: []any{obj{"role": "user", "content": v}}})
		if !r.Degraded {
			t.Error("a 100k-deep payload should be reported degraded")
		}
	})
	t.Run("shared sub-objects serialize fully", func(t *testing.T) {
		shared := obj{"type": "text", "text": "reused"}
		a := sig(frugal.PromptInput{Messages: []any{obj{"role": "user", "content": []any{shared, shared}}}})
		b := sig(frugal.PromptInput{Messages: []any{obj{"role": "user", "content": []any{
			obj{"type": "text", "text": "reused"}, obj{"type": "text", "text": "reused"},
		}}}})
		if a != b {
			t.Error("shared references must hash like copies")
		}
	})
}

// failingMarshaler fails to encode.
type failingMarshaler struct{}

func (failingMarshaler) MarshalJSON() ([]byte, error) { return nil, errors.New("cannot encode") }

// panickingMarshaler panics while encoding.
type panickingMarshaler struct{}

func (panickingMarshaler) MarshalJSON() ([]byte, error) { panic("encoder exploded") }

// cyclic points to itself.
type cyclic struct {
	Name string  `json:"name"`
	Self *cyclic `json:"self"`
}

func TestPromptAnalyzerUnencodableFields(t *testing.T) {
	cycle := &cyclic{Name: "loop"}
	cycle.Self = cycle
	tests := []struct {
		name  string
		value any
	}{
		{"marshaler error", failingMarshaler{}},
		{"marshaler panic", panickingMarshaler{}},
		{"cyclic pointer", cycle},
		{"channel", make(chan int)},
		{"function", func() {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := frugal.PromptInput{
				System:   "Return a JSON object.",
				Messages: []any{msg("user", "hello"), msg("assistant", "x"), msg("user", "q")},
				Tools:    tt.value,
			}
			r := frugal.AnalyzeForTests(in)
			if !r.Degraded {
				t.Error("an unencodable field must be reported degraded")
			}
			if r.UserHash == "" || r.FewShotCount == nil {
				t.Errorf("the other fields must still be analyzed: %+v", r)
			}
			if r.ToolsHash != "" {
				t.Error("the placeholder must not hash")
			}
			if r.Mode != frugal.StructuredOutputNone {
				t.Errorf("mode = %q; a placeholder string is not a tools list", r.Mode)
			}
			if sig(in) != sig(in) || !hex64.MatchString(sig(in)) {
				t.Error("the signature must stay deterministic with a placeholder field")
			}
		})
	}
	t.Run("a degraded system prompt and response format are not hashed", func(t *testing.T) {
		r := frugal.AnalyzeForTests(frugal.PromptInput{
			Messages: []any{msg("user", "q")}, System: failingMarshaler{}, ResponseFormat: failingMarshaler{},
		})
		if r.SystemHash != "" || r.SchemaHash != "" || r.UserHash == "" {
			t.Errorf("hashes = system %q schema %q user %q", r.SystemHash, r.SchemaHash, r.UserHash)
		}
	})
	t.Run("an unencodable messages field degrades but never panics", func(t *testing.T) {
		r := frugal.AnalyzeForTests(frugal.PromptInput{Messages: failingMarshaler{}, System: "s"})
		if !r.Degraded || r.HasHistoryDepth {
			t.Errorf("degraded=%v hasDepth=%v", r.Degraded, r.HasHistoryDepth)
		}
	})
}

type typedMessage struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	ToolCalls []any  `json:"tool_calls,omitempty"`
}

type reorderedMessage struct {
	Content string `json:"content"`
	Role    string `json:"role"`
}

func TestPromptAnalyzerTypedStructs(t *testing.T) {
	typed := frugal.PromptInput{
		Messages: []typedMessage{
			{Role: "system", Content: "Be helpful."},
			{Role: "user", Content: "Q1"}, {Role: "assistant", Content: "A1"},
			{Role: "user", Content: "Q2"},
		},
	}
	plain := frugal.PromptInput{Messages: []any{
		msg("system", "Be helpful."), msg("user", "Q1"), msg("assistant", "A1"), msg("user", "Q2"),
	}}
	a, b := frugal.AnalyzeForTests(typed), frugal.AnalyzeForTests(plain)
	if intVal(t, a.FewShotCount) != 1 || intVal(t, a.FewShotCount) != intVal(t, b.FewShotCount) {
		t.Errorf("typed few-shot = %v, plain = %v", a.FewShotCount, b.FewShotCount)
	}
	if a.SystemHash != b.SystemHash || a.UserHash != b.UserHash || a.HistoryDepth != 4 {
		t.Errorf("typed vs plain hashes differ: %+v vs %+v", a, b)
	}
	if sig(typed) != sig(plain) {
		t.Error("a typed struct and the equivalent map must produce one signature")
	}
	t.Run("typed tool_calls disqualify few-shot", func(t *testing.T) {
		r := frugal.AnalyzeForTests(frugal.PromptInput{Messages: []typedMessage{
			{Role: "user", Content: "a"},
			{Role: "assistant", Content: "b", ToolCalls: []any{obj{"id": "1"}}},
			{Role: "user", Content: "c"},
		}})
		if r.FewShotCount != nil {
			t.Error("tool_calls on a typed message must disqualify few-shot")
		}
	})
}

func TestPromptAnalyzerKeyOrderIndependence(t *testing.T) {
	a := frugal.PromptInput{
		Messages:       []any{obj{"role": "user", "content": "hi", "name": "n", "extra": obj{"b": 1, "a": 2}}},
		Tools:          []any{obj{"type": "function", "function": obj{"name": "f", "parameters": obj{"x": 1, "y": 2}}}},
		ResponseFormat: obj{"type": "json_schema", "json_schema": obj{"name": "n", "strict": true}},
	}
	b := frugal.PromptInput{
		Messages:       []any{obj{"extra": obj{"a": 2, "b": 1}, "name": "n", "content": "hi", "role": "user"}},
		Tools:          []any{obj{"function": obj{"parameters": obj{"y": 2, "x": 1}, "name": "f"}, "type": "function"}},
		ResponseFormat: obj{"json_schema": obj{"strict": true, "name": "n"}, "type": "json_schema"},
	}
	if sig(a) != sig(b) {
		t.Error("signatures must not depend on map key order")
	}
	ra, rb := frugal.AnalyzeForTests(a), frugal.AnalyzeForTests(b)
	if ra.UserHash != rb.UserHash || ra.ToolsHash != rb.ToolsHash || ra.SchemaHash != rb.SchemaHash {
		t.Error("block hashes must not depend on map key order")
	}
	t.Run("struct field declaration order", func(t *testing.T) {
		x := frugal.PromptInput{Messages: []reorderedMessage{{Content: "hi", Role: "user"}}}
		y := frugal.PromptInput{Messages: []typedMessage{{Role: "user", Content: "hi"}}}
		if sig(x) != sig(y) {
			t.Error("struct field order must not change the signature")
		}
	})
}

func TestPromptAnalyzerHugeHistory(t *testing.T) {
	const n = 100_000
	messages := make([]any, 0, n)
	for i := 0; i < n-1; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages = append(messages, msg(role, "message body text"))
	}
	messages = append(messages, msg("user", "final"))
	in := frugal.PromptInput{Messages: messages}

	start := time.Now()
	r := frugal.AnalyzeForTests(in)
	signature := sig(in)
	elapsed := time.Since(start)

	if !r.HasHistoryDepth || r.HistoryDepth != n {
		t.Errorf("history depth = %d, want %d", r.HistoryDepth, n)
	}
	if intVal(t, r.FewShotCount) != (n-2)/2 {
		t.Errorf("few_shot_count = %v, want %d", *r.FewShotCount, (n-2)/2)
	}
	if !hex64.MatchString(signature) {
		t.Errorf("signature = %q", signature)
	}
	if elapsed > 30*time.Second {
		t.Errorf("100k messages took %v, want a bounded cost", elapsed)
	}
	t.Run("signature past the node budget ignores a middle message", func(t *testing.T) {
		changed := append([]any(nil), messages...)
		changed[len(changed)-2] = msg("user", "different middle")
		if sig(frugal.PromptInput{Messages: changed}) != signature {
			t.Error("a middle message past the node budget should not change the signature")
		}
	})
}

func TestPromptAnalyzerShouldSample(t *testing.T) {
	const fixedNow = int64(1_234_567_890_000)
	t.Run("rate at or above one is always true", func(t *testing.T) {
		if !frugal.ShouldSampleForTests("any", 1, fixedNow) || !frugal.ShouldSampleForTests("any", 1.5, fixedNow) {
			t.Error("rate >= 1 must sample")
		}
	})
	t.Run("rate at or below zero is always false", func(t *testing.T) {
		if frugal.ShouldSampleForTests("any", 0, fixedNow) || frugal.ShouldSampleForTests("any", -0.1, fixedNow) {
			t.Error("rate <= 0 must not sample")
		}
		if frugal.ShouldSampleForTests("any", math.NaN(), fixedNow) {
			t.Error("a NaN rate must not sample")
		}
	})
	t.Run("deterministic within a minute bucket", func(t *testing.T) {
		first := frugal.ShouldSampleForTests("src/foo.go:bar", 0.5, fixedNow)
		for _, offset := range []int64{0, 1, 59_999 - fixedNow%60_000} {
			if frugal.ShouldSampleForTests("src/foo.go:bar", 0.5, fixedNow-fixedNow%60_000+offset) != first {
				t.Fatalf("decision changed within one minute bucket at offset %d", offset)
			}
		}
	})
	t.Run("approximates the requested rate over many call sites", func(t *testing.T) {
		yes := 0
		const total = 10_000
		for i := 0; i < total; i++ {
			if frugal.ShouldSampleForTests("site/"+itoa(i), 0.1, fixedNow) {
				yes++
			}
		}
		if ratio := float64(yes) / total; ratio < 0.08 || ratio > 0.12 {
			t.Errorf("sampled share = %v, want about 0.1", ratio)
		}
	})
	t.Run("a different minute can flip the decision", func(t *testing.T) {
		flipped := false
		for minute := int64(0); minute < 200 && !flipped; minute++ {
			flipped = frugal.ShouldSampleForTests("src/foo.go:bar", 0.5, minute*60_000) !=
				frugal.ShouldSampleForTests("src/foo.go:bar", 0.5, 0)
		}
		if !flipped {
			t.Error("the decision never varied across minutes")
		}
	})
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

type goldenCase struct {
	Name           string `json:"name"`
	Messages       any    `json:"messages"`
	System         any    `json:"system"`
	Tools          any    `json:"tools"`
	ResponseFormat any    `json:"response_format"`
	Expected       struct {
		FewShotCount         *int     `json:"few_shot_count"`
		FewShotTokens        *int     `json:"few_shot_tokens"`
		NoiseRatio           *float64 `json:"noise_ratio"`
		StructuredOutputHint bool     `json:"structured_output_hint"`
		StructuredOutputMode string   `json:"structured_output_mode"`
		HistoryDepth         *int     `json:"history_depth"`
	} `json:"expected"`
}

type goldenSample struct {
	CallSiteID string  `json:"call_site_id"`
	Rate       float64 `json:"rate"`
	NowMs      int64   `json:"now_ms"`
	Expected   bool    `json:"expected"`
}

func TestPromptAnalyzerGoldenVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/prompt_analyzer_vectors.json")
	if err != nil {
		t.Fatalf("reading vectors: %v", err)
	}
	var vectors struct {
		Cases        []goldenCase   `json:"cases"`
		ShouldSample []goldenSample `json:"should_sample"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("decoding vectors: %v", err)
	}
	if len(vectors.Cases) < 50 || len(vectors.ShouldSample) < 100 {
		t.Fatalf("vector file is suspiciously small: %d cases, %d samples", len(vectors.Cases), len(vectors.ShouldSample))
	}

	t.Run("analysis", func(t *testing.T) {
		for _, c := range vectors.Cases {
			t.Run(c.Name, func(t *testing.T) {
				got := frugal.AnalyzeForTests(frugal.PromptInput{
					Messages: c.Messages, System: c.System, Tools: c.Tools, ResponseFormat: c.ResponseFormat,
				})
				want := c.Expected
				if got.Degraded {
					t.Error("golden input degraded")
				}
				if !sameInt(got.FewShotCount, want.FewShotCount) {
					t.Errorf("few_shot_count = %s, want %s", showInt(got.FewShotCount), showInt(want.FewShotCount))
				}
				if !sameInt(got.FewShotTokens, want.FewShotTokens) {
					t.Errorf("few_shot_tokens = %s, want %s", showInt(got.FewShotTokens), showInt(want.FewShotTokens))
				}
				switch {
				case (got.NoiseRatio == nil) != (want.NoiseRatio == nil):
					t.Errorf("noise_ratio presence differs: got %v, want %v", got.NoiseRatio, want.NoiseRatio)
				case got.NoiseRatio != nil && math.Abs(*got.NoiseRatio-*want.NoiseRatio) > 1e-12:
					t.Errorf("noise_ratio = %v, want %v", *got.NoiseRatio, *want.NoiseRatio)
				}
				if got.StructuredOutputHint != want.StructuredOutputHint {
					t.Errorf("structured_output_hint = %v, want %v", got.StructuredOutputHint, want.StructuredOutputHint)
				}
				if got.Mode != want.StructuredOutputMode {
					t.Errorf("structured_output_mode = %q, want %q", got.Mode, want.StructuredOutputMode)
				}
				if (want.HistoryDepth != nil) != got.HasHistoryDepth ||
					(want.HistoryDepth != nil && *want.HistoryDepth != got.HistoryDepth) {
					t.Errorf("history_depth = %d (ok=%v), want %s", got.HistoryDepth, got.HasHistoryDepth, showInt(want.HistoryDepth))
				}
			})
		}
	})

	t.Run("should_sample", func(t *testing.T) {
		for _, s := range vectors.ShouldSample {
			if got := frugal.ShouldSampleForTests(s.CallSiteID, s.Rate, s.NowMs); got != s.Expected {
				t.Errorf("shouldSample(%q, %v, %d) = %v, want %v", s.CallSiteID, s.Rate, s.NowMs, got, s.Expected)
			}
		}
	})
}

func sameInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func showInt(p *int) string {
	if p == nil {
		return "nil"
	}
	return itoa(*p)
}

func TestPromptAnalyzerNoiseScannerEdges(t *testing.T) {
	// Expected noise counts, in runes, are those of the Python SDK's regexes.
	tests := []struct {
		name    string
		content string
		noise   int
	}{
		{"unterminated tag", "<abc", 0},
		{"empty tag", "<>", 0},
		{"empty tag then tag", "a<>b<c>", 3},
		{"tag may contain an opening bracket", "x<<>y", 3},
		{"unterminated tag after a tag", "<a><b", 3},
		{"stray closing brackets", "<a>>b>", 3},
		{"base64 run of 39", strings.Repeat("A", 39), 0},
		{"base64 run of 40", strings.Repeat("A", 40), 40},
		{"base64 run of 39 and one pad", strings.Repeat("A", 39) + "=", 0},
		{"base64 padding stops at two", strings.Repeat("A", 40) + "===", 42},
		{"whitespace run of 3", "a   b", 0},
		{"whitespace run of 4", "a    b", 4},
		{"Unicode whitespace run of 4", "a　  \tb", 4},
		{"Unicode whitespace run of 3", "a　  b", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := frugal.AnalyzeForTests(userMessages(tt.content)).NoiseRatio
			if r == nil {
				t.Fatal("noise ratio is nil")
			}
			want := float64(tt.noise) / float64(len([]rune(tt.content)))
			if math.Abs(*r-want) > 1e-12 {
				t.Errorf("noise ratio = %v, want %v", *r, want)
			}
		})
	}
}

func TestPromptAnalyzerLargePrompt(t *testing.T) {
	chunk := "<div>  x </div> " + strings.Repeat("Ab1+", 20) + " \t\t\t\t plain words here. "
	text := strings.Repeat(chunk, 10*1024*1024/len(chunk)) + "Please return a JSON object."
	start := time.Now()
	r := frugal.AnalyzeForTests(userMessages(text))
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("analyzing a %d byte prompt took %v", len(text), elapsed)
	}
	if r.NoiseRatio == nil || *r.NoiseRatio <= 0 || !r.StructuredOutputHint {
		t.Errorf("noise=%v hint=%v", r.NoiseRatio, r.StructuredOutputHint)
	}
}

func TestPromptAnalyzerDegradedFieldsAreIgnoredByStatistics(t *testing.T) {
	user := msg("user", "<b>x</b>    y")
	clean := frugal.AnalyzeForTests(frugal.PromptInput{Messages: []any{user}})
	degraded := frugal.AnalyzeForTests(frugal.PromptInput{System: failingMarshaler{}, Messages: []any{user}})
	if clean.NoiseRatio == nil || degraded.NoiseRatio == nil || *clean.NoiseRatio != *degraded.NoiseRatio {
		t.Errorf("noise ratio with a degraded system prompt = %v, want %v", degraded.NoiseRatio, clean.NoiseRatio)
	}
	hint := msg("user", "Please return a JSON object.")
	if !frugal.AnalyzeForTests(frugal.PromptInput{Messages: []any{hint}}).StructuredOutputHint {
		t.Fatal("the hint must fire without a declared format")
	}
	for name, in := range map[string]frugal.PromptInput{
		"response format": {ResponseFormat: failingMarshaler{}, Messages: []any{hint}},
		"tools":           {Tools: failingMarshaler{}, Messages: []any{hint}},
	} {
		if frugal.AnalyzeForTests(in).StructuredOutputHint {
			t.Errorf("a degraded %s counts as declared, so the hint must not fire", name)
		}
	}
}

func TestPromptAnalyzerTypedNilFieldsAreAbsent(t *testing.T) {
	for name, in := range map[string]frugal.PromptInput{
		"nil messages slice": {Messages: []obj(nil)},
		"nil system pointer": {System: (*string)(nil)},
	} {
		if frugal.AnalyzeForTests(in).Present {
			t.Errorf("%s: a typed nil must not create a payload", name)
		}
	}
}
