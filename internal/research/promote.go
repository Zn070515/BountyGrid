package research

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/reliability"
)

// FactBinding identifies the finding a promoted observation belongs to.
type FactBinding struct {
	ProgramID domain.ProgramID
	FindingID domain.FindingID
	AssetID   *domain.AssetID
	Statement string
}

// PromotionSource resolves an authoritative Verification for the step. ok=false
// means this step does not promote. The source, not this executor, is
// responsible for running the verifier and persisting the Verification; the
// executor still rejects anything that is not VERIFIED and re-validates the
// resulting FactRecord.
type PromotionSource interface {
	Verification(ctx context.Context, proposal reliability.ActionProposal, result reliability.ExecutionResult) (*domain.Verification, bool, error)
}

// ReceiptResolver loads the durable execution receipts named by a Verification.
type ReceiptResolver interface {
	GetReceiptByID(ctx context.Context, id string) (domain.ExecutionReceipt, error)
}

// PromotingExecutor wraps an executor and, when a source returns a VERIFIED
// verification, attaches a VERIFIED_FACT to the ExecutionResult. The loop's
// VerifiedFactGoal can then stop the session with COMPLETED.
type PromotingExecutor struct {
	Inner    reliability.Executor
	Source   PromotionSource
	Receipts ReceiptResolver
	Binding  FactBinding
	Now      func() time.Time
}

var _ reliability.Executor = (*PromotingExecutor)(nil)

func NewPromotingExecutor(inner reliability.Executor, source PromotionSource, receipts ReceiptResolver, binding FactBinding) (*PromotingExecutor, error) {
	if inner == nil || source == nil {
		return nil, fmt.Errorf("research: promoting executor requires inner executor and source")
	}
	if strings.TrimSpace(string(binding.ProgramID)) == "" || strings.TrimSpace(string(binding.FindingID)) == "" {
		return nil, fmt.Errorf("research: fact binding requires program_id and finding_id")
	}
	return &PromotingExecutor{
		Inner: inner, Source: source, Receipts: receipts, Binding: binding,
		Now: func() time.Time { return time.Now().UTC() },
	}, nil
}

func (e *PromotingExecutor) Execute(ctx context.Context, p reliability.ActionProposal) (reliability.ExecutionResult, error) {
	res, err := e.Inner.Execute(ctx, p)
	if err != nil {
		return res, err
	}
	verification, ok, err := e.Source.Verification(ctx, p, res)
	if err != nil {
		return res, err
	}
	if !ok || verification == nil {
		return res, nil
	}
	if verification.Verdict != domain.VerdictVerified {
		return res, nil
	}
	fact, err := e.fact(ctx, verification)
	if err != nil {
		return res, err
	}
	res.Fact = &fact
	return res, nil
}

func (e *PromotingExecutor) fact(ctx context.Context, v *domain.Verification) (reliability.FactRecord, error) {
	receipts := make([]reliability.ReceiptProof, 0, len(v.ReceiptIDs))
	for _, id := range v.ReceiptIDs {
		if strings.TrimSpace(string(id)) == "" {
			continue
		}
		if e.Receipts == nil {
			return reliability.FactRecord{}, fmt.Errorf("research: promotion requires a receipt resolver")
		}
		rec, err := e.Receipts.GetReceiptByID(ctx, string(id))
		if err != nil {
			return reliability.FactRecord{}, fmt.Errorf("research: load receipt %s: %w", id, err)
		}
		receipts = append(receipts, reliability.ReceiptProof{
			ID: rec.ID, Status: rec.Status, ProgramID: rec.ProgramID,
			FindingID: domain.FindingID(rec.ResourceID),
			AssetID:   rec.AssetID, Action: rec.Action, Evidence: rec.Evidence,
		})
	}
	statement := strings.TrimSpace(e.Binding.Statement)
	if statement == "" {
		statement = "verified finding " + string(e.Binding.FindingID)
	}
	at := v.VerifiedAt
	if at.IsZero() {
		at = e.Now().UTC()
	}
	fact := reliability.FactRecord{
		ID:        reliability.StableID("fact", string(e.Binding.ProgramID), string(e.Binding.FindingID), v.ID, statement),
		ProgramID: e.Binding.ProgramID,
		FindingID: e.Binding.FindingID,
		AssetID:   e.Binding.AssetID,
		Claim: reliability.Claim{
			Level: reliability.LevelVerifiedFact, Statement: statement,
			Evidence: v.Evidence, Confidence: 1,
		},
		Receipts: receipts,
		Verification: &reliability.VerificationProof{
			ID: v.ID, Verdict: v.Verdict, ProgramID: e.Binding.ProgramID,
			FindingID: e.Binding.FindingID, AssetID: e.Binding.AssetID,
			Evidence: v.Evidence, VerifiedAt: at,
		},
		CreatedAt: at,
		UpdatedAt: at,
	}
	if err := fact.Validate(); err != nil {
		return reliability.FactRecord{}, err
	}
	return fact, nil
}
