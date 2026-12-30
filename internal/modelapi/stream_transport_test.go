package modelapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const streamTestEndpoint = "https://provider.invalid/base/v1"

type streamTestTransport func(*http.Request) (*http.Response, error)

func (f streamTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type streamTestBody struct {
	io.Reader
	closed bool
}

func (b *streamTestBody) Close() error {
	b.closed = true
	return nil
}

// All successful RoundTrips must be single-shot, even when reading fails.
func streamTestClient(t *testing.T, status int, media string, src io.Reader) *http.Client {
	t.Helper()
	body := &streamTestBody{Reader: src}
	calls := 0
	t.Cleanup(func() {
		if calls != 1 || !body.closed {
			t.Errorf("round trips = %d, response closed = %t", calls, body.closed)
		}
	})
	return &http.Client{Transport: streamTestTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		calls++
		if calls != 1 {
			t.Fatal("unexpected redirect or retry")
		}
		h := make(http.Header)
		if media != "" {
			h.Set("Content-Type", media)
		}
		if status >= 300 && status < 400 {
			h.Set("Location", "https://other.invalid/")
		}
		return &http.Response{StatusCode: status, Header: h, Body: body, ContentLength: -1}, nil
	})}
}

func streamTestCodec() codec {
	return codec{
		Path: "/generate",
		Body: map[string]string{"input": "你好"},
		Decode: func(_ string, data []byte, stream bool) (string, bool, error) {
			if string(data) == "[DONE]" {
				return "", true, nil
			}
			return string(data), !stream, nil
		},
	}
}

func streamTestDiscard(string) error { return nil }

func TestStreamRequestAndJSON(t *testing.T) {
	const payload = "{\"reply\":\"一\"}\n"
	for _, media := range []string{"application/json; charset=utf-8", "application/vendor+json", ""} {
		t.Run(media, func(t *testing.T) {
			c := streamTestCodec()
			c.Headers = http.Header{
				"x-api-key": {"example-value"}, "X-Version": {"1"},
				"Content-Type": {"ignored"}, "Accept": {"ignored"},
			}
			decodeCalls := 0
			c.Decode = func(event string, data []byte, stream bool) (string, bool, error) {
				decodeCalls++
				if event != "" || string(data) != payload || stream {
					t.Fatal("incorrect non-streaming input")
				}
				return "一", true, nil
			}
			client := streamTestClient(t, http.StatusCreated, media, iotest.OneByteReader(strings.NewReader(payload)))
			inner := client.Transport
			client.Transport = streamTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPost || req.URL.String() != streamTestEndpoint+"/generate" || req.GetBody != nil {
					t.Fatal("unexpected request method, URL or replayable body")
				}
				if req.Header.Get("X-Api-Key") != "example-value" || req.Header.Get("X-Version") != "1" ||
					req.Header.Get("Content-Type") != "application/json" || req.Header.Get("Accept") != "text/event-stream, application/json" {
					t.Fatal("incorrect request headers")
				}
				data, err := io.ReadAll(req.Body)
				if err != nil || string(data) != "{\"input\":\"你好\"}" {
					t.Fatal("incorrect JSON request")
				}
				return inner.RoundTrip(req)
			})
			client.Timeout = time.Nanosecond
			var output []string
			err := streamWithCodec(t.Context(), client, streamTestEndpoint+"///", c, func(text string) error {
				output = append(output, text)
				return nil
			})
			if err != nil || decodeCalls != 1 || len(output) != 1 || output[0] != "一" {
				t.Fatalf("JSON delivery failed, decode calls = %d, callbacks = %d", decodeCalls, len(output))
			}
			if client.Timeout != time.Nanosecond || client.CheckRedirect != nil ||
				c.Headers.Get("Content-Type") != "ignored" || c.Headers.Get("Accept") != "ignored" {
				t.Fatal("shared client or headers modified")
			}
		})
	}
}

