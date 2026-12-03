// Package llm defines the structured-output contract the matching features use.
// The OpenAI implementation lives beside it; tests use llmtest.Fake.
package llm

import (
	"context"
	"encoding/json"
)

// Request asks for one JSON object that matches Schema. Input is untrusted data
// (CV text, scraped pages) and must never be treated as instructions.
type Request struct {
	System     string
	Input      string
	SchemaName string
	Schema     json.RawMessage
}

type Client interface {
	Generate(ctx context.Context, request Request) (json.RawMessage, error)
}
