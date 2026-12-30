package modelapi

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func messagesTestTarget() Target {
	return Target{Protocol: "messages", Model: "test-model", APIKey: "test-only"}
}

func messagesTestCodec(t *testing.T) codec {
	t.Helper()
	c, err := messagesCodec(messagesTestTarget(), []Message{{Role: "user", Text: "你好"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMessagesRequest(t *testing.T) {
	target := messagesTestTarget()
	history := []Message{
		{Role: "user", Text: " 上一轮 "},
		{Role: "assistant", Text: "你好\n世界"},
		{Role: "user", Text: "继续"},
	}
	c, err := messagesCodec(target, history)
	if err != nil {
		t.Fatal(err)
	}
	if c.Path != "/messages" || c.Headers.Get("x-api-key") != target.APIKey ||
		c.Headers.Get("anthropic-version") != "2023-06-01" || len(c.Headers) != 2 {
		t.Fatal("unexpected Messages path or headers")
	}
	history[0].Text = "changed after construction"
	body, err := json.Marshal(c.Body)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{
		"model":"test-model","max_tokens":4096,"stream":true,
		"messages":[
			{"role":"user","content":" 上一轮 "},
			{"role":"assistant","content":"你好\n世界"},
			{"role":"user","content":"继续"}
		]
	}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("unexpected fields or content in Messages body")
	}
}

func TestMessagesInvalidRequest(t *testing.T) {
	target := messagesTestTarget()
	valid := []Message{{Role: "user", Text: "问题"}}
	for _, tc := range []struct {
		name   string
		target Target
		input  []Message
	}{
		{"no model", Target{APIKey: target.APIKey}, valid},
		{"no key", Target{Model: target.Model}, valid},
		{"bad header", Target{Model: target.Model, APIKey: "bad\r\nvalue"}, valid},
		{"empty", target, nil},
		{"system", target, []Message{{Role: "system", Text: "提示"}}},
		{"tool", target, []Message{{Role: "tool", Text: "结果"}}},
		{"empty text", target, []Message{{Role: "user", Text: "  \t"}}},
		{"invalid utf8", target, []Message{{Role: "assistant", Text: "\xff"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := messagesCodec(tc.target, tc.input); err != ErrInvalid {
				t.Fatalf("got %v, want ErrInvalid", err)
			}
		})
	}
}

const (
	messagesStart = `{"type":"message_start","message":{"type":"message","role":"assistant","content":[],"stop_reason":null}}`
	messagesOpen  = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`
	messagesPart  = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"中文"}}`
	messagesClose = `{"type":"content_block_stop","index":0}`
	messagesEnd   = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`
	messagesStop  = `{"type":"message_stop"}`
)

// The transport passes one complete SSE event at a time, without data: prefixes.
func messagesCheck(t *testing.T, c codec, event, data string, stream bool, text string, done bool, wantErr error) {
	t.Helper()
	got, ended, err := c.Decode(event, []byte(data), stream)
	if got != text || ended != done || err != wantErr {
		t.Fatalf("got (%q, %v, %v), want (%q, %v, %v)", got, ended, err, text, done, wantErr)
	}
}

func TestMessagesStream(t *testing.T) {
	c := messagesTestCodec(t)
	for _, step := range []struct{ event, data, text string }{
		{"message_start", messagesStart, ""},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","text":"hidden"}}`, ""},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hidden","text":"hidden"}}`, ""},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"hidden"}}`, ""},
		{"content_block_stop", messagesClose, ""},
		{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"hidden"}}`, ""},
		{"content_block_stop", `{"type":"content_block_stop","index":1}`, ""},
		{"content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`, ""},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"你"}}`, "你"},
		{"ping", `{"type":"ping"}`, ""},
		{"future_event", `{"type":"future_event","text":"hidden"}`, ""},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"citations_delta","text":"hidden"}}`, ""},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"好🌏"}}`, "好🌏"},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"\n "}}`, "\n "},
		{"content_block_stop", `{"type":"content_block_stop","index":2}`, ""},
		{"content_block_start", `{"type":"content_block_start","index":3,"content_block":{"type":"text","text":"第"}}`, "第"},
		{"content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"text_delta","text":"二段"}}`, "二段"},
		{"content_block_stop", `{"type":"content_block_stop","index":3}`, ""},
		{"message_delta", `{"type":"message_delta","delta":{},"usage":{"output_tokens":5}}`, ""},
		{"message_delta", messagesEnd, ""},
		{"ping", `{"type":"ping"}`, ""},
	} {
		messagesCheck(t, c, step.event, step.data, true, step.text, false, nil)
	}
	messagesCheck(t, c, "message_stop", messagesStop, true, "", true, nil)
	messagesCheck(t, c, "message_stop", messagesStop, true, "", false, ErrInvalid)
}

