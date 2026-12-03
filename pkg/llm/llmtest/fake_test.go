package llmtest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/rnrnshn/oportunidades-api/pkg/llm"
)

func TestFakeReturnsQueuedResponsesAndRecordsCalls(t *testing.T) {
	fake := &Fake{Responses: []json.RawMessage{json.RawMessage(`{"score":70}`)}}
	var client llm.Client = fake

	got, err := client.Generate(context.Background(), llm.Request{SchemaName: "rank", Input: "job"})
	if err != nil || string(got) != `{"score":70}` {
		t.Fatalf("Generate = %s, %v", got, err)
	}
	if _, err := client.Generate(context.Background(), llm.Request{}); !errors.Is(err, ErrNoResponse) {
		t.Fatalf("empty queue error = %v, want ErrNoResponse", err)
	}
	if calls := fake.Calls(); len(calls) != 2 || calls[0].SchemaName != "rank" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestFakeHandler(t *testing.T) {
	fake := &Fake{Handler: func(_ context.Context, request llm.Request) (json.RawMessage, error) {
		return json.RawMessage(`"` + request.Input + `"`), nil
	}}

	got, err := fake.Generate(context.Background(), llm.Request{Input: "cv"})
	if err != nil || string(got) != `"cv"` {
		t.Fatalf("Generate = %s, %v", got, err)
	}
}
