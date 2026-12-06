// Package openai implements a model.Provider for a loopback,
// OpenAI-compatible chat-completions server.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/model"
	"github.com/Zn070515/BountyGrid/internal/model/loopback"
)

const (
	defaultName = "local-openai"
	userAgent   = "bountygrid-model/1"
)

// Config is the provider's static configuration. Zero Timeout and
// MaxResponseBytes use the loopback defaults; negative values are rejected.
type Config struct {
	Name               string
	Model              string
	Endpoint           string
	APIKey             string
	Timeout            time.Duration
	MaxResponseBytes   int64
	MaxContextTokens   int
	MaxOutputTokens    int
	Strength           int
	InputPricePerMTok  int64
	OutputPricePerMTok int64
	// SamplingProfile selects an optional model-family request profile.
	// "" or "generic" leaves sampling to the server; "qwen4" applies the
	// Qwen4-35B-A3B checkpoint's recommended thinking/non-thinking sampling
	// and sets reasoning_effort=none for non-thinking calls.
	SamplingProfile string
}

// Provider is a stateless OpenAI-compatible client. It is safe for concurrent
// use.
type Provider struct {
	info    model.ProviderInfo
	client  *loopback.Client
	profile string
}

var _ model.Provider = (*Provider)(nil)

// New validates the configuration and builds a provider. The endpoint must be
// loopback because this provider declares TrustInProcess and is allowed to see
// SENSITIVE data.
func New(cfg Config) (*Provider, error) {
	info, client, err := loopback.NewProvider(loopback.ProviderConfig{
		Name:               cfg.Name,
		Model:              cfg.Model,
		Endpoint:           cfg.Endpoint,
		APIKey:             cfg.APIKey,
		Timeout:            cfg.Timeout,
		MaxResponseBytes:   cfg.MaxResponseBytes,
		MaxContextTokens:   cfg.MaxContextTokens,
		MaxOutputTokens:    cfg.MaxOutputTokens,
		Strength:           cfg.Strength,
		InputPricePerMTok:  cfg.InputPricePerMTok,
		OutputPricePerMTok: cfg.OutputPricePerMTok,
	}, defaultName)
	if err != nil {
		return nil, err
	}
	profile, err := normalizeSamplingProfile(cfg.SamplingProfile)
	if err != nil {
		return nil, err
	}
	return &Provider{info: info, client: client, profile: profile}, nil
}

const (
	profileGeneric = ""
	profileQwen4   = "qwen4"
)

func normalizeSamplingProfile(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "generic":
		return profileGeneric, nil
	case "qwen4":
		return profileQwen4, nil
	default:
		return "", fmt.Errorf("openai: unknown sampling profile %q", raw)
	}
}

// Info returns the validated provider snapshot.
func (p *Provider) Info() model.ProviderInfo { return p.info }

type chatRequest struct {
	Model              string         `json:"model"`
	Messages           []chatMessage  `json:"messages"`
	MaxTokens          int            `json:"max_tokens"`
	Stream             bool           `json:"stream"`
	Temperature        *float64       `json:"temperature,omitempty"`
	TopP               *float64       `json:"top_p,omitempty"`
	TopK               *int           `json:"top_k,omitempty"`
	PresencePenalty    *float64       `json:"presence_penalty,omitempty"`
	ReasoningEffort    string         `json:"reasoning_effort,omitempty"`
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
}

