package reliability

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/model"
)

// ModelRouter is the narrow Model Router surface the proposer needs. It is an
// interface so the reliability package does not depend on a concrete transport
// and tests can supply a stub.
type ModelRouter interface {
	Route(ctx context.Context, req model.ModelRequest) (model.ModelResponse, error)
}

// ModelProposerConfig configures a model-backed planning step. DataClass
// defaults to SENSITIVE (local-only) because the caller did not attest a lower
// classification; pass INTERNAL/PUBLIC explicitly when that is true.
type ModelProposerConfig struct {
	Router ModelRouter
	// ProgramID is the program whose egress policy governs the call.
	ProgramID domain.ProgramID
	// DataClass defaults to SENSITIVE.
	DataClass model.DataClass
	// MaxTokens defaults to 1024. It must cover the JSON answer.
	MaxTokens int
	// Thinking defaults to ThinkingOff: planning is structured output.
	Thinking model.ThinkingMode
	// ContextBand defaults to INTERACTIVE (32K input+output).
	ContextBand model.ContextBand
	// Tools lists the registered tool names the model may propose. It is
	// advisory to the prompt; RankProposals and the Action Gateway still filter.
	Tools []string
	// ToolDescriptions optionally explains each tool to the planner.
	ToolDescriptions map[string]string
}

// ModelProposer turns the bounded reliability context into 1..3 action
// proposals through the Model Router. It never executes an action and never
// treats a model response as a fact.
type ModelProposer struct {
	router           ModelRouter
	programID        domain.ProgramID
	dataClass        model.DataClass
	maxTokens        int
	thinking         model.ThinkingMode
	contextBand      model.ContextBand
	tools            []string
	toolDescriptions map[string]string
}

var _ UsageProposer = (*ModelProposer)(nil)

func NewModelProposer(cfg ModelProposerConfig) (*ModelProposer, error) {
	if cfg.Router == nil {
		return nil, fmt.Errorf("%w: model proposer router is nil", ErrLoopConfiguration)
	}
	if cfg.DataClass == "" {
		cfg.DataClass = model.DataSensitive
	}
	if !cfg.DataClass.Valid() {
		return nil, fmt.Errorf("%w: invalid data class %q", ErrLoopConfiguration, cfg.DataClass)
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 1024
	}
	if cfg.Thinking == "" {
		cfg.Thinking = model.ThinkingOff
	}
	if !cfg.Thinking.Valid() {
		return nil, fmt.Errorf("%w: invalid thinking mode %q", ErrLoopConfiguration, cfg.Thinking)
	}
	if cfg.ContextBand == "" {
		cfg.ContextBand = model.BandInteractive
	}
	if !cfg.ContextBand.Valid() {
		return nil, fmt.Errorf("%w: invalid context band %q", ErrLoopConfiguration, cfg.ContextBand)
	}
	return &ModelProposer{
		router: cfg.Router, programID: cfg.ProgramID, dataClass: cfg.DataClass,
		maxTokens: cfg.MaxTokens, thinking: cfg.Thinking,
		contextBand: cfg.ContextBand, tools: append([]string(nil), cfg.Tools...),
		toolDescriptions: cfg.ToolDescriptions,
	}, nil
}

func (p *ModelProposer) Propose(ctx context.Context, in ProposeInput) ([]ActionProposal, error) {
	proposals, _, err := p.ProposeWithUsage(ctx, in)
	return proposals, err
}

func (p *ModelProposer) ProposeWithUsage(ctx context.Context, in ProposeInput) ([]ActionProposal, ProposerUsage, error) {
	req := p.request(in)
	resp, err := p.router.Route(ctx, req)
	usage := ProposerUsage{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}
	if err != nil {
		return nil, usage, err
	}
	if resp.Outcome() != model.OutcomeAnswered {
		return nil, usage, fmt.Errorf("%w: model response outcome %s", ErrInvalidProposal, resp.Outcome())
	}
	proposals, err := parseProposals(resp.Content, in, p.maxTokens)
	if err != nil {
		return nil, usage, err
	}
	return proposals, usage, nil
}

func (p *ModelProposer) request(in ProposeInput) model.ModelRequest {
	temperature := 0.0
	return model.ModelRequest{
		TaskID:      in.Session.TaskID,
		ProgramID:   p.programID,
		StepID:      fmt.Sprintf("reliability/%d", in.Step),
		Purpose:     model.PurposePlan,
		DataClass:   p.dataClass,
		Input:       []model.Message{{Role: "system", Content: plannerContract}, {Role: "user", Content: p.userPrompt(in)}},
		MaxTokens:   p.maxTokens,
		Thinking:    p.thinking,
		ContextBand: p.contextBand,
		Temperature: &temperature,
	}
}

const plannerContract = `You are BountyGrid's planning step. You do not execute actions.
Return ONLY a JSON object of this shape:
{"proposals":[{"action":"READ_SCOPE","tool":"read_scope","asset_id":"optional-asset-id","parameters":{},"rationale":"why","expected_observation":"what you expect","confidence":0.8,"estimated_cost":1}]}
Rules:
- Return 1 to 3 proposals. The loop executes only the highest-ranked one.
- action must be one of the allowed actions supplied by the caller.
- asset_id must be one of allowed_assets when the action targets a specific asset.
- tool must be the registered tool for that action; never invent a tool name.
- parameters must be a JSON object. Never include credentials, cookies, tokens,
  phone/email values or ID/bank numbers.
- confidence is between 0 and 1; estimated_cost is a non-negative relative integer.
- Use only the supplied context. A proposal is not a fact and cannot authorize execution.
- If the context does not already list the program's in-scope assets and a
  list_assets tool is available, call list_assets before an asset-specific action.`

