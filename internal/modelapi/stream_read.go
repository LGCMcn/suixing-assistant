package modelapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	streamMaxJSON  = 2 << 20
	streamMaxSSE   = 16 << 20
	streamMaxEvent = 1 << 20
	streamMaxText  = 65536 // UTF-8 bytes per turn, including whitespace
)

// Bound bytes actually read (including comments and decompressed data).
// Probe one extra byte so an exact-limit JSON response can still reach EOF.
type streamReader struct {
	ctx  context.Context
	src  io.Reader
	left int
}

func (r *streamReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(p[:min(len(p), r.left+1)])
	if n > r.left {
		n, err = r.left, ErrInvalid
	}
	r.left -= n
	return n, err
}

type streamOutput struct {
	ctx     context.Context
	codec   codec
	emit    func(string) error
	written int
	visible bool
}

func (s *streamOutput) deliver(event string, data []byte, streaming bool) (bool, error) {
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	text, done, err := s.codec.Decode(event, data, streaming)
	if err != nil {
		return false, streamError(s.ctx, err, ErrInvalid)
	}
	if text != "" {
		if err := s.ctx.Err(); err != nil {
			return false, err
		}
		if len(text) > streamMaxText-s.written || !utf8.ValidString(text) {
			return false, ErrInvalid
		}
		if err := s.emit(text); err != nil {
			return false, err
		}
		s.written += len(text)
		s.visible = s.visible || strings.TrimSpace(text) != ""
	}
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	if done && !s.visible {
		return false, ErrIncomplete
	}
	return done, nil
}

func (s *streamOutput) readJSON(src io.Reader, length int64) error {
	if length > streamMaxJSON {
		return ErrInvalid
	}
	data, err := io.ReadAll(&streamReader{ctx: s.ctx, src: src, left: streamMaxJSON})
	if err != nil {
		return streamError(s.ctx, err, ErrIncomplete)
	}
	if len(bytes.TrimSpace(data)) == 0 || int64(len(data)) < length {
		return ErrIncomplete
	}
	if !utf8.Valid(data) || !json.Valid(data) {
		return ErrInvalid
	}
	done, err := s.deliver("", data, false)
	if err == nil && !done {
		return ErrIncomplete
	}
	return err
}

type streamEvent struct {
	name    string
	data    []byte
	hasData bool
}

func (e *streamEvent) field(line []byte) {
	name, value, _ := bytes.Cut(line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	switch string(name) {
	case "event":
		e.name = string(value)
	case "data":
		if e.hasData {
			e.data = append(e.data, '\n')
		}
		e.data = append(e.data, value...)
		e.hasData = true
	}
}

func (s *streamOutput) readSSE(src io.Reader) error {
	r := bufio.NewReader(&streamReader{ctx: s.ctx, src: src, left: streamMaxSSE})
	if head, _ := r.Peek(3); bytes.Equal(head, []byte("\xef\xbb\xbf")) {
		r.Discard(3)
	}
	var event streamEvent
	var line []byte
	var size int
	var afterCR bool
	for {
		b, err := r.ReadByte()
		if err != nil {
			// EOF never dispatches an unterminated event or implies success.
			return streamError(s.ctx, err, ErrIncomplete)
		}
		// Finish on CR immediately, even when the next byte hasn't arrived.
		if afterCR && b == '\n' {
			afterCR = false
			continue
		}
		afterCR = b == '\r'
		size++
		if size > streamMaxEvent {
			return ErrInvalid
		}
		if b != '\r' && b != '\n' {
			line = append(line, b)
			continue
		}
		if len(line) != 0 {
			if !utf8.Valid(line) {
				return ErrInvalid
			}
			event.field(line)
			line = line[:0]
			continue
		}
		if len(bytes.TrimSpace(event.data)) > 0 {
			done, err := s.deliver(event.name, event.data, true)
			if err != nil || done {
				return err
			}
		}
		event = streamEvent{}
		size = 0
	}
}
