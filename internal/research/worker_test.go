package research

import (
	"context"
	"testing"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/reliability"
)

type fakeProposer struct {
	calls     int
	proposals []reliability.ActionProposal
}

func (f *fakeProposer) Propose(context.Context, reliability.ProposeInput) ([]reliability.ActionProposal, error) {
	f.calls++
	return f.proposals, nil
}

type fakeExecutor struct {
	calls int
}

func (f *fakeExecutor) Execute(_ context.Context, p reliability.ActionProposal) (reliability.ExecutionResult, error) {
	f.calls++
	return reliability.ExecutionResult{
		Observation: reliability.NewObservation(p.Tool, p.Parameters, "ok", "ok", nil, testNow),
	}, nil
}

func workerSession() *reliability.ResearchSession {
	s := reliability.NewResearchSession("sess-worker", "task-worker", testNow)
	s.ProgramID = "prog-1"
	s.Budget = reliability.Budget{MaxSteps: 5, MaxToolCalls: 5, MaxTokens: 10000}
	return s
}

func workerAuthorization() reliability.Authorization {
	return reliability.Authorization{
		AccountID: "acct-1", ProgramID: "prog-1",
		AllowedActions: []domain.Action{domain.ActionReadScope},
		ExpiresAt:      testNow.Add(time.Hour),
	}
}

func TestWorkerRunsLoopWithRunInputs(t *testing.T) {
	proposer := &fakeProposer{proposals: []reliability.ActionProposal{proposal(domain.ActionReadScope, "read_scope")}}
	executor := &fakeExecutor{}
	worker, err := New(Config{
		Proposer: proposer, Executor: executor, MaxSteps: 2,
		AllowEphemeral: true,
		GoalReached:    func(*reliability.ResearchSession, reliability.ExecutedStep) bool { return false },
		Now:            func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := worker.Run(context.Background(), RunInput{
		Session: workerSession(), Authorization: workerAuthorization(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stop != reliability.StopMaxSteps || executor.calls != 2 || proposer.calls != 2 {
		t.Fatalf("stop=%s exec=%d prop=%d", result.Stop, executor.calls, proposer.calls)
	}
}

func TestWorkerStopsWhenGoalReached(t *testing.T) {
	proposer := &fakeProposer{proposals: []reliability.ActionProposal{proposal(domain.ActionReadScope, "read_scope")}}
	executor := &fakeExecutor{}
	worker, _ := New(Config{
		Proposer: proposer, Executor: executor, MaxSteps: 5,
		AllowEphemeral: true,
		GoalReached:    func(*reliability.ResearchSession, reliability.ExecutedStep) bool { return true },
		Now:            func() time.Time { return testNow },
	})
	result, err := worker.Run(context.Background(), RunInput{
		Session: workerSession(), Authorization: workerAuthorization(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stop != reliability.StopCompleted || executor.calls != 1 {
		t.Fatalf("stop=%s exec=%d, want COMPLETED/1", result.Stop, executor.calls)
	}
}

func TestNewWorkerRejectsInvalidConfig(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("empty config accepted")
	}
	if _, err := New(Config{Proposer: &fakeProposer{}, Executor: &fakeExecutor{}}); err == nil {
		t.Fatal("missing store accepted without AllowEphemeral")
	}
}

func TestWorkerRejectsNilSession(t *testing.T) {
	worker, _ := New(Config{
		Proposer: &fakeProposer{}, Executor: &fakeExecutor{}, AllowEphemeral: true,
		Now: func() time.Time { return testNow },
	})
	if _, err := worker.Run(context.Background(), RunInput{Authorization: workerAuthorization()}); err == nil {
		t.Fatal("nil session accepted")
	}
}
