// Package modelapi defines the text-generation boundary for the chat service.
package modelapi

import (
	"context"
	"errors"
	"net/http"
)

// Target is assembled exclusively by the server. Never log Target or its API key.
type Target struct {
	Endpoint string
	Protocol string
	Model    string
	APIKey   string `json:"-"`
}

type Message struct {
	Role string
	Text string
}

type Generator func(context.Context, *http.Client, Target, []Message, func(string) error) error

var (
	ErrUnavailable  = errors.New("model service unavailable")
	ErrUnauthorized = errors.New("model service denied access")
	ErrLimited      = errors.New("model service rate limited")
	ErrInvalid      = errors.New("invalid model request or response")
	ErrIncomplete   = errors.New("incomplete model output")
)