func TestStreamRejectBeforeSend(t *testing.T) {
	client := &http.Client{Transport: streamTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid input reached transport")
		return nil, nil
	})}
	if Stream(t.Context(), client, Target{Protocol: "unknown"}, nil, streamTestDiscard) != ErrInvalid {
		t.Fatal("unknown protocol accepted")
	}
	for _, path := range []string{"", "chat", "//other.invalid", "https://other.invalid/", "/a#b", "/a?b"} {
		c := streamTestCodec()
		c.Path = path
		if streamWithCodec(t.Context(), client, streamTestEndpoint, c, streamTestDiscard) != ErrInvalid {
			t.Fatal("invalid path accepted")
		}
	}
	for _, endpoint := range []string{"http://provider.invalid", "https://user@provider.invalid", "https://%zz.invalid"} {
		if streamWithCodec(t.Context(), client, endpoint, streamTestCodec(), streamTestDiscard) != ErrInvalid {
			t.Fatal("invalid endpoint accepted or raw URL error escaped")
		}
	}
	for _, body := range []any{make(chan int), strings.Repeat("x", streamMaxRequest-1)} {
		c := streamTestCodec()
		c.Body = body
		if streamWithCodec(t.Context(), client, streamTestEndpoint, c, streamTestDiscard) != ErrInvalid {
			t.Fatal("unencodable or oversized JSON request accepted")
		}
	}
}

func TestStreamStatusAndRedirect(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{301, ErrUnavailable}, {302, ErrUnavailable}, {303, ErrUnavailable},
		{307, ErrUnavailable}, {308, ErrUnavailable}, {400, ErrInvalid},
		{401, ErrUnauthorized}, {403, ErrUnauthorized}, {404, ErrInvalid},
		{408, ErrUnavailable}, {422, ErrInvalid}, {429, ErrLimited},
		{500, ErrUnavailable}, {503, ErrUnavailable},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			client := streamTestClient(t, tc.status, "text/event-stream", strings.NewReader("data: private\n\n"))
			client.CheckRedirect = func(*http.Request, []*http.Request) error {
				t.Fatal("redirect policy of shared client called")
				return nil
			}
			c := streamTestCodec()
			c.Decode = func(string, []byte, bool) (string, bool, error) {
				t.Fatal("non-success body reached decoder")
				return "", false, nil
			}
			if err := streamWithCodec(t.Context(), client, streamTestEndpoint, c, streamTestDiscard); err != tc.want {
				t.Fatalf("unexpected mapping for HTTP %d", tc.status)
			}
		})
	}
}

func TestStreamTransportErrors(t *testing.T) {
	for i, tc := range []struct {
		failure error
		want    error
	}{
		{errors.New("private detail"), ErrUnavailable},
		{os.ErrDeadlineExceeded, context.DeadlineExceeded},
		{fmt.Errorf("private detail: %w", context.Canceled), context.Canceled},
		{fmt.Errorf("private detail: %w", context.DeadlineExceeded), context.DeadlineExceeded},
	} {
		c := streamTestCodec()
		c.Headers = http.Header{"Authorization": {"example-value"}}
		calls := 0
		client := &http.Client{Transport: streamTestTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			calls++
			return nil, fmt.Errorf("%s: %w", req.Header.Get("Authorization"), tc.failure)
		})}
		if err := streamWithCodec(t.Context(), client, streamTestEndpoint, c, streamTestDiscard); err != tc.want || calls != 1 {
			t.Fatalf("case %d: expected %v, got type %T after %d calls", i, tc.want, err, calls)
		}
	}
}

func TestStreamCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &http.Client{Transport: streamTestTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		cancel()
		select {
		case <-req.Context().Done():
		case <-time.After(time.Second):
			t.Fatal("caller cancellation did not reach request")
		}
		return nil, errors.New("private detail")
	})}
	if streamWithCodec(ctx, client, streamTestEndpoint, streamTestCodec(), streamTestDiscard) != context.Canceled {
		t.Fatal("in-flight cancellation lost")
	}
	if Stream(ctx, client, Target{Protocol: "chat"}, nil, streamTestDiscard) != context.Canceled {
		t.Fatal("cancellation before dispatch lost")
	}
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if streamWithCodec(expired, client, streamTestEndpoint, streamTestCodec(), streamTestDiscard) != context.DeadlineExceeded {
		t.Fatal("deadline lost")
	}
}
