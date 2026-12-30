package modelapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

type streamTestReadFunc func([]byte) (int, error)

func (f streamTestReadFunc) Read(p []byte) (int, error) { return f(p) }

func TestStreamDeliversBeforeNextRead(t *testing.T) {
	var received string
	reads := 0
	src := streamTestReadFunc(func(p []byte) (int, error) {
		reads++
		switch reads {
		case 1:
			return copy(p, "data: first\r\r"), nil
		case 2:
			if received != "first" {
				t.Fatal("first event buffered until the next read")
			}
			return copy(p, "data: [DONE]\r\r"), nil
		default:
			t.Fatal("read past the terminal event")
			return 0, io.EOF
		}
	})
	client := streamTestClient(t, 200, "text/event-stream", src)
	err := streamWithCodec(t.Context(), client, streamTestEndpoint, streamTestCodec(), func(text string) error {
		received += text
		return nil
	})
	if err != nil || reads != 2 || received != "first" {
		t.Fatal("incorrect live delivery")
	}
}

func TestStreamCancelDuringRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src := streamTestReadFunc(func(p []byte) (int, error) {
		cancel()
		return copy(p, "data: first\n\ndata: [DONE]\n\n"), nil
	})
	client := streamTestClient(t, 200, "text/event-stream", src)
	err := streamWithCodec(ctx, client, streamTestEndpoint, streamTestCodec(), func(string) error {
		t.Fatal("callback after cancellation")
		return nil
	})
	if err != context.Canceled {
		t.Fatal("read cancellation lost")
	}
}

func TestStreamFragments(t *testing.T) {
	const wire = "\xef\xbb\xbf: keepalive\r\n\r\n\n" +
		"event: stale\ndata:\n\nid: 7\nretry: 500\n\n" +
		"event: previous\r\nevent: delta\r\ndata:  你\r\n:ok\r\ndata\r\ndata:好 \r\n\r\n" +
		"data: next\r\r" +
		"event:end\ndata: [DONE]\n\n" +
		"data: ignored\n\n"
	type frame struct{ event, data string }
	want := []frame{{"delta", " 你\n\n好 "}, {"", "next"}, {"end", "[DONE]"}}
	for _, tc := range []struct {
		name string
		src  io.Reader
	}{
		{"single byte", iotest.OneByteReader(strings.NewReader(wire))},
		{"coalesced with EOF", iotest.DataErrReader(strings.NewReader(wire))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := streamTestClient(t, 200, "Text/Event-Stream; charset=utf-8", tc.src)
			c := streamTestCodec()
			var got []frame
			c.Decode = func(event string, data []byte, stream bool) (string, bool, error) {
				if !stream {
					t.Fatal("SSE decoded as JSON")
				}
				got = append(got, frame{event, string(data)})
				if string(data) == "[DONE]" {
					return "尾", true, nil
				}
				return string(data), false, nil
			}
			var parts []string
			err := streamWithCodec(t.Context(), client, streamTestEndpoint, c, func(text string) error {
				parts = append(parts, text)
				return nil
			})
			if err != nil || !slices.Equal(got, want) || !slices.Equal(parts, []string{" 你\n\n好 ", "next", "尾"}) {
				t.Fatalf("frames = %q, callbacks = %q, err = %v", got, parts, err)
			}
		})
	}
}

func TestStreamIncomplete(t *testing.T) {
	const sse = "text/event-stream"
	const ordinary = "application/json"
	const partial = "data: part\n\n"
	for _, tc := range []struct {
		name, media string
		src         io.Reader
		received    string
		want        error
	}{
		{"empty", sse, strings.NewReader(""), "", ErrIncomplete},
		{"no text", sse, strings.NewReader(": ping\n\ndata: [DONE]\n\n"), "", ErrIncomplete},
		{"no terminal", sse, strings.NewReader(partial), "part", ErrIncomplete},
		{"unfinished event", sse, strings.NewReader(partial + "data: [DONE]\n"), "part", ErrIncomplete},
		{"cut UTF8", sse, strings.NewReader(partial + "data: \xe4\xbd"), "part", ErrIncomplete},
		{"invalid UTF8", sse, strings.NewReader("data: \xff\n\n"), "", ErrInvalid},
		{"broken read", sse, io.MultiReader(strings.NewReader(partial), iotest.ErrReader(errors.New("private"))), "part", ErrIncomplete},
		{"JSON empty", ordinary, strings.NewReader(" \n"), "", ErrIncomplete},
		{"JSON cut", ordinary, io.MultiReader(strings.NewReader("{}"), iotest.ErrReader(io.ErrUnexpectedEOF)), "", ErrIncomplete},
		{"JSON malformed", ordinary, strings.NewReader("{"), "", ErrInvalid},
		{"JSON trailing", ordinary, strings.NewReader("{}{}"), "", ErrInvalid},
		{"invalid media type", "application/json; =", strings.NewReader("{}"), "", ErrInvalid},
		{"HTML", "text/html", strings.NewReader("private"), "", ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := streamTestClient(t, 200, tc.media, tc.src)
			var received strings.Builder
			err := streamWithCodec(t.Context(), client, streamTestEndpoint, streamTestCodec(), func(text string) error {
				received.WriteString(text)
				return nil
			})
			if err != tc.want || received.String() != tc.received {
				t.Fatal("incorrect failure or partial output")
			}
		})
	}
}

