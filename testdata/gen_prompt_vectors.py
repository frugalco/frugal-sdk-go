"""Generate testdata/prompt_analyzer_vectors.json from the Python SDK.

Usage: python3 -I gen_prompt_vectors.py <python-sdk>/src <outfile>

The analyzer module is loaded through a stub `frugal_metrics` package so the
package __init__ (which needs OpenTelemetry) never runs.
"""

import json
import sys
import types

src, out = sys.argv[1], sys.argv[2]
sys.path.insert(0, src)
pkg = types.ModuleType("frugal_metrics")
pkg.__path__ = [src + "/frugal_metrics"]
sys.modules["frugal_metrics"] = pkg
from frugal_metrics import prompt_analyzer as pa  # noqa: E402


def msg(role, content, **extra):
    m = {"role": role, "content": content}
    m.update(extra)
    return m


def parts(*texts):
    return [{"type": "text", "text": t} for t in texts]


NBSP = " "
cases = []


def case(name, messages=None, system=None, tools=None, response_format=None):
    cases.append(
        {
            "name": name,
            "messages": messages,
            "system": system,
            "tools": tools,
            "response_format": response_format,
        }
    )


case("no payload fields")
case("empty messages list", messages=[])
case("messages not a list", messages="hello")
case("single user", messages=[msg("user", "just one question")])
case(
    "few shot two pairs",
    messages=[
        msg("system", "Be helpful."),
        msg("user", "Q1"),
        msg("assistant", "A1"),
        msg("user", "Q2"),
        msg("assistant", "A2"),
        msg("user", "Q3"),
    ],
)
case(
    "few shot forty char pairs",
    messages=[msg("system", "s")]
    + [msg("user", "x" * 40), msg("assistant", "x" * 40)] * 2
    + [msg("user", "the real question")],
)
case(
    "tool turns disqualify few shot",
    messages=[
        msg("user", "Q1"),
        msg("assistant", "A1", tool_calls=[{"id": "t1"}]),
        msg("tool", "result"),
        msg("user", "Q2"),
    ],
)
case("empty tool_calls list is allowed", messages=[msg("user", "a"), msg("assistant", "b", tool_calls=[]), msg("user", "c")])
case("not ending on user", messages=[msg("user", "Q1"), msg("assistant", "A1")])
case(
    "broken pair chain",
    messages=[msg("user", "a"), msg("assistant", "b"), msg("user", "c"), msg("user", "d"), msg("user", "e")],
)
case(
    "content part arrays",
    messages=[
        msg("user", parts("Great product, love it!")),
        msg("assistant", parts("positive")),
        msg("user", parts("Classify this new review.")),
    ],
)
case(
    "content parts without text",
    messages=[
        msg("user", [{"type": "image_url", "image_url": {"url": "data:image/png;base64,AAAA"}}]),
        msg("assistant", [{"type": "text", "text": "ok"}, {"type": "text", "text": 5}]),
        msg("user", "again"),
    ],
)
case("null entries skipped by few shot", messages=[None, msg("user", "a"), None, msg("assistant", "b"), msg("user", "c")])
case("non dict message entries", messages=["str", 5, msg("user", "x")])
case("system only after leading", messages=[msg("system", "a"), msg("system", "b"), msg("user", "c")])
case("system in the middle", messages=[msg("user", "a"), msg("system", "b"), msg("assistant", "c"), msg("user", "d")])
case("top level system string", system="Respond with a JSON object.", messages=[msg("user", "hi")])
case("top level system blocks not text", system=parts("Be terse."), messages=[msg("user", "hi")])
case("clean prose", messages=[msg("user", "Please summarise the latest quarterly earnings report in two paragraphs.")])
case("html heavy", messages=[msg("user", "<div><p>" + "x" * 20 + "</p></div>")])
case("html tag spanning newline", messages=[msg("user", "a <b\nclass='x'> b")])
case("base64 run", messages=[msg("user", "img: " + "QUJD" * 20 + "== end")])
case("base64 run short", messages=[msg("user", "A" * 39)])
case("ascii whitespace run", messages=[msg("user", "a    b\n\n\n\nc \t \t d")])
case("ascii whitespace run three", messages=[msg("user", "a   b")])
case("noise ratio capped at one", messages=[msg("user", "<" + " " * 10 + ">")])
case("overlapping classes", messages=[msg("user", "<a href='" + "A" * 50 + "'>")])
case("system plus messages text", system="<i>sys</i>", messages=[msg("user", "x    y")])
case("empty content strings", messages=[msg("user", ""), msg("assistant", "")])
case("tokens ceil rounding", messages=[msg("user", "abcde"), msg("assistant", "f"), msg("user", "g")])
case("non BMP emoji", messages=[msg("user", "\U0001F600" * 5), msg("assistant", "\U0001F600" * 3), msg("user", "q")])
case("non BMP noise", messages=[msg("user", "\U0001F600\U0001F600<b>\U0001F600</b>\U0001F600")])
case("cjk text", messages=[msg("user", "日本語のテキスト"), msg("assistant", "こんにちは世界"), msg("user", "質問")])
case("combining marks", messages=[msg("user", "é" * 6), msg("assistant", "å" * 3), msg("user", "z")])
case("nbsp run", messages=[msg("user", "a" + NBSP * 4 + "b")])
case("mixed unicode whitespace run", messages=[msg("user", "a 　  b")])
case("ideographic space run", messages=[msg("user", "x　　　　　y")])
case("nel and separators run", messages=[msg("user", "a\u0085   b")])
case("control separators run", messages=[msg("user", "a\x1c\x1d\x1e\x1fb")])
case("vertical tab formfeed run", messages=[msg("user", "a\x0b\x0c\r\n\x0b b")])
case("zero width space is not whitespace", messages=[msg("user", "a​​​​​b")])
case("bom is not whitespace", messages=[msg("user", "a﻿﻿﻿﻿b")])
case("three plus one unicode whitespace", messages=[msg("user", "a   b c")])
case("long html over 8 KiB", messages=[msg("user", "<p>" + "word " * 2500 + "</p>" * 3)])
case("long clean over 8 KiB", messages=[msg("user", "w" * 9000), msg("assistant", "v" * 9000), msg("user", "q")])