func messagesStreamPrefix(t *testing.T, c codec) {
	t.Helper()
	messagesCheck(t, c, "", messagesStart, true, "", false, nil)
	messagesCheck(t, c, "", messagesOpen, true, "", false, nil)
	messagesCheck(t, c, "", messagesPart, true, "中文", false, nil)
	messagesCheck(t, c, "", messagesClose, true, "", false, nil)
}

func TestMessagesIndependentStreams(t *testing.T) {
	first, second := messagesTestCodec(t), messagesTestCodec(t)
	messagesStreamPrefix(t, first)
	messagesCheck(t, second, "", messagesStart, true, "", false, nil)
	messagesCheck(t, second, "", messagesEnd, true, "", false, nil)
	messagesCheck(t, second, "", messagesStop, true, "", false, ErrIncomplete)
	messagesCheck(t, first, "", `{"type":"message_delta","delta":{"stop_reason":"stop_sequence"}}`, true, "", false, nil)
	messagesCheck(t, first, "", messagesStop, true, "", true, nil)
}

func TestMessagesFull(t *testing.T) {
	messagesCheck(t, messagesTestCodec(t), "", `{
		"type":"message","role":"assistant","stop_reason":"end_turn",
		"content":[
			{"type":"thinking","thinking":"hidden","text":"hidden"},
			{"type":"text","text":" 你好","citations":[{"cited_text":"hidden"}]},
			{"type":"redacted_thinking","data":"hidden"},
			{"type":"text","text":"\n世界！ "}
		]
	}`, false, " 你好\n世界！ ", true, nil)
	for _, tc := range []struct {
		name, content string
		err           error
	}{
		{"empty", `[]`, ErrIncomplete},
		{"blank", `[{"type":"text","text":" \n"}]`, ErrIncomplete},
		{"only reasoning", `[{"type":"thinking","thinking":"hidden"}]`, ErrIncomplete},
		{"mixed tool", `[{"type":"text","text":"部分"},{"type":"tool_use","input":{}}]`, ErrIncomplete},
		{"tool result", `[{"type":"tool_result","content":[{"type":"text","text":"hidden"}]}]`, ErrIncomplete},
		{"server result", `[{"type":"web_search_tool_result","text":"hidden"}]`, ErrIncomplete},
		{"missing text", `[{"type":"text"}]`, ErrInvalid},
		{"missing type", `[{"text":"hidden"}]`, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := fmt.Sprintf(`{"type":"message","role":"assistant","stop_reason":"stop_sequence","content":%s}`, tc.content)
			messagesCheck(t, messagesTestCodec(t), "", data, false, "", false, tc.err)
		})
	}
}

