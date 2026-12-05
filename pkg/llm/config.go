package llm

import (
	"fmt"
	"strings"
)

// Sonnet 5 matched Opus 5 on the live checks (CV, extraction, ranking) at 40% of the price.
const defaultAnthropicModel = "claude-sonnet-5"

// FromEnv builds the provider client named by LLM_PROVIDER ("anthropic", "openai", or
// empty for none). Switching provider is an env change and a restart. configured is false
// when no provider is set, so features report themselves unavailable instead of failing.
//
//	LLM_PROVIDER       anthropic | openai | (empty)
//	LLM_MODEL          model ID; defaults to claude-sonnet-5 for anthropic, required for openai
//	LLM_EFFORT         optional effort for anthropic (low, medium, high, xhigh, max)
//	ANTHROPIC_API_KEY  required for anthropic
//	OPENAI_API_KEY     required for openai
func FromEnv(lookup func(string) string) (client Client, configured bool, err error) {
	env := func(key string) string { return strings.TrimSpace(lookup(key)) }
	provider := strings.ToLower(env("LLM_PROVIDER"))
	model := env("LLM_MODEL")
	switch provider {
	case "":
		return Unconfigured{}, false, nil
	case "anthropic":
		key := env("ANTHROPIC_API_KEY")
		if key == "" {
			return nil, false, fmt.Errorf("llm: LLM_PROVIDER=anthropic needs ANTHROPIC_API_KEY")
		}
		if model == "" {
			model = defaultAnthropicModel
		}
		effort := env("LLM_EFFORT")
		switch effort {
		case "", "low", "medium", "high", "xhigh", "max":
		default:
			return nil, false, fmt.Errorf("llm: LLM_EFFORT must be low, medium, high, xhigh or max")
		}
		return NewAnthropic(key, model, effort), true, nil
	case "openai":
		key := env("OPENAI_API_KEY")
		if key == "" || model == "" {
			return nil, false, fmt.Errorf("llm: LLM_PROVIDER=openai needs OPENAI_API_KEY and LLM_MODEL")
		}
		return NewOpenAI(key, model), true, nil
	default:
		return nil, false, fmt.Errorf("llm: unknown LLM_PROVIDER %q (use anthropic or openai)", provider)
	}
}
