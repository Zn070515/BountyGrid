package research

import (
	"context"
	"testing"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/harness"
	"github.com/Zn070515/BountyGrid/internal/model"
	"github.com/Zn070515/BountyGrid/internal/reliability"
)

type scriptedRouter struct {
	resp model.ModelResponse
}

func (s *scriptedRouter) Route(context.Context, model.ModelRequest) (model.ModelResponse, error) {
	return s.resp, nil
}

// TestResearchWorkerEndToEnd drives ModelProposer -> HarnessExecutor ->
// PromotingExecutor -> Loop -> VerifiedFactGoal. The harness gate is a fake,
// so no platform action or network call happens.
func TestResearchWorkerEndToEnd(t *testing.T) {
	router := &scriptedRouter{resp: model.ModelResponse{
		Content: `{"proposals":[{"action":"READ_SCOPE","tool":"read_scope","parameters":{},"rationale":"inspect","confidence":0.9,"estimated_cost":1}]}`,
		Usage:   model.Usage{InputTokens: 100, OutputTokens: 25},
	}}
	proposer, err := reliability.NewModelProposer(reliability.ModelProposerConfig{
		Router: router, Tools: []string{"read_scope"}, MaxTokens: 256,
	})
	if err != nil {
		t.Fatal(err)
	}

	tool := &testTool{spec: harness.ToolSpec{Name: "read_scope", RequiredAction: domain.ActionReadScope}, out: "scope body"}
	gate := &testGate{decision: domain.ActionDecision{ID: "d1", Decision: domain.DecisionAllow}}
	inner, err := NewHarnessExecutor(HarnessExecutorConfig{
		Harness:   testHarness(t, tool, gate),
		Actor:     domain.ActorRef{Kind: domain.ActorHarness, ID: "harness-1"},
		AccountID: "acct-1", ProgramID: "prog-1", Purpose: "research",
		Now: func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	executor, err := NewPromotingExecutor(inner,
		&promoteSource{verification: verifiedVerification(), ok: true},
		&promoteReceipts{receipts: map[string]domain.ExecutionReceipt{"rcpt-1": completedReceipt()}},
		promoteBinding())
	if err != nil {
		t.Fatal(err)
	}

	worker, err := New(Config{
		Proposer: proposer, Executor: executor, MaxSteps: 5, AllowEphemeral: true,
		RequireProposerUsage: true, GoalReached: reliability.VerifiedFactGoal(),
		Now: func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	session := reliability.NewResearchSession("sess-e2e", "task-e2e", testNow)
	session.ProgramID = "prog-1"
	session.Budget = reliability.Budget{MaxSteps: 5, MaxToolCalls: 5, MaxTokens: 10000}
	result, err := worker.Run(context.Background(), RunInput{
		Session: session,
		Authorization: reliability.Authorization{
			AccountID: "acct-1", ProgramID: "prog-1",
			AllowedActions: []domain.Action{domain.ActionReadScope},
			ExpiresAt:      testNow.Add(time.Hour),
		},
		ContextBudget: reliability.ContextBudget{MaxChars: 4000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stop != reliability.StopCompleted || session.State != reliability.StateCompleted {
		t.Fatalf("stop=%s state=%s", result.Stop, session.State)
	}
	if result.StepsExecuted() != 1 || tool.calls != 1 || gate.evaluated != 1 {
		t.Fatalf("steps=%d tool=%d eval=%d", result.StepsExecuted(), tool.calls, gate.evaluated)
	}
	if session.Budget.TokensUsed != 125 {
		t.Fatalf("tokens = %d, want 125", session.Budget.TokensUsed)
	}
	verified := false
	for _, fact := range session.KnownFacts {
		if fact.Claim.Level == reliability.LevelVerifiedFact {
			verified = true
		}
	}
	if !verified {
		t.Fatalf("no VERIFIED_FACT in %+v", session.KnownFacts)
	}
}
