package reliability

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/model"
)

type stubModelRouter struct {
	resp  model.ModelResponse
	err   error
	calls int
	got   model.ModelRequest
}

func (s *stubModelRouter) Route(_ context.Context, req model.ModelRequest) (model.ModelResponse, error) {
	s.calls++
	s.got = req
	return s.resp, s.err
}

func proposerInput() ProposeInput {
	return ProposeInput{
		Session: SessionSnapshot{ID: "sess-1", TaskID: "task-1"},
		Context: CompiledContext{Text: "CONTEXT-BODY"},
		Authorization: Authorization{
			AllowedActions: []domain.Action{domain.ActionReadScope, domain.ActionPassiveAnalysis},
			ExpiresAt:      testNow.Add(time.Hour),
		},
		Budget: Budget{MaxSteps: 10, MaxToolCalls: 10, MaxTokens: 10000},
		Step:   2,
	}
}

func TestModelProposerRequestAndParse(t *testing.T) {
	router := &stubModelRouter{resp: model.ModelResponse{
		Content: `{"proposals":[{"action":"READ_SCOPE","tool":"read_scope","parameters":{"program":"p"},"rationale":"inspect","expected_observation":"scope","confidence":0.8,"estimated_cost":1}]}`,
		Usage:   model.Usage{InputTokens: 120, OutputTokens: 40},
	}}
	p, err := NewModelProposer(ModelProposerConfig{
		Router: router, Tools: []string{"read_scope"},
		ToolDescriptions: map[string]string{"read_scope": "read a stored scope record"},
	})
	if err != nil {
		t.Fatal(err)
	}
	proposals, usage, err := p.ProposeWithUsage(context.Background(), proposerInput())
	if err != nil {
		t.Fatal(err)
	}
	if len(proposals) != 1 || proposals[0].Action != domain.ActionReadScope || proposals[0].Tool != "read_scope" {
		t.Fatalf("proposals = %+v", proposals)
	}
	if usage.InputTokens != 120 || usage.OutputTokens != 40 {
		t.Fatalf("usage = %+v", usage)
	}
	req := router.got
	if req.Purpose != model.PurposePlan || req.Thinking != model.ThinkingOff ||
		req.ContextBand != model.BandInteractive {
		t.Fatalf("request controls = purpose %q thinking %q band %q", req.Purpose, req.Thinking, req.ContextBand)
	}
	if req.Temperature == nil || *req.Temperature != 0 {
		t.Fatalf("temperature = %v, want 0", req.Temperature)
	}
	if req.DataClass != model.DataSensitive {
		t.Fatalf("data class = %q, want SENSITIVE default", req.DataClass)
	}
	body := req.Input[0].Content + "\n" + req.Input[1].Content
	for _, want := range []string{"CONTEXT-BODY", "READ_SCOPE", "read_scope (read a stored scope record)"} {
		if !strings.Contains(body, want) {
			t.Fatalf("prompt missing %q: %s", want, body)
		}
	}
}

func TestModelProposerRejectsRefusalAndReturnsUsage(t *testing.T) {
	router := &stubModelRouter{resp: model.ModelResponse{
		Content: "I can't provide that.",
		Usage:   model.Usage{InputTokens: 10, OutputTokens: 5},
	}}
	p, _ := NewModelProposer(ModelProposerConfig{Router: router})
	_, usage, err := p.ProposeWithUsage(context.Background(), proposerInput())
	if err == nil {
		t.Fatal("refusal accepted as a plan")
	}
	if usage.InputTokens != 10 || usage.OutputTokens != 5 {
		t.Fatalf("usage = %+v, want charged usage", usage)
	}
}

func TestModelProposerRejectsMalformedOutput(t *testing.T) {
	for _, content := range []string{"not json", `{"proposals":[]}`, `{"proposals":[{"action":"BOGUS"}]}`} {
		router := &stubModelRouter{resp: model.ModelResponse{Content: content}}
		p, _ := NewModelProposer(ModelProposerConfig{Router: router})
		if _, _, err := p.ProposeWithUsage(context.Background(), proposerInput()); err == nil {
			t.Fatalf("content %q accepted", content)
		}
	}
}

