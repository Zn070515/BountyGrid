package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Zn070515/BountyGrid/internal/capability"
	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/gateway"
	"github.com/Zn070515/BountyGrid/internal/harness"
	"github.com/Zn070515/BountyGrid/internal/model"
	"github.com/Zn070515/BountyGrid/internal/model/openai"
	"github.com/Zn070515/BountyGrid/internal/policy"
	"github.com/Zn070515/BountyGrid/internal/reliability"
	"github.com/Zn070515/BountyGrid/internal/research"
	"github.com/Zn070515/BountyGrid/internal/store/postgres"
)

type researchOptions struct {
	SessionsDir    string
	SessionID      string
	TaskID         string
	ProgramID      string
	Objective      string
	AuthzFile      string
	EngagementFile string
	PromotionFile  string
	EvidenceIDs    string
	MaxSteps       int
	SessionTokens  int
	ModelMaxTokens int
	ContextChars   int
	BudgetCNY      int64
	Endpoint       string
	ProviderModel  string
	ProviderName   string
	Timeout        time.Duration
	RulesFile      string
	Workspace      string
	RawDir         string
	AllowLoopback  bool
}

func parseResearchOptions(args []string) (researchOptions, error) {
	var o researchOptions
	fs := flag.NewFlagSet("research", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.SessionsDir, "sessions", ".research-sessions", "directory for durable session checkpoints")
	fs.StringVar(&o.SessionID, "session", "", "existing session ID to resume (omit to create one)")
	fs.StringVar(&o.TaskID, "task", "", "research task ID for a new session")
	fs.StringVar(&o.ProgramID, "program", "", "program ID for a new session")
	fs.StringVar(&o.Objective, "objective", "", "short sanitized research objective")
	fs.StringVar(&o.AuthzFile, "authz", "", "JSON file with account_id, program_id and allowed_actions")
	fs.StringVar(&o.EngagementFile, "engagement", "", "operator-signed engagement JSON for bounded active testing")
	fs.StringVar(&o.PromotionFile, "promotion", "", "optional verify-file whose VERIFIED result is promoted after the first successful step")
	fs.StringVar(&o.EvidenceIDs, "evidence", "", "comma-separated evidence IDs to show the planner")
	fs.IntVar(&o.MaxSteps, "max-steps", 5, "maximum loop steps")
	fs.IntVar(&o.SessionTokens, "session-tokens", 200000, "session token budget (0 = unbounded)")
	fs.IntVar(&o.ModelMaxTokens, "max-tokens", 1024, "per-call model output token ceiling")
	fs.IntVar(&o.ContextChars, "context-chars", 12000, "compiled context character budget")
	fs.Int64Var(&o.BudgetCNY, "budget", 0, "harness tool cost budget in CNY")
	fs.StringVar(&o.Endpoint, "endpoint", os.Getenv("BOUNTYGRID_MODEL_ENDPOINT"), "loopback OpenAI-compatible base URL")
	fs.StringVar(&o.ProviderModel, "provider-model", os.Getenv("BOUNTYGRID_MODEL_NAME"), "provider model name")
	fs.StringVar(&o.ProviderName, "provider-name", "strata", "provider name recorded in the model call")
	fs.DurationVar(&o.Timeout, "timeout", 120*time.Second, "per-model-call timeout")
	fs.StringVar(&o.RulesFile, "rules", "", "optional JSON rule-set overlay")
	fs.StringVar(&o.Workspace, "workspace", "", "directory root for file tools (os.Root-confined)")
	fs.StringVar(&o.RawDir, "raw-dir", ".evidence", "root of already-captured redacted evidence from sync")
	fs.BoolVar(&o.AllowLoopback, "allow-loopback", false, "TEST ONLY: allow the egress sandbox to reach 127.0.0.1")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if strings.TrimSpace(o.AuthzFile) == "" && strings.TrimSpace(o.EngagementFile) == "" {
		return o, errors.New("research: -authz or -engagement is required")
	}
	if o.MaxSteps <= 0 {
		return o, errors.New("research: -max-steps must be positive")
	}
	if o.SessionTokens < 0 {
		return o, errors.New("research: -session-tokens must not be negative")
	}
	if o.ModelMaxTokens <= 0 {
		return o, errors.New("research: -max-tokens must be positive")
	}
	if o.ContextChars <= 0 {
		return o, errors.New("research: -context-chars must be positive")
	}
	if o.Timeout <= 0 {
		return o, errors.New("research: -timeout must be positive")
	}
	if strings.TrimSpace(o.SessionsDir) == "" {
		return o, errors.New("research: -sessions is empty")
	}
	if o.SessionID == "" {
		if strings.TrimSpace(o.TaskID) == "" {
			return o, errors.New("research: a new session requires -task")
		}
		if strings.TrimSpace(o.ProgramID) == "" && strings.TrimSpace(o.EngagementFile) == "" {
			return o, errors.New("research: a new session requires -program or -engagement")
		}
	}
	if strings.TrimSpace(o.Endpoint) == "" || strings.TrimSpace(o.ProviderModel) == "" {
		return o, errors.New("research: -endpoint and -provider-model (or BOUNTYGRID_MODEL_*) are required")
	}
	return o, nil
}

