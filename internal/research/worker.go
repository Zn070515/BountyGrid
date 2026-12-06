package research

import (
	"context"
	"fmt"
	"time"

	"github.com/Zn070515/BountyGrid/internal/reliability"
)

// Config is the stable worker configuration. Authorization, evidence and the
// account are supplied per Run because they carry freshness bounds.
type Config struct {
	Store                reliability.SessionStore
	Proposer             reliability.Proposer
	Executor             reliability.Executor
	Compiler             *reliability.ContextCompiler
	MaxSteps             int
	Detector             *reliability.LoopDetector
	GoalReached          func(*reliability.ResearchSession, reliability.ExecutedStep) bool
	AllowEphemeral       bool
	RequireProposerUsage bool
	Now                  func() time.Time
}

// RunInput is the fresh, per-run runtime state. The account is
// Authorization.AccountID; it is not duplicated here.
type RunInput struct {
	Session       *reliability.ResearchSession
	Authorization reliability.Authorization
	Evidence      []reliability.EvidenceView
	ContextBudget reliability.ContextBudget
}

// Worker runs one bounded research session. It does not schedule or retry
// across sessions; the caller owns that loop.
type Worker struct {
	cfg Config
}

func New(cfg Config) (*Worker, error) {
	if cfg.Proposer == nil {
		return nil, fmt.Errorf("research: proposer is nil")
	}
	if cfg.Executor == nil {
		return nil, fmt.Errorf("research: executor is nil")
	}
	if cfg.Store == nil && !cfg.AllowEphemeral {
		return nil, fmt.Errorf("research: session store is nil (set AllowEphemeral to run in memory)")
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 5
	}
	if cfg.GoalReached == nil {
		cfg.GoalReached = reliability.VerifiedFactGoal()
	}
	return &Worker{cfg: cfg}, nil
}

func (w *Worker) Run(ctx context.Context, in RunInput) (reliability.LoopResult, error) {
	if in.Session == nil {
		return reliability.LoopResult{}, fmt.Errorf("research: session is nil")
	}
	loop, err := reliability.NewLoop(reliability.LoopConfig{
		Proposer:             w.cfg.Proposer,
		Executor:             w.cfg.Executor,
		Compiler:             w.cfg.Compiler,
		Authorization:        in.Authorization,
		Evidence:             in.Evidence,
		ContextBudget:        in.ContextBudget,
		MaxSteps:             w.cfg.MaxSteps,
		Detector:             w.cfg.Detector,
		Store:                w.cfg.Store,
		AllowEphemeral:       w.cfg.AllowEphemeral,
		RequireProposerUsage: w.cfg.RequireProposerUsage,
		GoalReached:          w.cfg.GoalReached,
		Now:                  w.cfg.Now,
	})
	if err != nil {
		return reliability.LoopResult{}, err
	}
	return loop.Run(ctx, in.Session)
}