func TestModelProposerTruncatesToThree(t *testing.T) {
	content := `{"proposals":[
		{"action":"READ_SCOPE","tool":"read_scope","parameters":{},"confidence":0.9},
		{"action":"PASSIVE_ANALYSIS","tool":"passive_analysis","parameters":{},"confidence":0.8},
		{"action":"READ_SCOPE","tool":"read_scope","parameters":{"x":1},"confidence":0.7},
		{"action":"PASSIVE_ANALYSIS","tool":"passive_analysis","parameters":{"x":2},"confidence":0.6}
	]}`
	router := &stubModelRouter{resp: model.ModelResponse{Content: content}}
	p, _ := NewModelProposer(ModelProposerConfig{Router: router})
	proposals, _, err := p.ProposeWithUsage(context.Background(), proposerInput())
	if err != nil {
		t.Fatal(err)
	}
	if len(proposals) != MaxProposalsPerStep {
		t.Fatalf("len = %d, want %d", len(proposals), MaxProposalsPerStep)
	}
}

func TestNewModelProposerRequiresRouter(t *testing.T) {
	if _, err := NewModelProposer(ModelProposerConfig{}); err == nil {
		t.Fatal("nil router accepted")
	}
}

func TestModelProposerPropagatesRouterError(t *testing.T) {
	boom := errors.New("router down")
	router := &stubModelRouter{err: boom}
	p, _ := NewModelProposer(ModelProposerConfig{Router: router})
	if _, _, err := p.ProposeWithUsage(context.Background(), proposerInput()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoopWithModelProposerStopsOnVerifiedFact(t *testing.T) {
	stub := &stubModelRouter{resp: model.ModelResponse{
		Content: `{"proposals":[{"action":"READ_SCOPE","tool":"read_scope","parameters":{},"rationale":"inspect","confidence":0.9,"estimated_cost":1}]}`,
		Usage:   model.Usage{InputTokens: 100, OutputTokens: 25},
	}}
	proposer, err := NewModelProposer(ModelProposerConfig{Router: stub, Tools: []string{"read_scope"}})
	if err != nil {
		t.Fatal(err)
	}
	fact := FactRecord{
		ID:        "fact-verified",
		ProgramID: "prog-loop",
		FindingID: "finding-1",
		Claim: Claim{
			Level:      LevelVerifiedFact,
			Statement:  "scope is confirmed",
			Evidence:   []domain.EvidenceID{"ev-1"},
			Confidence: 0.9,
		},
		Receipts: []ReceiptProof{{
			ID: "rcpt-1", Status: domain.ReceiptCompleted, Action: domain.ActionReadScope,
			ProgramID: "prog-loop", FindingID: "finding-1",
			Evidence: []domain.EvidenceID{"ev-1"},
		}},
		Verification: &VerificationProof{
			ID: "ver-1", Verdict: domain.VerdictVerified,
			ProgramID: "prog-loop", FindingID: "finding-1",
			Evidence: []domain.EvidenceID{"ev-1"}, VerifiedAt: testNow,
		},
	}
	executor := &fakeExecutor{fn: func(ActionProposal) (ExecutionResult, error) {
		return ExecutionResult{Fact: &fact, Evidence: []domain.EvidenceID{"ev-1"}}, nil
	}}
	loop, err := NewLoop(LoopConfig{
		Proposer: proposer, Executor: executor,
		Authorization: loopAuthorization(), MaxSteps: 5, AllowEphemeral: true, Now: fixedNow,
		GoalReached: VerifiedFactGoal(),
	})
	if err != nil {
		t.Fatal(err)
	}
	session := loopSession(t)
	result, err := loop.Run(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stop != StopCompleted || session.State != StateCompleted {
		t.Fatalf("stop=%s state=%s, want COMPLETED/COMPLETED", result.Stop, session.State)
	}
	if executor.calls != 1 || stub.calls != 1 {
		t.Fatalf("executor=%d proposer=%d, want one each", executor.calls, stub.calls)
	}
	if session.Budget.TokensUsed != 125 {
		t.Fatalf("tokens used = %d, want 125", session.Budget.TokensUsed)
	}
}
