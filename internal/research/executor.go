// Package research assembles the reliability loop with the execution harness.
// It is the only package that depends on both reliability and harness.
package research

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/gateway"
	"github.com/Zn070515/BountyGrid/internal/harness"
	"github.com/Zn070515/BountyGrid/internal/reliability"
)

// HarnessExecutorConfig configures the ActionProposal -> harness bridge.
type HarnessExecutorConfig struct {
	Harness    *harness.Harness
	Actor      domain.ActorRef
	AccountID  domain.AccountID
	ProgramID  domain.ProgramID
	Purpose    string
	Engagement *domain.EngagementAuthorization
	Now        func() time.Time
}

// HarnessExecutor executes one proposal through the harness. It cannot
// authorize anything itself: Harness.Execute runs the Action Gateway and the
// pre-execution Authorize check. It returns observations only, never facts or
// verification.
type HarnessExecutor struct {
	harness    *harness.Harness
	actor      domain.ActorRef
	accountID  domain.AccountID
	programID  domain.ProgramID
	purpose    string
	engagement *domain.EngagementAuthorization
	now        func() time.Time
}

var _ reliability.Executor = (*HarnessExecutor)(nil)

func NewHarnessExecutor(cfg HarnessExecutorConfig) (*HarnessExecutor, error) {
	if cfg.Harness == nil {
		return nil, fmt.Errorf("research: harness executor requires a harness")
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &HarnessExecutor{
		harness: cfg.Harness, actor: cfg.Actor, accountID: cfg.AccountID,
		programID: cfg.ProgramID, purpose: cfg.Purpose,
		engagement: cfg.Engagement, now: cfg.Now,
	}, nil
}

func (e *HarnessExecutor) Execute(ctx context.Context, p reliability.ActionProposal) (reliability.ExecutionResult, error) {
	now := e.now().UTC()
	params := p.Parameters
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	req := domain.ActionRequest{
		ID:             e.requestID(p, params),
		Actor:          e.actor,
		AccountID:      e.accountID,
		ProgramID:      e.programID,
		AssetID:        p.AssetID,
		Action:         p.Action,
		Parameters:     params,
		Purpose:        e.purpose,
		RequestedAt:    now,
		IdempotencyKey: e.keyFor(p),
	}
	decision, result, err := e.harness.Execute(ctx, p.Tool, gateway.EvaluateInput{
		Request: req, Engagement: e.engagement, Now: now,
	})
	if err != nil {
		class := failureClass(err)
		content := "execution failed: " + class
		obs := reliability.NewObservation(p.Tool, params, content, content, nil, now)
		sig := reliability.NewFailureSignature(p.Tool, class, params)
		return reliability.ExecutionResult{Observation: obs, Failure: &sig}, err
	}
	obs := reliability.NewObservation(p.Tool, params, result.Output, result.Output, result.Evidence, now)
	_ = decision
	return reliability.ExecutionResult{Observation: obs, Evidence: result.Evidence}, nil
}

func (e *HarnessExecutor) keyFor(p reliability.ActionProposal) string {
	if p.Tool == "" || !e.harness.RequiresReceipt(p.Tool) {
		return ""
	}
	return e.idempotencyKey(p)
}

// idempotencyKey is deterministic for the same proposal content. A retry of the
// same proposal replays the receipt instead of producing a second side effect.
func (e *HarnessExecutor) idempotencyKey(p reliability.ActionProposal) string {
	return reliability.StableID("idem", p.ID, string(p.Action), p.Tool,
		reliability.HashArgs(p.Parameters))
}

func (e *HarnessExecutor) requestID(p reliability.ActionProposal, params json.RawMessage) string {
	if p.ID != "" {
		return p.ID
	}
	return reliability.StableID("action", string(p.Action), p.Tool, reliability.HashArgs(params))
}

func failureClass(err error) string {
	var denied harness.DeniedError
	switch {
	case errors.As(err, &denied):
		return "POLICY_DENIED"
	case errors.Is(err, domain.ErrNotSent):
		return "NOT_SENT"
	default:
		return "EXECUTION_ERROR"
	}
}
