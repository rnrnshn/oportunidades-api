// Package llmtest provides a fake llm.Client for tests.
package llmtest

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/rnrnshn/oportunidades-api/pkg/llm"
)

// Fake records every request and answers with Handler. Without a Handler it
// returns the queued Responses in order, then an error.
type Fake struct {
	Handler   func(ctx context.Context, request llm.Request) (json.RawMessage, error)
	Responses []json.RawMessage

	mu    sync.Mutex
	calls []llm.Request
}

var ErrNoResponse = errors.New("llmtest: no response queued")

func (f *Fake) Generate(ctx context.Context, request llm.Request) (json.RawMessage, error) {
	f.mu.Lock()
	f.calls = append(f.calls, request)
	handler := f.Handler
	var next json.RawMessage
	if handler == nil && len(f.Responses) > 0 {
		next, f.Responses = f.Responses[0], f.Responses[1:]
	}
	f.mu.Unlock()

	if handler != nil {
		return handler(ctx, request)
	}
	if next == nil {
		return nil, ErrNoResponse
	}
	return next, nil
}

func (f *Fake) Calls() []llm.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]llm.Request(nil), f.calls...)
}
