package modelapi

import "net/http"

// codec describes one upstream request and its per-request response decoder.
// Decode is called serially with a whole SSE event, or once for non-streaming JSON.
// Data includes the literal [DONE] when a provider uses that marker.
type codec struct {
	Path    string
	Headers http.Header
	Body    any
	Decode  func(event string, data []byte, stream bool) (text string, done bool, err error)
}
