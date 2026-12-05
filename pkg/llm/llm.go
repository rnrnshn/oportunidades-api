// Package llm defines the structured-output contract the matching features use.
// Providers (Anthropic, OpenAI) implement Client and are chosen with FromEnv; tests use llmtest.Fake.
package llm

import (
	"context"
	"encoding/json"
	"errors"
)

var (
	// ErrNotConfigured means no provider client is set up; callers report the feature as unavailable.
	ErrNotConfigured = errors.New("llm: provider not configured")
	// ErrRefused means the provider declined the request (safety classifier or policy).
	ErrRefused = errors.New("llm: request refused by the provider")
	// ErrTruncated means the answer hit the output limit and is not complete JSON.
	ErrTruncated = errors.New("llm: response truncated")
)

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