func (p *ModelProposer) userPrompt(in ProposeInput) string {
	actions := make([]string, 0, len(in.Authorization.AllowedActions))
	for _, action := range in.Authorization.AllowedActions {
		actions = append(actions, string(action))
	}
	tools := "(not configured)"
	if len(p.tools) > 0 {
		rendered := make([]string, 0, len(p.tools))
		for _, name := range p.tools {
			if desc := strings.TrimSpace(p.toolDescriptions[name]); desc != "" {
				rendered = append(rendered, name+" ("+desc+")")
			} else {
				rendered = append(rendered, name)
			}
		}
		tools = strings.Join(rendered, ", ")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "AUTHORIZATION\naccount=%s\nprogram=%s\n", in.Authorization.AccountID, in.Authorization.ProgramID)
	if in.Authorization.AssetID != nil {
		fmt.Fprintf(&b, "asset=%s\n", *in.Authorization.AssetID)
	}
	fmt.Fprintf(&b, "allowed_actions=%s\nallowed_tools=%s\n", strings.Join(actions, ", "), tools)
	assets := make([]string, 0, len(in.Authorization.AssetIDs))
	for _, id := range in.Authorization.AssetIDs {
		assets = append(assets, string(id))
	}
	if len(assets) > 0 {
		fmt.Fprintf(&b, "allowed_assets=%s\n", strings.Join(assets, ", "))
	}
	fmt.Fprintf(&b, "remaining_steps=%d\nremaining_tool_calls=%d\nremaining_tokens=%d\n",
		remaining(in.Budget.MaxSteps, in.Budget.StepsUsed),
		remaining(in.Budget.MaxToolCalls, in.Budget.ToolCallsUsed),
		remaining(in.Budget.MaxTokens, in.Budget.TokensUsed))
	b.WriteString("\nCONTEXT\n")
	b.WriteString(in.Context.Text)
	fmt.Fprintf(&b, "\n\nThis is step %d. Return the JSON object now.", in.Step)
	return b.String()
}

func remaining(max, used int) int {
	if max <= 0 {
		return 0
	}
	if left := max - used; left > 0 {
		return left
	}
	return 0
}

type proposalPayload struct {
	Proposals []struct {
		Action              string          `json:"action"`
		Tool                string          `json:"tool"`
		AssetID             string          `json:"asset_id"`
		Parameters          json.RawMessage `json:"parameters"`
		Rationale           string          `json:"rationale"`
		ExpectedObservation string          `json:"expected_observation"`
		HypothesisID        string          `json:"hypothesis_id"`
		Confidence          float64         `json:"confidence"`
		EstimatedCost       int             `json:"estimated_cost"`
	} `json:"proposals"`
}

func parseProposals(content string, in ProposeInput, maxTokens int) ([]ActionProposal, error) {
	doc, err := decodeProposalObject(content)
	if err != nil {
		return nil, err
	}
	out := make([]ActionProposal, 0, len(doc.Proposals))
	for i, raw := range doc.Proposals {
		params := normalizeParameters(raw.Parameters)
		var assetID *domain.AssetID
		if trimmed := strings.TrimSpace(raw.AssetID); trimmed != "" {
			id := domain.AssetID(trimmed)
			assetID = &id
		}
		proposal := ActionProposal{
			ID:                  StableID("proposal", in.Session.ID, fmt.Sprint(in.Step), fmt.Sprint(i), raw.Action, raw.Tool, raw.AssetID, string(params)),
			Action:              domain.Action(strings.ToUpper(strings.TrimSpace(raw.Action))),
			Tool:                strings.TrimSpace(raw.Tool),
			AssetID:             assetID,
			Parameters:          params,
			Rationale:           strings.TrimSpace(raw.Rationale),
			ExpectedObservation: strings.TrimSpace(raw.ExpectedObservation),
			HypothesisID:        strings.TrimSpace(raw.HypothesisID),
			Confidence:          raw.Confidence,
			EstimatedCost:       raw.EstimatedCost,
		}
		if err := proposal.Validate(); err != nil {
			continue
		}
		out = append(out, proposal)
		if len(out) == MaxProposalsPerStep {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: model returned no valid proposals", ErrInvalidProposal)
	}
	return out, nil
}

func normalizeParameters(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage("{}")
	}
	// Some tool-call formats return the arguments as a JSON string.
	if strings.HasPrefix(trimmed, `"`) {
		var inner string
		if err := json.Unmarshal(raw, &inner); err == nil && json.Valid([]byte(inner)) {
			return json.RawMessage(inner)
		}
	}
	return raw
}

func decodeProposalObject(content string) (proposalPayload, error) {
	var doc proposalPayload
	start := strings.IndexByte(content, '{')
	end := strings.LastIndexByte(content, '}')
	if start < 0 || end <= start {
		return doc, fmt.Errorf("%w: response has no JSON object", ErrInvalidProposal)
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &doc); err != nil {
		return doc, fmt.Errorf("%w: decode proposals: %v", ErrInvalidProposal, err)
	}
	if len(doc.Proposals) == 0 {
		return doc, fmt.Errorf("%w: response has no proposals", ErrInvalidProposal)
	}
	return doc, nil
}