type chatMessage struct {
	Role             string `json:"role"`
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens            int `json:"prompt_tokens"`
		CompletionTokens        int `json:"completion_tokens"`
		CompletionTokensDetails struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

// Complete performs one non-streaming chat completion. Output is text; it never
// becomes a decision or a platform action.
func (p *Provider) Complete(ctx context.Context, req model.ModelRequest) (model.ModelResponse, error) {
	if req.Temperature != nil && (*req.Temperature < 0 || *req.Temperature > 2) {
		return model.ModelResponse{}, fmt.Errorf("%w: temperature must be in [0, 2]", domain.ErrNotSent)
	}
	if req.ThinkingBudget > 0 {
		return model.ModelResponse{}, fmt.Errorf(
			"%w: openai provider does not support thinking budgets", domain.ErrNotSent)
	}
	request := chatRequest{
		Model:              p.info.Model,
		Messages:           toMessages(req.Input),
		MaxTokens:          req.MaxTokens,
		Stream:             false,
		Temperature:        req.Temperature,
		ChatTemplateKwargs: thinkingKwargs(req.Thinking),
	}
	if p.profile == profileQwen4 {
		applyQwen4Profile(&request, req)
	}
	body, err := json.Marshal(request)
	if err != nil {
		return model.ModelResponse{}, fmt.Errorf("%w: marshal request: %v", domain.ErrNotSent, err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.client.Base()+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return model.ModelResponse{}, fmt.Errorf("%w: build request: %v", domain.ErrNotSent, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", userAgent)
	if p.client.APIKey() != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.client.APIKey())
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return model.ModelResponse{}, loopback.ClassifyDoError(err)
	}
	defer resp.Body.Close()

	payload, err := p.client.ReadBody(resp.Body)
	if err != nil {
		return model.ModelResponse{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return model.ModelResponse{}, fmt.Errorf("openai: %s returned HTTP %d: %s",
			p.info.Name, resp.StatusCode, loopback.Snippet(payload))
	}
	var out chatResponse
	if err := json.Unmarshal(payload, &out); err != nil {
		return model.ModelResponse{}, fmt.Errorf("openai: decode response: %w", err)
	}
	if len(out.Choices) == 0 {
		return model.ModelResponse{}, fmt.Errorf("openai: response has no choices")
	}
	choice := out.Choices[0]
	return model.ModelResponse{
		Content:         choice.Message.Content,
		Usage:           model.Usage{InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens},
		Model:           p.info.Model,
		Provider:        p.info.Name,
		StopReason:      choice.FinishReason,
		Truncated:       choice.FinishReason == "length",
		Reasoning:       choice.Message.ReasoningContent,
		ReasoningTokens: out.Usage.CompletionTokensDetails.ReasoningTokens,
		Refused:         choice.FinishReason == "content_filter" || choice.FinishReason == "refusal",
	}, nil
}

// applyQwen4Profile applies the Qwen4-35B-A3B checkpoint's recommended
// sampling. Thinking mode uses temperature 1.0 / top_p 0.95; non-thinking uses
// temperature 0.7 / top_p 0.8 / presence_penalty 1.5. Non-thinking also sends
// reasoning_effort="none", the documented way to avoid the multi-turn
// tool-calling loop seen when thinking is enabled at low/high effort. An
// explicit request temperature always wins.
func applyQwen4Profile(r *chatRequest, req model.ModelRequest) {
	topK := 20
	r.TopK = &topK
	switch req.Thinking {
	case model.ThinkingOff:
		topP := 0.8
		r.TopP = &topP
		if r.Temperature == nil {
			temp := 0.7
			r.Temperature = &temp
		}
		presence := 1.5
		r.PresencePenalty = &presence
		r.ReasoningEffort = "none"
	case model.ThinkingOn:
		topP := 0.95
		r.TopP = &topP
		if r.Temperature == nil {
			temp := 1.0
			r.Temperature = &temp
		}
	}
}

func thinkingKwargs(mode model.ThinkingMode) map[string]any {
	switch mode {
	case model.ThinkingOn:
		return map[string]any{"enable_thinking": true}
	case model.ThinkingOff:
		return map[string]any{"enable_thinking": false}
	default:
		return nil
	}
}

func toMessages(in []model.Message) []chatMessage {
	out := make([]chatMessage, 0, len(in))
	for _, m := range in {
		out = append(out, chatMessage{Role: m.Role, Content: m.Content})
	}
	return out
}