type researchAuthzFile struct {
	AccountID        domain.AccountID `json:"account_id"`
	ProgramID        domain.ProgramID `json:"program_id"`
	AssetID          *domain.AssetID  `json:"asset_id,omitempty"`
	AllowedActions   []domain.Action  `json:"allowed_actions"`
	ExpiresInSeconds int              `json:"expires_in_seconds,omitempty"`
	ExpiresAt        *time.Time       `json:"expires_at,omitempty"`
	Summary          string           `json:"summary,omitempty"`
}

func loadResearchAuthz(path, programFlag string, now time.Time) (reliability.Authorization, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return reliability.Authorization{}, fmt.Errorf("research: read authz: %w", err)
	}
	var f researchAuthzFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return reliability.Authorization{}, fmt.Errorf("research: decode authz: %w", err)
	}
	if strings.TrimSpace(string(f.AccountID)) == "" || strings.TrimSpace(string(f.ProgramID)) == "" {
		return reliability.Authorization{}, errors.New("research: authz requires account_id and program_id")
	}
	if len(f.AllowedActions) == 0 {
		return reliability.Authorization{}, errors.New("research: authz requires a non-empty allowed_actions")
	}
	for _, action := range f.AllowedActions {
		if !action.Valid() {
			return reliability.Authorization{}, fmt.Errorf("research: authz has invalid action %q", action)
		}
	}
	if flagProgram := strings.TrimSpace(programFlag); flagProgram != "" && domain.ProgramID(flagProgram) != f.ProgramID {
		return reliability.Authorization{}, fmt.Errorf("research: authz program %s does not match -program %s", f.ProgramID, flagProgram)
	}
	expires := now.Add(time.Hour)
	if f.ExpiresAt != nil {
		expires = f.ExpiresAt.UTC()
	} else if f.ExpiresInSeconds > 0 {
		expires = now.Add(time.Duration(f.ExpiresInSeconds) * time.Second)
	}
	if !expires.After(now) {
		return reliability.Authorization{}, errors.New("research: authz is already expired")
	}
	return reliability.Authorization{
		AccountID: f.AccountID, ProgramID: f.ProgramID, AssetID: f.AssetID,
		AllowedActions: f.AllowedActions, ExpiresAt: expires, Summary: f.Summary,
	}, nil
}

func loadOrCreateResearchSession(store reliability.SessionStore, opts researchOptions, programID domain.ProgramID, now time.Time) (*reliability.ResearchSession, error) {
	if opts.SessionID != "" {
		session, err := store.Load(context.Background(), opts.SessionID)
		if err != nil {
			return nil, fmt.Errorf("research: load session: %w", err)
		}
		if session.ProgramID != programID {
			return nil, fmt.Errorf("research: session program %s does not match authz program %s", session.ProgramID, programID)
		}
		return session, nil
	}
	session := reliability.NewResearchSession("", domain.TaskID(opts.TaskID), now)
	session.ProgramID = programID
	session.Objective = strings.TrimSpace(opts.Objective)
	maxToolCalls := opts.MaxSteps
	session.Budget = reliability.Budget{
		MaxSteps: opts.MaxSteps, MaxToolCalls: maxToolCalls, MaxTokens: opts.SessionTokens,
	}
	if err := session.Validate(); err != nil {
		return nil, err
	}
	return session, nil
}

