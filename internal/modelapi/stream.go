package modelapi

import (
	"context"
	"net/http"
)

// Stream keeps independent API work buildable until the protocol adapters land.
// The initial implementation fails closed and makes no network calls.
func Stream(_ context.Context, _ *http.Client, _ Target, _ []Message, _ func(string) error) error {
	return ErrUnavailable
}

var _ Generator = Stream
