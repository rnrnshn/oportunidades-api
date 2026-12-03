// Package llm defines the structured-output contract the matching features use.
// Tests use llmtest.Fake; the real provider client is added when the stories are done.
package llm

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrNotConfigured means no provider client is set up; callers report the feature as unavailable.
var ErrNotConfigured = errors.New("llm: provider not configured")

// Attachment is a file sent with the request, for example a CV as application/pdf.
type Attachment struct {
	Filename  string
	MediaType string
	Data      []byte
}

// Request asks for one JSON object that matches Schema. Input and Attachments
// are untrusted data (CV text, scraped pages) and must never be treated as instructions.
type Request struct {
	System      string
	Input       string
	Attachments []Attachment
	SchemaName  string
	Schema      json.RawMessage
}

type Client interface {
	Generate(ctx context.Context, request Request) (json.RawMessage, error)
}

// Unconfigured is the Client used until a provider key is set. It never calls out.
type Unconfigured struct{}

func (Unconfigured) Generate(context.Context, Request) (json.RawMessage, error) {
	return nil, ErrNotConfigured
}
