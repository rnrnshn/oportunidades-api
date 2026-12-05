package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const openAIResponsesURL = "https://api.openai.com/v1/responses"

// OpenAI calls the Responses API with a strict JSON schema and store=false, so requests
// are not kept as stored responses. Verified against a fake server only; check against
// the live API before switching LLM_PROVIDER to openai.
type OpenAI struct {
	apiKey     string
	model      string
	baseURL    string
	httpClient *http.Client
}

func NewOpenAI(apiKey, model string) *OpenAI {
	return &OpenAI{apiKey: apiKey, model: model, baseURL: openAIResponsesURL, httpClient: &http.Client{Timeout: 3 * time.Minute}}
}

func (o *OpenAI) Generate(ctx context.Context, request Request) (json.RawMessage, error) {
	content := make([]map[string]any, 0, len(request.Attachments)+1)
	for _, attachment := range request.Attachments {
		content = append(content, map[string]any{
			"type":      "input_file",
			"filename":  attachment.Filename,
			"file_data": "data:" + attachment.MediaType + ";base64," + base64.StdEncoding.EncodeToString(attachment.Data),
		})
	}
	content = append(content, map[string]any{"type": "input_text", "text": request.Input})
	body, err := json.Marshal(map[string]any{
		"model":        o.model,
		"instructions": request.System,
		"input":        []map[string]any{{"role": "user", "content": content}},
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": request.SchemaName, "schema": request.Schema, "strict": true,
		}},
		"store": false,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+o.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("llm: openai: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("llm: openai: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("llm: openai: status %d", resp.StatusCode)
	}

	var parsed struct {
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("llm: openai: decode response: %w", err)
	}
	if parsed.Status == "incomplete" && parsed.IncompleteDetails != nil && parsed.IncompleteDetails.Reason == "max_output_tokens" {
		return nil, ErrTruncated
	}
	var text strings.Builder
	for _, item := range parsed.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			switch part.Type {
			case "refusal":
				return nil, ErrRefused
			case "output_text":
				text.WriteString(part.Text)
			}
		}
	}
	out := json.RawMessage(strings.TrimSpace(text.String()))
	if !json.Valid(out) {
		return nil, fmt.Errorf("llm: openai: response is not valid JSON")
	}
	return out, nil
}
