package modelapi

import (
	"encoding/json"
	"reflect"
	"testing"
)

func responsesTestCodec(t *testing.T) codec {
	t.Helper()
	c, err := responsesCodec(Target{Model: "test-model", APIKey: "offline"}, []Message{{Role: "user", Text: "你好"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestResponsesRequest(t *testing.T) {
	target := Target{Endpoint: "https://example.invalid/v1", Protocol: "responses", Model: "test-model", APIKey: "offline"}
	history := []Message{
		{Role: "user", Text: "去哪儿？"},
		{Role: "assistant", Text: "去公园。"},
		{Role: "user", Text: " 如何到达？\n"},
	}
	c, err := responsesCodec(target, history)
	if err != nil {
		t.Fatal(err)
	}
	if c.Path != "/responses" || len(c.Headers) != 1 || c.Headers.Get("Authorization") != "Bearer "+target.APIKey {
		t.Fatal("unexpected request path or authorization headers")
	}
	history[0].Text = "changed"
	body, err := json.Marshal(c.Body)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"model": target.Model, "stream": true, "store": false,
		"input": []any{
			map[string]any{"role": "user", "content": "去哪儿？"},
			map[string]any{"role": "assistant", "content": "去公园。"},
			map[string]any{"role": "user", "content": " 如何到达？\n"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("request should contain only model, ordered input messages, stream=true and store=false")
	}
}

func TestResponsesInvalidRequest(t *testing.T) {
	target := Target{Model: "test-model", APIKey: "offline"}
	valid := []Message{{Role: "user", Text: "你好"}}
	for _, tc := range []struct {
		name     string
		target   Target
		messages []Message
	}{
		{"no model", Target{APIKey: target.APIKey}, valid},
		{"no authorization", Target{Model: target.Model}, valid},
		{"line break", Target{Model: target.Model, APIKey: "\r\n"}, valid},
		{"empty input", target, nil},
		{"unexpected role", target, []Message{{Role: "tool", Text: "result"}}},
		{"empty message", target, []Message{{Role: "user", Text: " "}}},
		{"invalid UTF-8", target, []Message{{Role: "user", Text: "\xff"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := responsesCodec(tc.target, tc.messages); err != ErrInvalid {
				t.Fatal("expected ErrInvalid")
			}
		})
	}
}

func TestResponsesStream(t *testing.T) {
	c := responsesTestCodec(t)
	const completed = `{"type":"response.completed","response":{"status":"completed","output":[
		{"type":"reasoning","summary":[{"type":"summary_text","text":"隐藏"}]},
		{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"早上 好🌤️"}]},
		{"type":"function_call","arguments":"隐藏"}
	]}}`
	for i, step := range []struct {
		event, data, want string
		done              bool
	}{
		{"response.created", `{"type":"response.created","response":{"status":"in_progress"}}`, "", false},
		{"", `{"type":"response.reasoning_summary_text.delta","delta":"隐藏"}`, "", false},
		{"", `{"type":"response.reasoning_text.delta","delta":"隐藏"}`, "", false},
		{"", `{"type":"response.function_call_arguments.delta","delta":"隐藏"}`, "", false},
		{"", `{"type":"response.custom_tool_call_input.delta","delta":{"text":"隐藏"}}`, "", false},
		{"", `{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"早"}`, "早", false},
		{"message", `{"type":"response.output_text.delta","delta":"上"}`, "上", false},
		{"response.output_text.delta", `{"delta":" "}`, " ", false},
		{"response.output_text.delta", `{"type":"response.output_text.delta","delta":"好🌤️"}`, "好🌤️", false},
		{"", `{"type":"response.output_text.done","text":"早上 好🌤️"}`, "", false},
		{"", `{"type":"response.content_part.done","part":{"type":"output_text","text":"早上 好🌤️"}}`, "", false},
		{"", `{"type":"response.output_item.done","item":{"type":"function_call","arguments":"隐藏"}}`, "", false},
		{"response.completed", completed, "", true},
		{"", completed, "", true},
	} {
		text, done, err := c.Decode(step.event, []byte(step.data), true)
		if err != nil || text != step.want || done != step.done {
			t.Fatalf("step %d: text=%q, done=%t, err=%v", i, text, done, err)
		}
	}
}

func TestResponsesRefusalAndIndependentStreams(t *testing.T) {
	first, second := responsesTestCodec(t), responsesTestCodec(t)
	for i, step := range []struct {
		c          codec
		data, want string
		done       bool
	}{
		{first, `{"type":"response.refusal.delta","delta":"无法"}`, "无法", false},
		{second, `{"type":"response.output_text.delta","delta":"可以"}`, "可以", false},
		{first, `{"type":"response.refusal.delta","delta":"回答"}`, "回答", false},
		{first, `{"type":"response.refusal.done","refusal":"无法回答"}`, "", false},
		{second, `{"type":"response.completed","response":{"status":"completed"}}`, "", true},
		{first, `{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"refusal","refusal":"无法回答。"}]}]}}`, "。", true},
	} {
		text, done, err := step.c.Decode("", []byte(step.data), true)
		if err != nil || text != step.want || done != step.done {
			t.Fatalf("step %d: text=%q, done=%t, err=%v", i, text, done, err)
		}
	}
}

func TestResponsesRepeatedDeltasAndCompletionSuffix(t *testing.T) {
	c := responsesTestCodec(t)
	for range 2 {
		text, done, err := c.Decode("response.output_text.delta", []byte(`{"delta":"哈"}`), true)
		if err != nil || done || text != "哈" {
			t.Fatal("identical deltas may represent distinct tokens")
		}
	}
	const final = `{"response":{"status":"completed","output":[
		{"type":"message","content":[{"type":"output_text","text":"哈哈"}]},
		{"type":"message","content":[{"type":"output_text","text":"，好！"}]}
	]}}`
	text, done, err := c.Decode("response.completed", []byte(final), true)
	if err != nil || !done || text != "，好！" {
		t.Fatalf("text=%q, done=%t, err=%v", text, done, err)
	}
}

func TestResponsesOutputArray(t *testing.T) {
	const result = `{"status":"completed","error":null,"incomplete_details":null,"output_text":"忽略快捷字段","output":[
		{"type":"reasoning","content":[{"type":"output_text","text":"隐藏"}],"encrypted_content":"隐藏"},
		{"type":"function_call","arguments":"隐藏","content":"隐藏"},
		{"type":"message","role":"user","content":[{"type":"output_text","text":"隐藏"}]},
		{"type":"message","role":"assistant","content":[
			{"type":"output_text","text":"第一行\n","annotations":[{"type":"url_citation","title":"隐藏"}]},
			{"type":"summary_text","text":"隐藏"},
			{"type":"other","text":{"value":"隐藏"}},
			{"type":"output_text","text":"第二行。"}
		]},
		{"type":"web_search_call","action":{"type":"search","query":"隐藏"}},
		{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"无法继续。"}]}
	]}`
	for _, tc := range []struct {
		name, data string
		stream     bool
	}{
		{"JSON", result, false},
		{"completed without deltas", `{"type":"response.completed","response":` + result + `}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, done, err := responsesTestCodec(t).Decode("", []byte(tc.data), tc.stream)
			if err != nil || !done || text != "第一行\n第二行。无法继续。" {
				t.Fatalf("text=%q, done=%t, err=%v", text, done, err)
			}
		})
	}
}

func TestResponsesStreamFailureAfterDelta(t *testing.T) {
	for _, tc := range []struct {
		name, event, data string
		want              error
	}{
		{"token limit", "response.incomplete", `{"response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`, ErrIncomplete},
		{"failed", "", `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"隐藏"}}}`, ErrUnavailable},
		{"rate limit", "", `{"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded","message":"隐藏"}}}`, ErrLimited},
		{"auth", "error", `{"type":"error","code":"invalid_api_key","message":"隐藏"}`, ErrUnauthorized},
		{"invalid prompt", "", `{"type":"error","code":"invalid_prompt","message":"隐藏"}`, ErrInvalid},
		{"nested error", "", `{"error":{"type":"rate_limit_error","message":"隐藏"}}`, ErrLimited},
		{"unknown error", "", `{"type":"error","code":"unknown","message":"隐藏"}`, ErrUnavailable},
		{"failed completion", "response.completed", `{"response":{"status":"failed"}}`, ErrUnavailable},
		{"incomplete completion", "response.completed", `{"response":{"status":"incomplete"}}`, ErrIncomplete},
		{"divergent snapshot", "response.completed", `{"response":{"output":[{"type":"message","content":[{"type":"output_text","text":"另一段文字"}]}]}}`, ErrIncomplete},
		{"premature marker", "", " [DONE]\n", ErrIncomplete},
		{"truncated JSON", "", `{"type":"response.output_text.delta","delta":"隐藏`, ErrInvalid},
		{"conflicting event", "response.output_text.delta", `{"type":"response.function_call_arguments.delta","delta":"隐藏"}`, ErrInvalid},
		{"missing delta", "", `{"type":"response.output_text.delta"}`, ErrInvalid},
		{"null delta", "", `{"type":"response.refusal.delta","delta":null}`, ErrInvalid},
		{"invalid delta", "", `{"type":"response.output_text.delta","delta":{"text":"隐藏"}}`, ErrInvalid},
		{"missing event type", "", `{"delta":"隐藏"}`, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := responsesTestCodec(t)
			text, done, err := c.Decode("", []byte(`{"type":"response.output_text.delta","delta":"已有部分"}`), true)
			if text != "已有部分" || done || err != nil {
				t.Fatal("a delta alone must not mark the response complete")
			}
			text, done, err = c.Decode(tc.event, []byte(tc.data), true)
			if text != "" || done || err != tc.want {
				t.Fatalf("expected only the sentinel %v", tc.want)
			}
		})
	}
}

func TestResponsesUnusableOutput(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		want       error
	}{
		{"no output", `{"status":"completed","output":[]}`, ErrIncomplete},
		{"only tools", `{"output":[{"type":"function_call","arguments":"隐藏"},{"type":"reasoning","summary":[]}]}`, ErrIncomplete},
		{"no visible parts", `{"output":[{"type":"message","content":[{"type":"reasoning_text","text":"隐藏"}]}]}`, ErrIncomplete},
		{"blank", `{"output":[{"type":"message","content":[{"type":"output_text","text":" \n"}]}]}`, ErrIncomplete},
		{"content filter", `{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[{"type":"message","content":[{"type":"output_text","text":"隐藏"}]}]}`, ErrIncomplete},
		{"unfinished item", `{"status":"completed","output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"部分"}]}]}`, ErrIncomplete},
		{"cancelled", `{"status":"cancelled"}`, ErrIncomplete},
		{"pending", `{"status":"in_progress"}`, ErrIncomplete},
		{"unsupported status", `{"status":"unexpected"}`, ErrInvalid},
		{"server failure", `{"status":"failed","error":{"code":"server_error","message":"隐藏"}}`, ErrUnavailable},
		{"request error", `{"error":{"type":"invalid_request_error","message":"隐藏"}}`, ErrInvalid},
		{"authorization code", `{"error":{"type":"invalid_request_error","code":"invalid_api_key","message":"隐藏"}}`, ErrUnauthorized},
		{"bad parts", `{"output":[{"type":"message","content":"隐藏"}]}`, ErrInvalid},
		{"missing text after valid part", `{"output":[{"type":"message","content":[{"type":"output_text","text":"部分"},{"type":"output_text"}]}]}`, ErrInvalid},
		{"null refusal after valid part", `{"output":[{"type":"message","content":[{"type":"output_text","text":"部分"},{"type":"refusal","refusal":null}]}]}`, ErrInvalid},
		{"bad output", `{"output":{}}`, ErrInvalid},
		{"null", "null", ErrInvalid},
		{"invalid UTF-8", "{\"status\":\"\xff\"}", ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, done, err := responsesTestCodec(t).Decode("", []byte(tc.data), false)
			if text != "" || done || err != tc.want {
				t.Fatalf("expected only the sentinel %v", tc.want)
			}
		})
	}
}
