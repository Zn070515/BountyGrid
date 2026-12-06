// Package anthropic implements a model.Provider for a loopback,
// Anthropic-compatible messages server.
package anthropic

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
	defaultName      = "local-anthropic"
	userAgent        = "bountygrid-model/1"
	anthropicVersion = "2023-06-01"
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
}

// Provider is a stateless Anthropic-compatible client. It is safe for
// concurrent use.
type Provider struct {
	info   model.ProviderInfo
	client *loopback.Client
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
	return &Provider{info: info, client: client}, nil
}

// Info returns the validated provider snapshot.
func (p *Provider) Info() model.ProviderInfo { return p.info }

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type thinkingConfig struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens"`
}

type messagesRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Temperature *float64           `json:"temperature,omitempty"`
	Thinking    *thinkingConfig    `json:"thinking,omitempty"`
}

type messagesResponse struct {
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// Complete performs one non-streaming messages call. Output is text; it never
// becomes a decision or a platform action.
func (p *Provider) Complete(ctx context.Context, req model.ModelRequest) (model.ModelResponse, error) {
	if req.Temperature != nil && (*req.Temperature < 0 || *req.Temperature > 1) {
		return model.ModelResponse{}, fmt.Errorf("%w: temperature must be in [0, 1]", domain.ErrNotSent)
	}
	system, messages, err := toAnthropicMessages(req.Input)
	if err != nil {
		return model.ModelResponse{}, fmt.Errorf("%w: %v", domain.ErrNotSent, err)
	}
	if len(messages) == 0 {
		return model.ModelResponse{}, fmt.Errorf("%w: anthropic requires at least one user or assistant message", domain.ErrNotSent)
	}
	// The Messages API rejects a conversation whose first turn is not a user
	// message. Rejecting it here keeps the failure pre-send (FAILED_BEFORE_SEND)
	// instead of turning a locally detectable 400 into an AMBIGUOUS, possibly
	// billed call.
	if messages[0].Role != "user" {
		return model.ModelResponse{}, fmt.Errorf("%w: anthropic requires the first message to use the user role", domain.ErrNotSent)
	}
	thinking, err := anthropicThinking(req)
	if err != nil {
		return model.ModelResponse{}, err
	}
	body, err := json.Marshal(messagesRequest{
		Model:       p.info.Model,
		MaxTokens:   req.MaxTokens,
		System:      system,
		Messages:    messages,
		Temperature: req.Temperature,
		Thinking:    thinking,
	})
	if err != nil {
		return model.ModelResponse{}, fmt.Errorf("%w: marshal request: %v", domain.ErrNotSent, err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.client.Base()+"/messages", bytes.NewReader(body))
	if err != nil {
		return model.ModelResponse{}, fmt.Errorf("%w: build request: %v", domain.ErrNotSent, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", userAgent)
	httpReq.Header.Set("anthropic-version", anthropicVersion)
	if p.client.APIKey() != "" {
		httpReq.Header.Set("x-api-key", p.client.APIKey())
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
		return model.ModelResponse{}, fmt.Errorf("anthropic: %s returned HTTP %d: %s",
			p.info.Name, resp.StatusCode, loopback.Snippet(payload))
	}
	var out messagesResponse
	if err := json.Unmarshal(payload, &out); err != nil {
		return model.ModelResponse{}, fmt.Errorf("anthropic: decode response: %w", err)
	}
	var text, reasoning strings.Builder
	foundText := false
	for _, block := range out.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
			foundText = true
		case "thinking":
			reasoning.WriteString(block.Text)
		}
	}
	// A 200 with no text block (empty content, tool_use-only, thinking-only) is
	// not a usable completion for a text provider. Fail instead of recording an
	// empty response as COMPLETED; mirror openai's no-choices guard.
	if !foundText {
		return model.ModelResponse{}, fmt.Errorf("anthropic: response has no text content")
	}
	return model.ModelResponse{
		Content:    text.String(),
		Usage:      model.Usage{InputTokens: out.Usage.InputTokens, OutputTokens: out.Usage.OutputTokens},
		Model:      p.info.Model,
		Provider:   p.info.Name,
		StopReason: out.StopReason,
		Truncated:  out.StopReason == "max_tokens",
		Reasoning:  reasoning.String(),
		Refused:    out.StopReason == "refusal",
	}, nil
}

func anthropicThinking(req model.ModelRequest) (*thinkingConfig, error) {
	if req.Thinking != model.ThinkingOn {
		return nil, nil
	}
	budget := req.ThinkingBudget
	if budget < 1024 {
		budget = 1024
	}
	if req.MaxTokens <= budget {
		return nil, fmt.Errorf("%w: max_tokens must exceed the thinking budget", domain.ErrNotSent)
	}
	return &thinkingConfig{Type: "enabled", BudgetTokens: budget}, nil
}

func toAnthropicMessages(in []model.Message) (string, []anthropicMessage, error) {
	var systems []string
	out := make([]anthropicMessage, 0, len(in))
	for _, m := range in {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system":
			systems = append(systems, m.Content)
		case "user", "assistant":
			if n := len(out); n > 0 && out[n-1].Role == role {
				out[n-1].Content += "\n\n" + m.Content
				continue
			}
			out = append(out, anthropicMessage{Role: role, Content: m.Content})
		default:
			return "", nil, fmt.Errorf("unsupported message role %q", m.Role)
		}
	}
	return strings.Join(systems, "\n\n"), out, nil
}