func TestMessagesIncompleteReasons(t *testing.T) {
	for _, reason := range []string{"max_tokens", "model_context_window_exceeded", "refusal", "tool_use", "pause_turn", "unknown"} {
		t.Run(reason, func(t *testing.T) {
			data := fmt.Sprintf(`{"type":"message","role":"assistant","content":[{"type":"text","text":"部分"}],"stop_reason":%q}`, reason)
			messagesCheck(t, messagesTestCodec(t), "", data, false, "", false, ErrIncomplete)
			c := messagesTestCodec(t)
			messagesStreamPrefix(t, c)
			delta := fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q}}`, reason)
			messagesCheck(t, c, "message_delta", delta, true, "", false, ErrIncomplete)
		})
	}
}

func TestMessagesServerErrors(t *testing.T) {
	for _, tc := range []struct {
		kind string
		err  error
	}{
		{"overloaded_error", ErrUnavailable},
		{"api_error", ErrUnavailable},
		{"authentication_error", ErrUnauthorized},
		{"permission_error", ErrUnauthorized},
		{"rate_limit_error", ErrLimited},
		{"invalid_request_error", ErrInvalid},
		{"not_found_error", ErrInvalid},
		{"request_too_large", ErrInvalid},
		{"future_error", ErrUnavailable},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			data := fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":"private detail"},"request_id":"private"}`, tc.kind)
			messagesCheck(t, messagesTestCodec(t), "", data, false, "", false, tc.err)
			c := messagesTestCodec(t)
			messagesStreamPrefix(t, c)
			messagesCheck(t, c, "error", data, true, "", false, tc.err)
		})
	}
}

func TestMessagesBrokenStream(t *testing.T) {
	started := []string{messagesStart}
	opened := []string{messagesStart, messagesOpen}
	thinking := []string{messagesStart, `{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`}
	for _, tc := range []struct {
		name   string
		prefix []string
		data   string
		err    error
	}{
		{"foreign marker", nil, "[DONE]", ErrInvalid},
		{"missing start", nil, messagesOpen, ErrInvalid},
		{"wrong role", nil, `{"type":"message_start","message":{"role":"user"}}`, ErrInvalid},
		{"duplicate start", started, messagesStart, ErrInvalid},
		{"no open block", started, messagesPart, ErrInvalid},
		{"overlap", opened, messagesOpen, ErrInvalid},
		{"wrong index", opened, `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hidden"}}`, ErrInvalid},
		{"missing index", opened, `{"type":"content_block_stop"}`, ErrInvalid},
		{"missing delta type", opened, `{"type":"content_block_delta","index":0,"delta":{"text":"hidden"}}`, ErrInvalid},
		{"missing delta text", opened, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta"}}`, ErrInvalid},
		{"text in thinking", thinking, messagesPart, ErrInvalid},
		{"tool input", opened, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`, ErrIncomplete},
		{"tool result", started, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_result","text":"hidden"}}`, ErrIncomplete},
		{"unfinished block", opened, messagesEnd, ErrInvalid},
		{"early stop", opened, messagesStop, ErrIncomplete},
		{"no stop reason", []string{messagesStart, messagesOpen, messagesClose}, messagesStop, ErrIncomplete},
		{"error without detail", nil, `{"type":"error"}`, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := messagesTestCodec(t)
			for _, data := range tc.prefix {
				messagesCheck(t, c, "", data, true, "", false, nil)
			}
			messagesCheck(t, c, "", tc.data, true, "", false, tc.err)
		})
	}
}

func TestMessagesTruncatedAfterText(t *testing.T) {
	c := messagesTestCodec(t)
	messagesStreamPrefix(t, c)
	messagesCheck(t, c, "message_stop", messagesStop, true, "", false, ErrIncomplete)

	c = messagesTestCodec(t)
	messagesStreamPrefix(t, c)
	messagesCheck(t, c, "message_delta", messagesEnd, true, "", false, nil)
	messagesCheck(t, c, "error", `{"type":"error","error":{"type":"overloaded_error"}}`, true, "", false, ErrUnavailable)
	messagesCheck(t, c, "message_stop", messagesStop, true, "", false, ErrInvalid)
}

func TestMessagesMalformed(t *testing.T) {
	messagesCheck(t, messagesTestCodec(t), "ping", messagesStart, true, "", false, ErrInvalid)
	for _, data := range []string{
		`{"type":"message"`,
		`{"type":"message","role":"user","content":[{"type":"text","text":"hidden"}],"stop_reason":"end_turn"}`,
		`{"type":"message","role":"assistant","content":[{"type":"text","text":"x"}],"stop_reason":"end_turn"}{}`,
		`{"type":"message","role":"assistant","content":[{"type":"text","text":"` + "\xff" + `"}],"stop_reason":"end_turn"}`,
		`null`,
	} {
		messagesCheck(t, messagesTestCodec(t), "", data, false, "", false, ErrInvalid)
	}
}
