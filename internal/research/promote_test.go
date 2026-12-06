package research

import (
	"context"
	"errors"
	"testing"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/reliability"
)

type promoteInner struct {
	res reliability.ExecutionResult
	err error
}

func (p *promoteInner) Execute(context.Context, reliability.ActionProposal) (reliability.ExecutionResult, error) {
	return p.res, p.err
}

type promoteSource struct {
	verification *domain.Verification
	ok           bool
	err          error
}

func (s *promoteSource) Verification(context.Context, reliability.ActionProposal, reliability.ExecutionResult) (*domain.Verification, bool, error) {
	return s.verification, s.ok, s.err
}

type promoteReceipts struct {
	receipts map[string]domain.ExecutionReceipt
	err      error
}

func (r *promoteReceipts) GetReceiptByID(_ context.Context, id string) (domain.ExecutionReceipt, error) {
	if r.err != nil {
		return domain.ExecutionReceipt{}, r.err
	}
	rec, ok := r.receipts[id]
	if !ok {
		return domain.ExecutionReceipt{}, errors.New("not found")
	}
	return rec, nil
}

func verifiedVerification() *domain.Verification {
	return &domain.Verification{
		ID: "ver-1", FindingID: "find-1", Verdict: domain.VerdictVerified,
		Evidence: []domain.EvidenceID{"ev-1"}, ReceiptIDs: []domain.ReceiptID{"rcpt-1"},
		VerifiedAt: testNow,
	}
}

func completedReceipt() domain.ExecutionReceipt {
	return domain.ExecutionReceipt{
		ID: "rcpt-1", Status: domain.ReceiptCompleted, Action: domain.ActionReadScope,
		ProgramID: "prog-1", ResourceID: "find-1", Evidence: []domain.EvidenceID{"ev-1"},
	}
}

func promoteBinding() FactBinding {
	return FactBinding{ProgramID: "prog-1", FindingID: "find-1", Statement: "scope is verified"}
}

func TestPromotingExecutorAttachesVerifiedFact(t *testing.T) {
	inner := &promoteInner{res: reliability.ExecutionResult{
		Observation: reliability.NewObservation("read_scope", nil, "ok", "ok", []domain.EvidenceID{"ev-1"}, testNow),
	}}
	source := &promoteSource{verification: verifiedVerification(), ok: true}
	receipts := &promoteReceipts{receipts: map[string]domain.ExecutionReceipt{"rcpt-1": completedReceipt()}}
	exec, err := NewPromotingExecutor(inner, source, receipts, promoteBinding())
	if err != nil {
		t.Fatal(err)
	}
	res, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "read_scope"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Fact == nil {
		t.Fatal("no fact attached")
	}
	if res.Fact.Claim.Level != reliability.LevelVerifiedFact || len(res.Fact.Receipts) != 1 {
		t.Fatalf("fact = %+v", res.Fact)
	}
	if err := res.Fact.Validate(); err != nil {
		t.Fatalf("fact does not validate: %v", err)
	}
}

func TestPromotingExecutorSkipsNonVerified(t *testing.T) {
	inner := &promoteInner{}
	v := verifiedVerification()
	v.Verdict = domain.VerdictNeedsEvidence
	exec, _ := NewPromotingExecutor(inner, &promoteSource{verification: v, ok: true}, nil, promoteBinding())
	res, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "read_scope"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Fact != nil {
		t.Fatal("non-verified fact attached")
	}
}

func TestPromotingExecutorSkipsWhenSourceDeclines(t *testing.T) {
	exec, _ := NewPromotingExecutor(&promoteInner{}, &promoteSource{ok: false}, nil, promoteBinding())
	res, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "read_scope"))
	if err != nil || res.Fact != nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestPromotingExecutorRequiresReceipt(t *testing.T) {
	exec, _ := NewPromotingExecutor(&promoteInner{}, &promoteSource{verification: verifiedVerification(), ok: true}, nil, promoteBinding())
	if _, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "read_scope")); err == nil {
		t.Fatal("missing receipt resolver accepted")
	}
}

func TestPromotingExecutorDoesNotPromoteAfterExecutionError(t *testing.T) {
	boom := errors.New("tool failed")
	inner := &promoteInner{err: boom}
	source := &promoteSource{verification: verifiedVerification(), ok: true}
	exec, _ := NewPromotingExecutor(inner, source, &promoteReceipts{}, promoteBinding())
	res, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "read_scope"))
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if res.Fact != nil {
		t.Fatal("fact attached after execution error")
	}
}

func TestNewPromotingExecutorValidatesBinding(t *testing.T) {
	if _, err := NewPromotingExecutor(&promoteInner{}, &promoteSource{}, nil, FactBinding{}); err == nil {
		t.Fatal("empty binding accepted")
	}
}
