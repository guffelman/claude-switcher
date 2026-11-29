package summary

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Anthropic summarizes with the Claude API. The key comes from
// ANTHROPIC_API_KEY or the active `ant auth login` profile.
type Anthropic struct {
	Model string

	once   sync.Once
	client anthropic.Client
}

const (
	defaultClaudeModel = "claude-opus-5-5"
	claudeWindow       = 400000
)

func (a *Anthropic) model() string {
	if a.Model != "" {
		return a.Model
	}
	return defaultClaudeModel
}

func (a *Anthropic) Name() string { return "anthropic:" + a.model() }
func (a *Anthropic) Window() int  { return claudeWindow }

func (a *Anthropic) Complete(ctx context.Context, system, prompt string) (string, error) {
	a.once.Do(func() { a.client = anthropic.NewClient(option.WithMaxRetries(3)) })
	resp, err := a.client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:        a.model(),
		MaxTokens:    4000,
		System:       []anthropic.BetaTextBlockParam{{Text: system}},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortLow},
		Fallbacks:    anthropic.BetaFallbacksParamOfDefault(),
		Betas:        []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
		Messages: []anthropic.BetaMessageParam{
			anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(prompt)),
		},
	})
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) && apiErr.StatusCode == 400 && strings.Contains(apiErr.Error(), "too long") {
			return "", ErrTooLong
		}
		return "", err
	}
	if resp.StopReason == anthropic.BetaStopReasonRefusal {
		return "", errors.New("the model declined to summarize this part")
	}
	var b strings.Builder
	for _, block := range resp.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String(), nil
}
