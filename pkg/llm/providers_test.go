package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/option"
)

var testSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["ok"],"properties":{"ok":{"type":"boolean"}}}`)

func testRequest() Request {
	return Request{
		System: "Sistema.", Input: "Dados.", SchemaName: "test", Schema: testSchema,
		Attachments: []Attachment{{Filename: "cv.pdf", MediaType: "application/pdf", Data: []byte("%PDF-1.7")}},
	}
}

// fakeServer records the last request and answers with the given status and body.
type fakeServer struct {
	server  *httptest.Server
	status  int
	body    string
	request map[string]any
	headers http.Header
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{status: http.StatusOK}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		f.request = map[string]any{}
		_ = json.Unmarshal(raw, &f.request)
		f.headers = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.body))
	}))
	t.Cleanup(f.server.Close)
	return f
}

type providerCase struct {
	name      string
	client    func(f *fakeServer) Client
	ok        string
	refused   string
	truncated string
	notJSON   string
	check     func(t *testing.T, f *fakeServer)
}

func anthropicMessage(stopReason, text string) string {
	content, _ := json.Marshal(text)
	return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5","content":[{"type":"text","text":` + string(content) + `}],"stop_reason":"` + stopReason + `","stop_details":{"type":"refusal","category":"cyber","explanation":""},"usage":{"input_tokens":10,"output_tokens":5}}`
}

func openAIResponse(status, partType, text string) string {
	content, _ := json.Marshal(text)
	field := "text"
	if partType == "refusal" {
		field = "refusal"
	}
	reason := ``
	if status == "incomplete" {
		reason = `,"incomplete_details":{"reason":"max_output_tokens"}`
	}
	return `{"id":"resp_1","status":"` + status + `"` + reason + `,"output":[{"type":"message","content":[{"type":"` + partType + `","` + field + `":` + string(content) + `}]}]}`
}

func TestProvidersShareOneContract(t *testing.T) {
	cases := []providerCase{
		{
			name: "anthropic",
			client: func(f *fakeServer) Client {
				return NewAnthropic("test-key", "claude-opus-5", "medium", option.WithBaseURL(f.server.URL), option.WithMaxRetries(0))
			},
			ok:        anthropicMessage("end_turn", `{"ok":true}`),
			refused:   anthropicMessage("refusal", ""),
			truncated: anthropicMessage("max_tokens", `{"ok":`),
			notJSON:   anthropicMessage("end_turn", "sem json"),
			check: func(t *testing.T, f *fakeServer) {
				if f.request["model"] != "claude-opus-5" || f.request["fallbacks"] != "default" {
					t.Errorf("model/fallbacks = %v / %v", f.request["model"], f.request["fallbacks"])
				}
				if !strings.Contains(f.headers.Get("Anthropic-Beta"), "server-side-fallback-2026-07-01") {
					t.Errorf("beta header = %q", f.headers.Get("Anthropic-Beta"))
				}
				config, _ := f.request["output_config"].(map[string]any)
				format, _ := config["format"].(map[string]any)
				if format["type"] != "json_schema" || format["schema"] == nil || config["effort"] != "medium" {
					t.Errorf("output_config = %v", config)
				}
				raw, _ := json.Marshal(f.request["messages"])
				if !strings.Contains(string(raw), `"type":"document"`) || !strings.Contains(string(raw), `"media_type":"application/pdf"`) || !strings.Contains(string(raw), "JVBERi0xLjc=") {
					t.Errorf("messages = %s", raw)
				}
				system, _ := json.Marshal(f.request["system"])
				if !strings.Contains(string(system), "Sistema.") {
					t.Errorf("system = %s", system)
				}
			},
		},
		{
			name: "openai",
			client: func(f *fakeServer) Client {
				client := NewOpenAI("test-key", "test-model")
				client.baseURL = f.server.URL
				return client
			},
			ok:        openAIResponse("completed", "output_text", `{"ok":true}`),
			refused:   openAIResponse("completed", "refusal", "não"),
			truncated: openAIResponse("incomplete", "output_text", `{"ok":`),
			notJSON:   openAIResponse("completed", "output_text", "sem json"),
			check: func(t *testing.T, f *fakeServer) {
				if f.request["store"] != false || f.request["instructions"] != "Sistema." {
					t.Errorf("store/instructions = %v / %v", f.request["store"], f.request["instructions"])
				}
				text, _ := f.request["text"].(map[string]any)
				format, _ := text["format"].(map[string]any)
				if format["type"] != "json_schema" || format["strict"] != true || format["name"] != "test" {
					t.Errorf("text.format = %v", format)
				}
				raw, _ := json.Marshal(f.request["input"])
				if !strings.Contains(string(raw), `"file_data":"data:application/pdf;base64,JVBERi0xLjc="`) {
					t.Errorf("input = %s", raw)
				}
				if f.headers.Get("Authorization") != "Bearer test-key" {
					t.Errorf("authorization header missing")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeServer(t)
			client := tc.client(f)
			ctx := context.Background()

			f.body = tc.ok
			out, err := client.Generate(ctx, testRequest())
			if err != nil || string(out) != `{"ok":true}` {
				t.Fatalf("ok: %s %v", out, err)
			}
			tc.check(t, f)

			f.body = tc.refused
			if _, err := client.Generate(ctx, testRequest()); !errors.Is(err, ErrRefused) {
				t.Errorf("refused: %v", err)
			}
			f.body = tc.truncated
			if _, err := client.Generate(ctx, testRequest()); !errors.Is(err, ErrTruncated) {
				t.Errorf("truncated: %v", err)
			}
			f.body = tc.notJSON
			if _, err := client.Generate(ctx, testRequest()); err == nil {
				t.Error("non-JSON answer accepted")
			}
			f.status, f.body = http.StatusInternalServerError, `{"type":"error","error":{"type":"api_error","message":"x"}}`
			if _, err := client.Generate(ctx, testRequest()); err == nil {
				t.Error("server error accepted")
			}
		})
	}
}

func TestFromEnv(t *testing.T) {
	lookup := func(values map[string]string) func(string) string { return func(k string) string { return values[k] } }

	client, configured, err := FromEnv(lookup(nil))
	if err != nil || configured {
		t.Fatalf("empty: %v %v", configured, err)
	}
	if _, err := client.Generate(context.Background(), Request{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatal("empty provider must stay unconfigured")
	}
	if client, configured, err := FromEnv(lookup(map[string]string{"LLM_PROVIDER": "Anthropic", "ANTHROPIC_API_KEY": "k"})); err != nil || !configured || client.(*Anthropic).model != "claude-sonnet-5" {
		t.Fatalf("anthropic default model: %v %v", configured, err)
	}
	if client, _, err := FromEnv(lookup(map[string]string{"LLM_PROVIDER": "openai", "OPENAI_API_KEY": "k", "LLM_MODEL": "m"})); err != nil || client.(*OpenAI).model != "m" {
		t.Fatalf("openai: %v", err)
	}
	for name, values := range map[string]map[string]string{
		"anthropic without key": {"LLM_PROVIDER": "anthropic"},
		"openai without model":  {"LLM_PROVIDER": "openai", "OPENAI_API_KEY": "k"},
		"bad effort":            {"LLM_PROVIDER": "anthropic", "ANTHROPIC_API_KEY": "k", "LLM_EFFORT": "huge"},
		"unknown provider":      {"LLM_PROVIDER": "gemini"},
	} {
		if _, _, err := FromEnv(lookup(values)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
