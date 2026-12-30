package modelapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func chatTestTarget() Target {
	return Target{Protocol: "chat", Model: "model-example", APIKey: strings.Repeat("x", 12)}
}

func chatTestCodec(t *testing.T) codec {
	t.Helper()
	c, err := chatCodec(chatTestTarget(), []Message{{Role: "user", Text: "你好"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestChatRequest(t *testing.T) {
	for _, tt := range []struct{ name, endpoint, model string }{
		{"DeepSeek", "https://api.deepseek.com", "deepseek-flash"},
		{"OpenAI", "https://api.openai.com/v1", "gpt-4o"},
		{"Bailian", "https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen-plus"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := chatTestTarget()
			target.Endpoint, target.Model = tt.endpoint, tt.model
			messages := []Message{
				{Role: "user", Text: "  第一问\n"},
				{Role: "assistant", Text: "答复📎"},
				{Role: "user", Text: "请继续 \"举例\"。"},
			}
			c, err := chatCodec(target, messages)
			if err != nil {
				t.Fatal(err)
			}
			if c.Path != "/chat/completions" || c.Decode == nil {
				t.Fatal("missing chat path or decoder")
			}
			if len(c.Headers) != 1 || !reflect.DeepEqual(c.Headers.Values("Authorization"), []string{"Bearer " + target.APIKey}) {
				t.Fatal("expected only a single bearer authorization header")
			}
			messages[0].Text = "changed after construction"
			data, err := json.Marshal(c.Body)
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]any
			if err := json.Unmarshal(data, &body); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{
				"model": tt.model, "stream": true,
				"messages": []any{
					map[string]any{"role": "user", "content": "  第一问\n"},
					map[string]any{"role": "assistant", "content": "答复📎"},
					map[string]any{"role": "user", "content": "请继续 \"举例\"。"},
				},
			}
			if !reflect.DeepEqual(body, want) {
				t.Fatal("request must contain only model, stream and the ordered text history")
			}
		})
	}
}

func TestChatInvalidRequest(t *testing.T) {
	target := chatTestTarget()
	valid := []Message{{Role: "user", Text: "问题"}}
	for _, tt := range []struct {
		name string
		tgt  Target
		msgs []Message
	}{
		{"empty_model", Target{APIKey: target.APIKey}, valid},
		{"empty_key", Target{Model: target.Model}, valid},
		{"unsafe_header", Target{Model: target.Model, APIKey: target.APIKey + "\r\n"}, valid},
		{"no_history", target, nil},
		{"tool", target, []Message{{Role: "tool", Text: "unsupported"}}},
		{"blank", target, []Message{{Role: "user", Text: " \n"}}},
		{"bad_encoding", target, []Message{{Role: "user", Text: "\xff"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if c, err := chatCodec(tt.tgt, tt.msgs); err != ErrInvalid || c.Decode != nil {
				t.Fatal("constructed an invalid request")
			}
		})
	}
}

func TestChatStream(t *testing.T) {
	// Each input is one already assembled SSE data field, as supplied by Stream.
	type frame struct{ data, want string }
	for _, tt := range []struct {
		name   string
		frames []frame
	}{
		{"DeepSeek", []frame{
			{`{"choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":"隐藏"},"finish_reason":null}]}`, ""},
			{`{"choices":[{"delta":{"reasoning_content":"隐藏","content":"你"}}]}`, "你"},
			{`{"choices":[{"delta":{"content":"好，"}}]}`, "好，"},
			{`{"choices":[{"delta":{"content":"世界🌏"}}]}`, "世界🌏"},
			{`{"choices":[{"delta":{"content":""},"finish_reason":"stop"}],"usage":{"completion_tokens":5}}`, ""},
			{"[DONE]", ""},
		}},
		{"OpenAI", []frame{
			{`{"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"","refusal":null}}],"usage":null}`, ""},
			{`{"choices":[{"delta":{"content":"A"}}]}`, "A"},
			{`{"choices":[{"delta":{"content":" \n"}}]}`, " \n"},
			{`{"choices":[{"delta":{"content":"B"},"logprobs":{"content":"ignore"}}]}`, "B"},
			{`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, ""},
			{`{"choices":[],"usage":{"total_tokens":12}}`, ""},
			{" [DONE]\r\n", ""},
		}},
		{"Bailian", []frame{
			{`{"choices":[{"delta":{"role":"assistant","reasoning_content":"不显示"}}]}`, ""},
			{`{"choices":[{"delta":{"role":"assistant","content":"随行"}}]}`, "随行"},
			{`{"choices":[{"delta":{"content":"助手","tool_calls":[]},"finish_reason":null}]}`, "助手"},
			{`{"choices":[{"delta":{"content":"","reasoning_content":""},"finish_reason":"stop"}],"usage":null}`, ""},
			{`{"choices":[],"usage":{"prompt_tokens":8,"completion_tokens":2}}`, ""},
			{"[DONE]", ""},
		}},
		{"final_delta_with_stop", []frame{
			{`{"choices":[{"delta":{"content":"结尾"},"finish_reason":"stop"}]}`, "结尾"},
			{`{"usage":{"prompt_tokens":8,"completion_tokens":2}}`, ""},
			{"[DONE]", ""},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := chatTestCodec(t)
			for i, f := range tt.frames {
				text, done, err := c.Decode("message", []byte(f.data), true)
				if err != nil || text != f.want || done != (i == len(tt.frames)-1) {
					t.Fatalf("unexpected delta or terminal state at frame %d (done=%v, err=%v)", i, done, err)
				}
			}
		})
	}
}

func TestChatJSONFallback(t *testing.T) {
	c := chatTestCodec(t)
	data := `{"object":"chat.completion","choices":[{
		"index":0,"finish_reason":"stop",
		"message":{"role":"assistant","reasoning":"hidden","reasoning_content":"内部","content":" 正文。\n","function_call":null}
	}],"usage":{"total_tokens":42}}`
	text, done, err := c.Decode("", []byte(data), false)
	if err != nil || !done || text != " 正文。\n" {
		t.Fatalf("unexpected JSON answer (done=%v, err=%v)", done, err)
	}
}

func TestChatRejectedFrames(t *testing.T) {
	for _, tt := range []struct {
		name   string
		stream bool
		event  string
		data   string
		want   error
	}{
		{"malformed", true, "", "{", ErrInvalid},
		{"invalid_utf8", true, "", `{"choices":[{"delta":{"content":"` + "\xff" + `"}}]}`, ErrInvalid},
		{"missing_choice", true, "", `{"choices":[]}`, ErrInvalid},
		{"missing_delta", true, "", `{"choices":[{}]}`, ErrInvalid},
		{"multiple_choices", true, "", `{"choices":[{"delta":{"content":"A"}},{"index":1,"delta":{"content":"B"}}]}`, ErrInvalid},
		{"wrong_index", true, "", `{"choices":[{"index":1,"delta":{"content":"B"}}]}`, ErrInvalid},
		{"wrong_role", true, "", `{"choices":[{"delta":{"role":"tool","content":"hidden"}}]}`, ErrInvalid},
		{"wrong_type", true, "", `{"choices":[{"delta":{"content":["hidden"]}}]}`, ErrInvalid},
		{"wrong_shape", true, "", `{"choices":[{"message":{"content":"x"},"finish_reason":"stop"}]}`, ErrInvalid},
		{"missing_stop", false, "", `{"choices":[{"message":{"content":"partial"}}]}`, ErrIncomplete},
		{"reasoning_only", false, "", `{"choices":[{"message":{"reasoning_content":"hidden"},"finish_reason":"stop"}]}`, ErrIncomplete},
		{"refusal_only", false, "", `{"choices":[{"message":{"refusal":"no","content":null},"finish_reason":"stop"}]}`, ErrIncomplete},
		{"blank", true, "", `{"choices":[{"delta":{"content":" \n"},"finish_reason":"stop"}]}`, ErrIncomplete},
		{"bare_done", true, "", "[DONE]", ErrIncomplete},
		{"done_as_json", false, "", "[DONE]", ErrInvalid},
		{"tool_delta", true, "", `{"choices":[{"delta":{"content":"x","tool_calls":[{"index":0,"function":{"arguments":"{}"}}]}}]}`, ErrIncomplete},
		{"tool_message", false, "", `{"choices":[{"message":{"content":"x","tool_calls":[{}]},"finish_reason":"stop"}]}`, ErrIncomplete},
		{"server_tool", true, "", `{"choices":[{"delta":{"content":"x","server_tool_calls":[{}]},"finish_reason":"stop"}]}`, ErrIncomplete},
		{"legacy_call", false, "", `{"choices":[{"message":{"content":"x","function_call":{}},"finish_reason":"stop"}]}`, ErrIncomplete},
		{"bad_reason", true, "", `{"choices":[{"delta":{"content":"x"},"finish_reason":"unknown"}]}`, ErrInvalid},
		{"error_event", true, "error", "private upstream detail", ErrUnavailable},
		{"error_with_choice", true, "error", `{"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`, ErrUnavailable},
		{"deepseek_busy", true, "", `{"error":{"message":"private","type":"server_error"}}`, ErrUnavailable},
		{"openai_auth", false, "", `{"error":{"message":"private","type":"invalid_request_error","code":"invalid_api_key"}}`, ErrUnauthorized},
		{"openai_limit", true, "", `{"error":{"code":429,"message":"private"},"choices":[{"delta":{"content":"x"}}]}`, ErrLimited},
		{"bailian_auth", true, "", `{"code":"InvalidApiKey","message":"private","request_id":"ignored"}`, ErrUnauthorized},
		{"bailian_limit", true, "error", `{"code":"Throttling.RateQuota","message":"private"}`, ErrLimited},
		{"bailian_quota", true, "", `{"error":{"code":"Throttling.AllocationQuota","message":"private"}}`, ErrLimited},
		{"bailian_parameter", false, "", `{"code":"InvalidParameter","message":"private"}`, ErrInvalid},
		{"request_error", false, "", `{"error":{"type":"invalid_request_error","message":"private"}}`, ErrInvalid},
		{"plain_error", false, "", `{"error":"private"}`, ErrUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := chatTestCodec(t)
			text, done, err := c.Decode(tt.event, []byte(tt.data), tt.stream)
			if text != "" || done || err != tt.want {
				t.Fatal("expected only the sanitized sentinel error")
			}
		})
	}
}

func TestChatIncompleteFinish(t *testing.T) {
	for _, reason := range []string{"length", "content_filter", "insufficient_system_resource", "aborted", "tool_calls", "function_call"} {
		t.Run(reason, func(t *testing.T) {
			c := chatTestCodec(t)
			text, done, err := c.Decode("", []byte(`{"choices":[{"delta":{"content":"部分"}}]}`), true)
			if err != nil || done || text != "部分" {
				t.Fatal("missing initial delta")
			}
			data := `{"choices":[{"delta":{},"finish_reason":"` + reason + `"}]}`
			if text, done, err := c.Decode("", []byte(data), true); err != ErrIncomplete || text != "" || done {
				t.Fatal("accepted incomplete choice")
			}
			if _, done, err := c.Decode("", []byte("[DONE]"), true); err == nil || done {
				t.Fatal("terminal marker hid a previous error")
			}
		})
	}
}

func TestChatStreamState(t *testing.T) {
	a, b := chatTestCodec(t), chatTestCodec(t)
	if _, done, err := a.Decode("", []byte(`{"choices":[{"delta":{"content":"答案"},"finish_reason":"stop"}]}`), true); done || err != nil {
		t.Fatal("stop must still allow trailing usage or error frames")
	}
	if _, done, err := b.Decode("", []byte(`{"choices":[{"delta":{"content":"片段"}}]}`), true); done || err != nil {
		t.Fatal("different requests shared state")
	}
	if _, done, err := b.Decode("", []byte("[DONE]"), true); done || err != ErrIncomplete {
		t.Fatal("accepted a truncated answer without stop")
	}
	if _, done, err := a.Decode("", []byte(`{"error":{"type":"rate_limit_error"}}`), true); done || err != ErrLimited {
		t.Fatal("lost upstream error after stop")
	}
	if _, done, err := a.Decode("", []byte("[DONE]"), true); done || err == nil {
		t.Fatal("completed after a late upstream error")
	}
}

func TestChatNoTextAfterStop(t *testing.T) {
	c := chatTestCodec(t)
	chunk := []byte(`{"choices":[{"delta":{"content":"一次"}}]}`)
	if text, done, err := c.Decode("", chunk, true); text != "一次" || done || err != nil {
		t.Fatal("missing first delta")
	}
	if text, done, err := c.Decode("", []byte(`{"choices":[{"finish_reason":"stop"}]}`), true); text != "" || done || err != nil {
		t.Fatal("expected a finish-only choice")
	}
	if text, done, err := c.Decode("", chunk, true); text != "" || done || err != ErrInvalid {
		t.Fatal("accepted an extra choice after stop")
	}
}
