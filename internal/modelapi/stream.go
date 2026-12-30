package modelapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"
)

var _ Generator = Stream

const (
	streamMaxRequest = 2 << 20
	streamTimeout    = 5 * time.Minute
)

// Stream sends one generation request and delivers visible text in order.
func Stream(ctx context.Context, client *http.Client, target Target, messages []Message, emit func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var c codec
	var err error
	switch target.Protocol {
	case "chat":
		c, err = chatCodec(target, messages)
	case "responses":
		c, err = responsesCodec(target, messages)
	case "messages":
		c, err = messagesCodec(target, messages)
	default:
		return ErrInvalid
	}
	if err != nil {
		return streamError(ctx, err, ErrInvalid)
	}
	return streamWithCodec(ctx, client, target.Endpoint, c, emit)
}

func streamWithCodec(ctx context.Context, client *http.Client, endpoint string, c codec, emit func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if client == nil || c.Decode == nil || emit == nil ||
		!strings.HasPrefix(c.Path, "/") || strings.HasPrefix(c.Path, "//") ||
		strings.ContainsAny(c.Path, "?#\\") {
		return ErrInvalid
	}
	body, err := json.Marshal(c.Body)
	if err != nil || len(body) > streamMaxRequest {
		return ErrInvalid
	}
	url := strings.TrimRight(endpoint, "/") + c.Path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil || req.URL.Scheme != "https" || req.URL.Hostname() == "" ||
		req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return ErrInvalid
	}
	// Don't offer a replayable body or mutate the adapter's headers.
	req.GetBody = nil
	for name, values := range c.Headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")

	// Share the caller's transport, but keep the profile client's short
	// timeout, cookies and redirect policy out of generation requests.
	upstream := *client
	upstream.Timeout = streamTimeout
	upstream.Jar = nil
	upstream.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := upstream.Do(req)
	if err != nil {
		return streamError(ctx, err, ErrUnavailable)
	}
	defer resp.Body.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return streamStatus(resp.StatusCode)
	}
	out := streamOutput{ctx: ctx, codec: c, emit: emit}
	contentType := resp.Header.Get("Content-Type")
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil && contentType != "" {
		return ErrInvalid
	}
	switch {
	case media == "text/event-stream":
		return out.readSSE(resp.Body)
	case media == "", media == "application/json", strings.HasSuffix(media, "+json"):
		return out.readJSON(resp.Body, resp.ContentLength)
	default:
		return ErrInvalid
	}
}

func streamStatus(status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	case http.StatusTooManyRequests:
		return ErrLimited
	case http.StatusRequestTimeout:
		return ErrUnavailable
	}
	if status >= 400 && status < 500 {
		return ErrInvalid
	}
	return ErrUnavailable
}

// Never wrap provider errors. They may include the URL, headers or response.
func streamError(ctx context.Context, err, fallback error) error {
	if cause := ctx.Err(); cause != nil {
		return cause
	}
	for _, safe := range []error{
		context.Canceled, context.DeadlineExceeded,
		ErrUnauthorized, ErrLimited, ErrInvalid, ErrIncomplete, ErrUnavailable,
	} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	// A URL error only checks its immediate cause for Timeout.
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if t, ok := cause.(interface{ Timeout() bool }); ok && t.Timeout() {
			return context.DeadlineExceeded
		}
	}
	return fallback
}