func TestStreamDeliveryOrder(t *testing.T) {
	callbackErr := errors.New("stop writing")
	for _, tc := range []struct {
		name           string
		text           string
		done           bool
		decodeErr      error
		callbackErr    error
		want           error
		cancel, asJSON bool
	}{
		{name: "decoder wins", text: "hidden", done: true, decodeErr: fmt.Errorf("private: %w", ErrLimited), want: ErrLimited},
		{name: "unknown decoder error", text: "hidden", done: true, decodeErr: errors.New("private"), want: ErrInvalid},
		{name: "callback before done", text: "part", done: true, callbackErr: callbackErr, want: callbackErr},
		{name: "callback aborts early", text: "part", callbackErr: callbackErr, want: callbackErr},
		{name: "cancel before next frame", text: "part", cancel: true, want: context.Canceled},
		{name: "cancel during last callback", text: "part", done: true, cancel: true, want: context.Canceled},
		{name: "JSON without terminal", text: "part", asJSON: true, want: ErrIncomplete},
		{name: "JSON without text", asJSON: true, done: true, want: ErrIncomplete},
		{name: "only whitespace", text: " \n", done: true, want: ErrIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			media, wire := "text/event-stream", "data: a\n\ndata: b\n\n"
			if tc.asJSON {
				media, wire = "application/json", "{}"
			}
			client := streamTestClient(t, 200, media, strings.NewReader(wire))
			c := streamTestCodec()
			decodes, emits := 0, 0
			c.Decode = func(string, []byte, bool) (string, bool, error) {
				decodes++
				return tc.text, tc.done, tc.decodeErr
			}
			err := streamWithCodec(ctx, client, streamTestEndpoint, c, func(text string) error {
				emits++
				if text != tc.text {
					t.Fatal("unexpected callback text")
				}
				if tc.cancel {
					cancel()
				}
				return tc.callbackErr
			})
			wantEmits := 0
			if tc.decodeErr == nil && tc.text != "" {
				wantEmits = 1
			}
			if err != tc.want || decodes != 1 || emits != wantEmits {
				t.Fatalf("unexpected result, decodes = %d, callbacks = %d", decodes, emits)
			}
		})
	}
}

func TestStreamResponseLimits(t *testing.T) {
	const media = "text/event-stream"
	const end = "data: [DONE]\n\n"
	const prefix = "data: "
	fullText := strings.Repeat("字", streamMaxText/3) + "x"
	fullJSON := "{}" + strings.Repeat(" ", streamMaxJSON-2)
	for _, tc := range []struct {
		name, media, body string
		want              error
		bytes             int
	}{
		{"JSON exact", "application/json", fullJSON, nil, 2},
		{"JSON overflow", "application/json", fullJSON + " ", ErrInvalid, 0},
		{"single line", media, prefix + strings.Repeat("x", streamMaxEvent), ErrInvalid, 0},
		{"many short lines", media, strings.Repeat("data: x\n", streamMaxEvent/8+1) + "\n", ErrInvalid, 0},
		{"total including heartbeats", media, strings.Repeat(": ping\n\n", streamMaxSSE/8) + end, ErrInvalid, 0},
		{"text exact", media, prefix + fullText + "\n\n" + end, nil, streamMaxText},
		{"text overflow", media, prefix + fullText + "\n\ndata: 字\n\n" + end, ErrInvalid, streamMaxText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := streamTestClient(t, 200, tc.media, strings.NewReader(tc.body))
			c := streamTestCodec()
			if tc.media == "application/json" {
				c.Decode = func(_ string, data []byte, _ bool) (string, bool, error) {
					return strings.TrimSpace(string(data)), true, nil
				}
			}
			received := 0
			err := streamWithCodec(t.Context(), client, streamTestEndpoint, c, func(text string) error {
				received += len(text)
				return nil
			})
			if err != tc.want || received != tc.bytes {
				t.Fatalf("err = %v, received %d bytes", err, received)
			}
		})
	}
}
