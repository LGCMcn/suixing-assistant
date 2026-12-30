package modelapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func chatCodec(target Target, messages []Message) (codec, error) {
	if strings.TrimSpace(target.Model) == "" || target.APIKey == "" || len(messages) == 0 {
		return codec{}, ErrInvalid
	}
	for _, r := range target.APIKey {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return codec{}, ErrInvalid
		}
	}
	history := make([]chatMessage, len(messages))
	for i, m := range messages {
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Text) == "" || !utf8.ValidString(m.Text) {
			return codec{}, ErrInvalid
		}
		history[i] = chatMessage{Role: m.Role, Content: m.Text}
	}

	var decoder chatDecoder
	return codec{
		Path:    "/chat/completions",
		Headers: http.Header{"Authorization": {"Bearer " + target.APIKey}},
		Body:    map[string]any{"model": target.Model, "messages": history, "stream": true},
		Decode:  decoder.chatDecode,
	}, nil
}

// Only content is displayable. Skip reasoning and metadata; detect calls
// without retaining or interpreting their arguments.
type chatPart struct {
	chatMessage
	ToolCalls       []struct{} `json:"tool_calls"`
	ServerToolCalls []struct{} `json:"server_tool_calls"`
	FunctionCall    *struct{}  `json:"function_call"`
}

type chatFrame struct {
	Error   *json.RawMessage `json:"error"`
	Code    *json.RawMessage `json:"code"`
	Type    string           `json:"type"`
	Object  string           `json:"object"`
	Usage   *struct{}        `json:"usage"`
	Choices []struct {
		Index        int       `json:"index"`
		Delta        *chatPart `json:"delta"`
		Message      *chatPart `json:"message"`
		FinishReason string    `json:"finish_reason"`
	} `json:"choices"`
}

type chatDecoder struct {
	visible bool
	stopped bool
	closed  bool
}

func (d *chatDecoder) chatDecode(event string, data []byte, stream bool) (text string, done bool, err error) {
	if d.closed {
		return "", false, ErrInvalid
	}
	defer func() { d.closed = done || err != nil }()

	data = bytes.TrimSpace(data)
	isError := strings.EqualFold(event, "error")
	if stream && !isError && bytes.Equal(data, []byte("[DONE]")) {
		if !d.stopped {
			return "", false, ErrIncomplete
		}
		return "", true, nil
	}

	var frame chatFrame
	if !utf8.Valid(data) || json.Unmarshal(data, &frame) != nil {
		if isError {
			return "", false, ErrUnavailable
		}
		return "", false, ErrInvalid
	}
	if frame.Error != nil {
		return "", false, chatUpstreamError(*frame.Error)
	}
	if isError || frame.Code != nil || frame.Type == "error" || frame.Object == "error" {
		return "", false, chatUpstreamError(data)
	}
	if stream && len(frame.Choices) == 0 && frame.Usage != nil {
		return "", false, nil
	}
	// One request asks for a single answer. Never splice alternatives together.
	if d.stopped || len(frame.Choices) != 1 || frame.Choices[0].Index != 0 {
		return "", false, ErrInvalid
	}
	choice := frame.Choices[0]
	part, other := choice.Delta, choice.Message
	if !stream {
		part, other = choice.Message, choice.Delta
	}
	if other != nil || (part == nil && (!stream || choice.FinishReason == "")) {
		return "", false, ErrInvalid
	}
	if part != nil {
		if part.Role != "" && part.Role != "assistant" {
			return "", false, ErrInvalid
		}
		if len(part.ToolCalls) != 0 || len(part.ServerToolCalls) != 0 || part.FunctionCall != nil {
			return "", false, ErrIncomplete
		}
		text = part.Content
		d.visible = d.visible || strings.TrimSpace(text) != ""
	}

	switch choice.FinishReason {
	case "":
		if !stream {
			return "", false, ErrIncomplete
		}
	case "stop":
		if !d.visible {
			return "", false, ErrIncomplete
		}
		// The final choice can be followed by a usage or error event before [DONE].
		d.stopped = true
	case "length", "content_filter", "tool_calls", "function_call", "aborted", "insufficient_system_resource":
		return "", false, ErrIncomplete
	default:
		return "", false, ErrInvalid
	}
	return text, !stream, nil
}

// Only classify in-band errors here. The transport owns non-2xx responses.
func chatUpstreamError(data []byte) error {
	var problem struct {
		Code json.RawMessage `json:"code"`
		Type string          `json:"type"`
	}
	if json.Unmarshal(data, &problem) != nil {
		return ErrUnavailable
	}
	// Some gateways send the status as a number, others as a string.
	for _, value := range []string{strings.Trim(string(problem.Code), `"`), problem.Type} {
		switch strings.ToLower(value) {
		case "401", "403", "invalid_api_key", "invalidapikey", "access_denied", "accessdenied", "authentication_error":
			return ErrUnauthorized
		case "429", "rate_limit_exceeded", "rate_limit_error", "rate_limit", "insufficient_quota",
			"throttling", "throttling.ratequota", "throttling.allocationquota":
			return ErrLimited
		case "400", "422", "invalid_request", "invalid_request_error", "invalid_parameter", "invalidparameter":
			return ErrInvalid
		}
	}
	return ErrUnavailable
}