hint_texts = [
    "Please format as JSON.",
    "FORMAT   AS   json",
    "format" + NBSP + "as JSON",
    "Return a JSON object with fields name and age.",
    "return a list of items",
    "Return a JSON array.",
    "return a object",
    "respond with a JSON payload",
    "Respond With A Json",
    "Your output must be JSON.",
    "output should be JSON",
    "output in JSON please",
    "output in\tjson",
    "output　in　JSON",
    "reply in json format",
    "no hint at all",
    "return a thing",
    "returnajson object",
    "reſpond with a JSON",
    "formatasjson",
]
for index, text in enumerate(hint_texts):
    case("hint text %d" % index, messages=[msg("user", text)])
case("hint in system", system="You must format as JSON.", messages=[msg("user", "hi")])
case("hint with tools", messages=[msg("user", "Return a JSON object.")], tools=[{"name": "get_weather"}])
case("hint with empty tools", messages=[msg("user", "Return a JSON object.")], tools=[])
case("hint with response format object", messages=[msg("user", "Return a JSON object.")], response_format={"type": "json_object"})
case("hint with response format null type", messages=[msg("user", "Return a JSON object.")], response_format={"type": None})
case("hint with response format no type", messages=[msg("user", "Return a JSON object.")], response_format={"strict": True})
case("hint with text response format", messages=[msg("user", "Return a JSON object.")], response_format={"type": "text"})
case("mode tools", tools=[{"name": "x"}])
case("mode empty tools", tools=[])
case("mode tools not list", tools={"name": "x"})
case("mode json schema", response_format={"type": "json_schema", "json_schema": {"name": "n"}})
case("mode json object", response_format={"type": "json_object"})
case("mode unknown type", response_format={"type": "text"})
case("mode response format not dict", response_format="json_object")
case("mode tools beat response format", tools=[{"name": "x"}], response_format={"type": "json_schema"})
case("depth ten", messages=[msg("user", "m%d" % i) for i in range(10)])
case("depth hundred", messages=[msg("user", "m%d" % i) for i in range(100)])
case(
    "depth counts null entries",
    messages=[None, None, msg("user", "x")],
)

records = []
for c in cases:
    payload = pa.RequestPayload(
        messages=c["messages"],
        system=c["system"],
        tools=c["tools"],
        response_format=c["response_format"],
    )
    result = pa.analyze_request(payload)
    c["expected"] = {
        "few_shot_count": result.few_shot_count,
        "few_shot_tokens": result.few_shot_tokens,
        "noise_ratio": result.noise_ratio,
        "structured_output_hint": result.structured_output_hint,
        "structured_output_mode": pa.structured_output_mode(payload),
        "history_depth": pa.history_depth(payload),
    }
    records.append(c)

ids = [
    "src/handler.go:ask",
    "pkg/ü/файл.go:Функция",
    "日本語/ハンドラ.go:処理",
    "emoji/\U0001F600.go:fn",
    "a",
    "",
    "internal/billing/charge.go:(*Client).Charge",
]
rates = [0.01, 0.1, 0.25, 0.5, 0.9, 0, 1, 1.5, -0.1]
times = [0, 1234567890000, 1700000000000, 1700000059999, 1700000060000, 1767225600000, -1, -60001]
samples = []
for sid in ids:
    for rate in rates:
        for now_ms in times:
            samples.append(
                {
                    "call_site_id": sid,
                    "rate": rate,
                    "now_ms": now_ms,
                    "expected": pa.should_sample(sid, rate, now_ms=now_ms),
                }
            )

with open(out, "w", encoding="utf-8") as fh:
    json.dump({"cases": records, "should_sample": samples}, fh, ensure_ascii=True, indent=1)
    fh.write("\n")
print(len(records), "cases;", len(samples), "sample vectors")