func containsTool(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func engagementHosts(program domain.Program, engagement *domain.EngagementAuthorization) []string {
	seen := map[string]struct{}{}
	var hosts []string
	for _, id := range engagement.AssetIDs {
		asset, _, ok := program.Scope.ResolveAsset(id)
		if !ok {
			continue
		}
		host := strings.TrimSpace(asset.Value)
		if host == "" {
			continue
		}
		if strings.Contains(host, "://") {
			if u, err := url.Parse(host); err == nil && u.Hostname() != "" {
				host = u.Hostname()
			}
		} else if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if _, dup := seen[host]; dup {
			continue
		}
		seen[host] = struct{}{}
		hosts = append(hosts, host)
	}
	return hosts
}

func researchEvidenceIDs(program domain.Program, raw string) []domain.EvidenceID {
	seen := make(map[domain.EvidenceID]struct{})
	var out []domain.EvidenceID
	add := func(id domain.EvidenceID) {
		id = domain.EvidenceID(strings.TrimSpace(string(id)))
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range program.Evidence {
		add(id)
	}
	for _, id := range strings.Split(raw, ",") {
		add(domain.EvidenceID(id))
	}
	return out
}

func loadEvidenceViews(ctx context.Context, repo *postgres.Repo, raw string) ([]reliability.EvidenceView, error) {
	var out []reliability.EvidenceView
	for _, id := range strings.Split(raw, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		ev, err := repo.GetEvidence(ctx, domain.EvidenceID(id))
		if err != nil {
			return nil, fmt.Errorf("research: load evidence %s: %w", id, err)
		}
		out = append(out, reliability.EvidenceView{
			ID: ev.ID, Kind: string(ev.SourceType), Source: string(ev.Platform),
			Summary: ev.PageTitle, ObservedAt: ev.CapturedAt,
		})
	}
	return out, nil
}

// staticPromotionSource supplies one already-verified verification to the
// promoting executor on the first successful step. The operator opts in with
// -promotion; the verifier still enforced scope, receipts and human review when
// executeVerify produced it.
type staticPromotionSource struct {
	verification *domain.Verification
	used         bool
}

func (s *staticPromotionSource) Verification(context.Context, reliability.ActionProposal, reliability.ExecutionResult) (*domain.Verification, bool, error) {
	if s.used || s.verification == nil {
		return nil, false, nil
	}
	s.used = true
	return s.verification, true, nil
}

// prefetchAssetList executes the local read-only asset inventory through the
// normal Action Gateway before the loop, so the planner sees the program's
// authoritative assets from the first step. DENY is not fatal: the loop can
// still work from stored evidence.
func prefetchAssetList(ctx context.Context, h *harness.Harness, session *reliability.ResearchSession, authz reliability.Authorization, programID domain.ProgramID, engagement *domain.EngagementAuthorization, now time.Time) error {
	req := domain.ActionRequest{
		ID:        reliability.StableID("prefetch", session.ID, string(programID), now.Format(time.RFC3339Nano)),
		Actor:     domain.ActorRef{Kind: domain.ActorHarness, ID: "research-prefetch"},
		AccountID: authz.AccountID, ProgramID: programID,
		Action: domain.ActionReadScope, Parameters: []byte(`{}`),
		Purpose: "research", RequestedAt: now,
	}
	decision, result, err := h.Execute(ctx, "list_assets", gateway.EvaluateInput{
		Request: req, Engagement: engagement, Now: now,
	})
	if err != nil {
		var denied harness.DeniedError
		if errors.As(err, &denied) {
			return nil
		}
		return err
	}
	if decision.Decision != domain.DecisionAllow {
		return nil
	}
	obs := reliability.NewObservation("list_assets", []byte(`{}`), result.Output, result.Output, result.Evidence, now)
	return session.AddObservation(obs)
}

type researchOutput struct {
	SessionID  string                    `json:"session_id"`
	State      reliability.ResearchState `json:"state"`
	Stop       reliability.StopReason    `json:"stop"`
	Steps      int                       `json:"steps"`
	TokensUsed int                       `json:"tokens_used"`
	Revision   uint64                    `json:"revision"`
}

func runResearch(ctx context.Context, args []string) error {
	opts, err := parseResearchOptions(args)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var authz reliability.Authorization
	var engagement *domain.EngagementAuthorization
	if opts.EngagementFile != "" {
		engagement, err = loadEngagement(opts.EngagementFile)
		if err != nil {
			return err
		}
		if opts.ProgramID != "" && domain.ProgramID(opts.ProgramID) != engagement.ProgramID {
			return fmt.Errorf("research: engagement program %s does not match -program %s", engagement.ProgramID, opts.ProgramID)
		}
		if !engagement.ExpiresAt.After(now) {
			return errors.New("research: engagement is already expired")
		}
		opts.ProgramID = string(engagement.ProgramID)
		if opts.AuthzFile != "" {
			fileAuthz, aerr := loadResearchAuthz(opts.AuthzFile, opts.ProgramID, now)
			if aerr != nil {
				return aerr
			}
			if fileAuthz.AccountID != engagement.AccountID || fileAuthz.ProgramID != engagement.ProgramID {
				return errors.New("research: -authz account/program does not match the engagement")
			}
		}
		authz = reliability.Authorization{
			AccountID: engagement.AccountID, ProgramID: engagement.ProgramID,
			AssetIDs:       append([]domain.AssetID(nil), engagement.AssetIDs...),
			AllowedActions: append([]domain.Action(nil), engagement.AllowedActions...),
			ExpiresAt:      engagement.ExpiresAt,
			Summary:        "engagement " + string(engagement.ID),
		}
	} else {
		authz, err = loadResearchAuthz(opts.AuthzFile, opts.ProgramID, now)
		if err != nil {
			return err
		}
	}
	programID := authz.ProgramID
	if strings.TrimSpace(opts.ProgramID) == "" {
		opts.ProgramID = string(programID)
	}

	d, err := dsn()
	if err != nil {
		return err
	}
	pool, err := postgres.Open(ctx, d)
	if err != nil {
		return err
	}
	defer pool.Close()
	repo := postgres.NewRepo(pool)

	evidence, err := loadEvidenceViews(ctx, repo, opts.EvidenceIDs)
	if err != nil {
		return err
	}
	store, err := reliability.NewFileSessionStore(opts.SessionsDir)
	if err != nil {
		return err
	}
	session, err := loadOrCreateResearchSession(store, opts, programID, now)
	if err != nil {
		return err
	}

	provider, err := openai.New(openai.Config{
		Name: opts.ProviderName, Model: opts.ProviderModel,
		Endpoint: opts.Endpoint, Timeout: opts.Timeout,
	})
	if err != nil {
		return err
	}
	router, err := model.New(model.Options{
		Providers:      []model.Provider{provider},
		PolicyResolver: model.StorePolicyResolver{Store: repo},
		Now:            func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return err
	}
	rules, err := loadOptionalRules(opts.RulesFile)
	if err != nil {
		return err
	}
	program, err := repo.GetProgram(ctx, programID)
	if err != nil {
		return fmt.Errorf("research: load program %s: %w", programID, err)
	}
	if engagement != nil {
		for _, id := range engagement.AssetIDs {
			asset, _, ok := program.Scope.ResolveAsset(id)
			if !ok || program.Scope.CheckAsset(asset) != domain.ScopeMatchIncluded {
				return fmt.Errorf("research: engagement asset %s is not in the program's granted scope", id)
			}
		}
	}
	allowedEvidence := researchEvidenceIDs(program, opts.EvidenceIDs)
	if len(allowedEvidence) == 0 {
		return errors.New("research: no evidence IDs (run sync -persist or pass -evidence)")
	}
	reg := harness.NewRegistry()
	for _, spec := range []struct {
		name   string
		action domain.Action
	}{
		{"read_scope", domain.ActionReadScope},
		{"view_rules", domain.ActionViewRules},
	} {
		tool, err := research.NewEvidenceTool(research.EvidenceToolConfig{
			Name: spec.name, Action: spec.action, Allowed: allowedEvidence,
			Lookup: repo, RawRoot: opts.RawDir,
		})
		if err != nil {
			return err
		}
		if err := reg.Register(tool); err != nil {
			return err
		}
	}
	if err := reg.Register(harness.ReadOnlyTool{
		ToolName: "report_draft", Action: domain.ActionReportDraft,
		Description: "local report draft",
	}); err != nil {
		return err
	}
	toolNames := []string{"view_rules", "read_scope", "report_draft"}
	if assetTool, err := research.NewProgramAssetTool(program, 200); err == nil {
		if err := reg.Register(assetTool); err != nil {
			return err
		}
		toolNames = append(toolNames, "list_assets")
	}
	if engagement != nil {
		httpTool, err := research.NewHTTPTool(research.HTTPToolConfig{
			Name: "http_request", Platform: program.Platform,
			Recorder:    &httpEvidenceRecorder{repo: repo, platform: program.Platform, rawDir: opts.RawDir},
			MaxRequests: engagement.MaxRequests, MaxRPS: engagement.MaxRPS,
			MaxBodyBytes: engagement.MaxBodyBytes, MaxResponseBytes: 64 << 10,
		})
		if err != nil {
			return err
		}
		if err := reg.Register(httpTool); err != nil {
			return err
		}
		toolNames = append(toolNames, "http_request")
	}
	proposer, err := reliability.NewModelProposer(reliability.ModelProposerConfig{
		Router: router, ProgramID: programID, MaxTokens: opts.ModelMaxTokens,
		Tools: toolNames,
		ToolDescriptions: map[string]string{
			"read_scope":   "read a stored scope evidence record",
			"view_rules":   "read a stored rules/policy evidence record",
			"list_assets":  "list the authoritative in-scope assets; no network request",
			"http_request": "send one bounded GET/POST to an engagement-authorized asset",
			"report_draft": "produce a local report draft",
		},
	})
	if err != nil {
		return err
	}
	engine := policy.NewEngineWithRules(rules)
	auditStore := postgres.NewAuditStore(pool)
	g := gateway.New(repo, engine, auditStore, postgres.NewPostgresApprovalLedger(pool))
	sandbox := &harness.Sandbox{}
	if engagement != nil {
		sandbox.AllowedHosts = engagementHosts(program, engagement)
		sandbox.AllowLoopback = opts.AllowLoopback
	}
	h := harness.New(reg, g, auditStore, sandbox,
		&harness.Budget{MaxCost: domain.Money{Amount: opts.BudgetCNY, Currency: "CNY"}})
	h.SetReceiptStore(repo)
	h.SetBroker(capability.NewMemoryBroker(
		capability.WithDailyQuota(capability.PostgresDailyQuota{Store: repo}),
	))
	revocations := capability.PostgresRevocationRegistry{Store: repo}
	h.SetRevocationRegistry(revocations)
	h.SetGrantValidator(capability.ProgramValidator{Programs: repo, Accounts: repo, Revocations: revocations})
	if err := h.RequireProductionExecution(); err != nil {
		return err
	}
	if opts.Workspace != "" {
		if err := h.SetWorkspace(opts.Workspace); err != nil {
			return err
		}
		defer func() { _ = h.Close() }()
	}

	if containsTool(toolNames, "list_assets") {
		if err := prefetchAssetList(ctx, h, session, authz, programID, engagement, time.Now().UTC()); err != nil {
			return fmt.Errorf("research: prefetch assets: %w", err)
		}
	}
	executor, err := research.NewHarnessExecutor(research.HarnessExecutorConfig{
		Harness: h, Actor: domain.ActorRef{Kind: domain.ActorHarness, ID: "research-worker"},
		AccountID: authz.AccountID, ProgramID: programID, Purpose: "research",
		Engagement: engagement, Now: func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return err
	}
	var engineExecutor reliability.Executor = executor
	if opts.PromotionFile != "" {
		vf, err := loadVerifyFile(opts.PromotionFile)
		if err != nil {
			return err
		}
		finding := vf.Finding.toDomain()
		if strings.TrimSpace(string(finding.ID)) == "" {
			return errors.New("research: promotion finding id is empty")
		}
		factProgram := vf.ProgramID
		if factProgram == "" {
			factProgram = finding.ProgramID
		}
		if factProgram != programID {
			return fmt.Errorf("research: promotion finding program %s does not match authz program %s", factProgram, programID)
		}
		verified, err := executeVerify(ctx, repo, vf, true, now)
		if err != nil {
			return fmt.Errorf("research: promotion verification: %w", err)
		}
		if verified.Verification.Verdict != domain.VerdictVerified {
			return fmt.Errorf("research: promotion verification is %s, not VERIFIED", verified.Verification.Verdict)
		}
		promoter, err := research.NewPromotingExecutor(executor,
			&staticPromotionSource{verification: &verified.Verification}, repo,
			research.FactBinding{
				ProgramID: programID, FindingID: finding.ID,
				AssetID: finding.AssetID, Statement: finding.Title,
			})
		if err != nil {
			return err
		}
		engineExecutor = promoter
	}
	worker, err := research.New(research.Config{
		Store: store, Proposer: proposer, Executor: engineExecutor,
		MaxSteps: opts.MaxSteps, RequireProposerUsage: true,
		GoalReached: reliability.VerifiedFactGoal(),
		Now:         func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return err
	}
	result, err := worker.Run(ctx, research.RunInput{
		Session: session, Authorization: authz, Evidence: evidence,
		ContextBudget: reliability.ContextBudget{MaxChars: opts.ContextChars},
	})
	if err != nil {
		return err
	}
	return jsonEncoder().Encode(researchOutput{
		SessionID: result.SessionID, State: session.State, Stop: result.Stop,
		Steps: result.StepsExecuted(), TokensUsed: session.Budget.TokensUsed,
		Revision: session.Revision,
	})
}
