package modelapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"
)

type messagesInput struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func messagesCodec(target Target, history []Message) (codec, error) {
	if strings.TrimSpace(target.Model) == "" || strings.TrimSpace(target.APIKey) == "" ||
		strings.ContainsAny(target.APIKey, "\r\n") || len(history) == 0 {
		return codec{}, ErrInvalid
	}
	input := make([]messagesInput, len(history))
	for i, m := range history {
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Text) == "" || !utf8.ValidString(m.Text) {
			return codec{}, ErrInvalid
		}
		input[i] = messagesInput{Role: m.Role, Content: m.Text}
	}
	headers := make(http.Header)
	headers.Set("x-api-key", target.APIKey)
	headers.Set("anthropic-version", "2023-06-01")
	var decoder messagesDecoder
	return codec{
		Path:    "/messages",
		Headers: headers,
		Body: map[string]any{
			"model":      target.Model,
			"messages":   input,
			"max_tokens": 4096,
			"stream":     true,
		},
		Decode: decoder.messagesDecode,
	}, nil
}

// Only text fields from explicit text blocks are eligible for display.
type messagesBlock struct {
	Type string  `json:"type"`
	Text *string `json:"text"`
}

func (b messagesBlock) messagesText() (string, error) {
	switch b.Type {
	case "text":
		if b.Text == nil {
			return "", ErrInvalid
		}
		return *b.Text, nil
	case "thinking", "redacted_thinking":
		return "", nil
	case "":
		return "", ErrInvalid
	default:
		// A text-only client cannot complete a tool call or use its result.
		return "", ErrIncomplete
	}
}

type messagesResponse struct {
	Type       string          `json:"type"`
	Role       string          `json:"role"`
	StopReason string          `json:"stop_reason"`
	Content    []messagesBlock `json:"content"`
	Error      *struct {
		Type string `json:"type"`
	} `json:"error"`

	Message struct {
		Role string `json:"role"`
	} `json:"message"`
	Index *int          `json:"index"`
	Block messagesBlock `json:"content_block"`
	Delta struct {
		Type       string  `json:"type"`
		Text       *string `json:"text"`
		StopReason string  `json:"stop_reason"`
	} `json:"delta"`
}

func messagesError(kind string) error {
	switch kind {
	case "authentication_error", "permission_error":
		return ErrUnauthorized
	case "rate_limit_error":
		return ErrLimited
	case "invalid_request_error", "not_found_error", "request_too_large":
		return ErrInvalid
	default:
		return ErrUnavailable
	}
}

// Refusals, token/context limits, pauses and tool turns are incomplete.
func messagesComplete(reason string) bool {
	return reason == "end_turn" || reason == "stop_sequence"
}

func messagesFull(r messagesResponse) (string, bool, error) {
	if r.Type != "message" || r.Role != "assistant" {
		return "", false, ErrInvalid
	}
	if !messagesComplete(r.StopReason) {
		return "", false, ErrIncomplete
	}
	var out strings.Builder
	for _, block := range r.Content {
		text, err := block.messagesText()
		if err != nil {
			return "", false, err
		}
		out.WriteString(text)
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", false, ErrIncomplete
	}
	return out.String(), true, nil
}

// Each generation owns one decoder. Keep only the active block and progress,
// so a delta cannot be attributed to a different block or replay prior text.
type messagesDecoder struct {
	started bool
	index   int
	block   string
	visible bool
	stopped bool
	closed  bool
}

func (d *messagesDecoder) messagesDecode(event string, data []byte, stream bool) (text string, done bool, err error) {
	if d.closed {
		return "", false, ErrInvalid
	}
	defer func() { d.closed = done || err != nil }()

	var r messagesResponse
	if !utf8.Valid(data) || json.Unmarshal(data, &r) != nil || r.Type == "" {
		return "", false, ErrInvalid
	}
	if stream && event != "" && event != r.Type {
		return "", false, ErrInvalid
	}
	if r.Error != nil {
		return "", false, messagesError(r.Error.Type)
	}
	if r.Type == "error" {
		return "", false, ErrUnavailable
	}
	if !stream {
		return messagesFull(r)
	}
	switch r.Type {
	case "ping":
		return "", false, nil
	case "message_start":
		if d.started || r.Message.Role != "assistant" {
			return "", false, ErrInvalid
		}
		d.started = true
	case "content_block_start", "content_block_delta", "content_block_stop":
		if !d.started || d.stopped || r.Index == nil || *r.Index != d.index {
			return "", false, ErrInvalid
		}
		text, err := d.messagesBlockEvent(r)
		d.visible = d.visible || strings.TrimSpace(text) != ""
		return text, false, err
	case "message_delta":
		if !d.started || d.block != "" {
			return "", false, ErrInvalid
		}
		if reason := r.Delta.StopReason; reason != "" {
			if !messagesComplete(reason) {
				return "", false, ErrIncomplete
			}
			d.stopped = true
		}
	case "message_stop":
		if !d.stopped || !d.visible || d.block != "" {
			return "", false, ErrIncomplete
		}
		return "", true, nil
	}
	// Unknown event types can be added without a version change.
	return "", false, nil
}

func (d *messagesDecoder) messagesBlockEvent(r messagesResponse) (string, error) {
	if r.Type == "content_block_start" {
		if d.block != "" {
			return "", ErrInvalid
		}
		d.block = r.Block.Type
		return r.Block.messagesText()
	}
	if d.block == "" {
		return "", ErrInvalid
	}
	if r.Type == "content_block_stop" {
		d.block = ""
		d.index++
		return "", nil
	}
	switch r.Delta.Type {
	case "text_delta":
		if d.block != "text" || r.Delta.Text == nil {
			return "", ErrInvalid
		}
		return *r.Delta.Text, nil
	case "input_json_delta":
		return "", ErrIncomplete
	case "":
		return "", ErrInvalid
	}
	// Thinking, signatures and citation metadata are never answer text.
	return "", nil
}
