package modelapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"
)

func responsesCodec(target Target, messages []Message) (codec, error) {
	if strings.TrimSpace(target.Model) == "" || target.APIKey == "" ||
		strings.ContainsAny(target.APIKey, " \t\r\n") || len(messages) == 0 {
		return codec{}, ErrInvalid
	}
	type responsesInput struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	input := make([]responsesInput, len(messages))
	for i, m := range messages {
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Text) == "" || !utf8.ValidString(m.Text) {
			return codec{}, ErrInvalid
		}
		input[i] = responsesInput{Role: m.Role, Content: m.Text}
	}
	var decoder responsesDecoder
	return codec{
		Path:    "/responses",
		Headers: http.Header{"Authorization": {"Bearer " + target.APIKey}},
		Body: map[string]any{
			"model": target.Model, "input": input,
			"stream": true, "store": false,
		},
		Decode: decoder.responsesDecode,
	}, nil
}

type responsesDecoder struct {
	sent      strings.Builder
	completed bool
}

type responsesResult struct {
	Status     string          `json:"status"`
	Error      *responsesError `json:"error"`
	Incomplete *struct{}       `json:"incomplete_details"`
	Output     []struct {
		Type    string          `json:"type"`
		Role    string          `json:"role"`
		Status  string          `json:"status"`
		Content json.RawMessage `json:"content"`
	} `json:"output"`
}

type responsesError struct {
	Code string `json:"code"`
	Type string `json:"type"`
}

// Only classify machine-readable codes. Upstream messages may contain secrets.
func responsesFailure(e *responsesError) error {
	if e == nil {
		return ErrUnavailable
	}
	for _, code := range []string{e.Code, e.Type} {
		switch code {
		case "invalid_api_key", "authentication_error", "permission_denied", "insufficient_permissions":
			return ErrUnauthorized
		case "rate_limit_exceeded", "rate_limit_error", "insufficient_quota":
			return ErrLimited
		case "invalid_request_error", "invalid_prompt", "context_length_exceeded", "model_not_found":
			return ErrInvalid
		}
	}
	return ErrUnavailable
}

// Decode only fields selected by the event or part type. Missing and null
// strings would otherwise silently turn a malformed answer into a shorter one.
func responsesString(raw json.RawMessage) (string, error) {
	var text *string
	if json.Unmarshal(raw, &text) != nil || text == nil {
		return "", ErrInvalid
	}
	return *text, nil
}

func (d *responsesDecoder) responsesDecode(event string, data []byte, stream bool) (string, bool, error) {
	if d.completed {
		return "", true, nil
	}
	data = bytes.TrimSpace(data)
	if stream && bytes.Equal(data, []byte("[DONE]")) {
		// Only response.completed confirms a complete Responses stream.
		return "", false, ErrIncomplete
	}
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return "", false, ErrInvalid
	}
	if !stream {
		var result responsesResult
		if json.Unmarshal(data, &result) != nil {
			return "", false, ErrInvalid
		}
		return d.responsesFinish(result)
	}

	var frame struct {
		Type     string          `json:"type"`
		Delta    json.RawMessage `json:"delta"`
		Code     string          `json:"code"`
		Error    *responsesError `json:"error"`
		Response responsesResult `json:"response"`
	}
	if json.Unmarshal(data, &frame) != nil {
		return "", false, ErrInvalid
	}
	if event == "" || event == "message" {
		event = frame.Type
	} else if frame.Type != "" && event != frame.Type {
		return "", false, ErrInvalid
	}
	if frame.Error != nil {
		return "", false, responsesFailure(frame.Error)
	}
	switch event {
	case "response.output_text.delta", "response.refusal.delta":
		delta, err := responsesString(frame.Delta)
		if err != nil {
			return "", false, err
		}
		d.sent.WriteString(delta)
		return delta, false, nil
	case "response.completed":
		return d.responsesFinish(frame.Response)
	case "response.incomplete":
		return "", false, ErrIncomplete
	case "response.failed":
		return "", false, responsesFailure(frame.Response.Error)
	case "error", "response.error":
		return "", false, responsesFailure(&responsesError{Code: frame.Code})
	case "":
		return "", false, ErrInvalid
	default:
		// Item and part snapshots repeat deltas. Reasoning and tools stay private.
		return "", false, nil
	}
}

func (d *responsesDecoder) responsesFinish(result responsesResult) (string, bool, error) {
	if result.Error != nil || result.Status == "failed" {
		return "", false, responsesFailure(result.Error)
	}
	if result.Incomplete != nil {
		return "", false, ErrIncomplete
	}
	switch result.Status {
	case "", "completed":
	case "incomplete", "cancelled", "queued", "in_progress":
		return "", false, ErrIncomplete
	default:
		return "", false, ErrInvalid
	}

	var full strings.Builder
	for _, item := range result.Output {
		if item.Type != "message" || (item.Role != "" && item.Role != "assistant") {
			continue
		}
		if item.Status != "" && item.Status != "completed" {
			return "", false, ErrIncomplete
		}
		var parts []struct {
			Type    string          `json:"type"`
			Text    json.RawMessage `json:"text"`
			Refusal json.RawMessage `json:"refusal"`
		}
		if json.Unmarshal(item.Content, &parts) != nil {
			return "", false, ErrInvalid
		}
		for _, part := range parts {
			var raw json.RawMessage
			switch part.Type {
			case "output_text":
				raw = part.Text
			case "refusal":
				raw = part.Refusal
			default:
				continue
			}
			text, err := responsesString(raw)
			if err != nil {
				return "", false, err
			}
			full.WriteString(text)
		}
	}

	// A compact completion may omit output. A full snapshot may only extend
	// the visible prefix, since the caller cannot retract previous callbacks.
	text := full.String()
	if result.Output == nil {
		text = d.sent.String()
	}
	suffix, ok := strings.CutPrefix(text, d.sent.String())
	if !ok || strings.TrimSpace(text) == "" {
		return "", false, ErrIncomplete
	}
	d.completed = true
	return suffix, true, nil
}
