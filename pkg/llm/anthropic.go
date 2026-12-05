package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/shared/constant"
)

const anthropicMaxTokens = 16000

// Anthropic calls the Claude Messages API with structured outputs. Refused requests are
// re-served by Anthropic's server-side fallback models inside the same call.
type Anthropic struct {
	client anthropic.Client
	model  string
	effort string
}

// NewAnthropic builds a client for the given model. effort is optional ("low" … "max");
// empty uses the model default.
func NewAnthropic(apiKey, model, effort string, opts ...option.RequestOption) *Anthropic {
	options := append([]option.RequestOption{
		option.WithAPIKey(apiKey),
		option.WithRequestTimeout(3 * time.Minute),
		option.WithMaxRetries(2),
	}, opts...)
	return &Anthropic{client: anthropic.NewClient(options...), model: model, effort: effort}
}

func (a *Anthropic) Generate(ctx context.Context, request Request) (json.RawMessage, error) {
	blocks := make([]anthropic.BetaContentBlockParamUnion, 0, len(request.Attachments)+1)
	for _, attachment := range request.Attachments {
		if attachment.MediaType != "application/pdf" {
			return nil, fmt.Errorf("llm: anthropic: unsupported attachment type %q", attachment.MediaType)
		}
		blocks = append(blocks, anthropic.NewBetaDocumentBlock(anthropic.BetaBase64PDFSourceParam{
			Data: base64.StdEncoding.EncodeToString(attachment.Data),
		}))
	}
	blocks = append(blocks, anthropic.NewBetaTextBlock(request.Input))

	params := anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(a.model),
		MaxTokens: anthropicMaxTokens,
		System:    []anthropic.BetaTextBlockParam{{Text: request.System}},
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(blocks...)},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Format: anthropic.BetaJSONOutputFormatParam{Schema: request.Schema},
		},
		Fallbacks: anthropic.BetaFallbacksParamUnion{OfDefault: constant.ValueOf[constant.Default]()},
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	}
	if a.effort != "" {
		params.OutputConfig.Effort = anthropic.BetaOutputConfigEffort(a.effort)
	}

	response, err := a.client.Beta.Messages.New(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("llm: anthropic: %w", err)
	}
	switch response.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return nil, fmt.Errorf("%w (%s)", ErrRefused, response.StopDetails.Category)
	case anthropic.BetaStopReasonMaxTokens:
		return nil, ErrTruncated
	}
	var text strings.Builder
	for _, block := range response.Content {
		if textBlock, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			text.WriteString(textBlock.Text)
		}
	}
	out := json.RawMessage(strings.TrimSpace(text.String()))
	if !json.Valid(out) {
		return nil, fmt.Errorf("llm: anthropic: response is not valid JSON")
	}
	return out, nil
}
