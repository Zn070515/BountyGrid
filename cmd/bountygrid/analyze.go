package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/model"
	"github.com/Zn070515/BountyGrid/internal/model/openai"
	"github.com/Zn070515/BountyGrid/internal/redact"
	"github.com/Zn070515/BountyGrid/internal/store/postgres"
)

type analyzeOptions struct {
	ProgramID     string
	EvidenceIDs   string
	RawDir        string
	Endpoint      string
	ProviderModel string
	ProviderName  string
	MaxTokens     int
	Timeout       time.Duration
	MaxEvidence   int
}

func parseAnalyzeOptions(args []string) (analyzeOptions, error) {
	var o analyzeOptions
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.ProgramID, "program", "", "program id")
	fs.StringVar(&o.EvidenceIDs, "evidence", "", "comma-separated evidence IDs (already captured, no new requests)")
	fs.StringVar(&o.RawDir, "raw-dir", ".evidence", "root of captured redacted evidence")
	fs.StringVar(&o.Endpoint, "endpoint", os.Getenv("BOUNTYGRID_MODEL_ENDPOINT"), "loopback OpenAI-compatible base URL")
	fs.StringVar(&o.ProviderModel, "provider-model", os.Getenv("BOUNTYGRID_MODEL_NAME"), "provider model name")
	fs.StringVar(&o.ProviderName, "provider-name", "strata", "provider name recorded in the model call")
	fs.IntVar(&o.MaxTokens, "max-tokens", 2000, "model output ceiling")
	fs.DurationVar(&o.Timeout, "timeout", 120*time.Second, "per-model-call timeout")
	fs.IntVar(&o.MaxEvidence, "max-evidence-bytes", 48<<10, "total evidence content ceiling")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if strings.TrimSpace(o.ProgramID) == "" || strings.TrimSpace(o.EvidenceIDs) == "" {
		return o, errors.New("analyze: -program and -evidence are required")
	}
	if o.MaxTokens <= 0 || o.MaxEvidence <= 0 || o.Timeout <= 0 {
		return o, errors.New("analyze: limits must be positive")
	}
	if o.Endpoint == "" || o.ProviderModel == "" {
		return o, errors.New("analyze: -endpoint and -provider-model (or BOUNTYGRID_MODEL_*) are required")
	}
	return o, nil
}

type candidateAnalysis struct {
	Title           string   `json:"title"`
	AssetID         string   `json:"asset_id"`
	EvidenceRef     string   `json:"evidence_ref"`
	Hypothesis      string   `json:"hypothesis"`
	WhySuspicious   string   `json:"why_suspicious"`
	SeverityGuess   string   `json:"severity_guess"`
	Confidence      float64  `json:"confidence"`
	MissingEvidence []string `json:"missing_evidence,omitempty"`
	AssetKnown      bool     `json:"asset_known"`
}

type analyzeOutput struct {
	Program    string              `json:"program"`
	Model      string              `json:"model"`
	Candidates []candidateAnalysis `json:"candidates"`
	Usage      model.Usage         `json:"usage"`
	Evidence   []string            `json:"evidence_refs"`
}

func runAnalyze(ctx context.Context, args []string) error {
	opts, err := parseAnalyzeOptions(args)
	if err != nil {
		return err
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
	program, err := repo.GetProgram(ctx, domain.ProgramID(opts.ProgramID))
	if err != nil {
		return fmt.Errorf("analyze: load program: %w", err)
	}
	evidence, refs, err := loadAnalyzeEvidence(ctx, repo, opts)
	if err != nil {
		return err
	}
	prompt, system := buildAnalyzePrompt(program, evidence)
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
	})
	if err != nil {
		return err
	}
	temperature := 0.0
	resp, err := router.Route(ctx, model.ModelRequest{
		ProgramID: program.ID, StepID: "analysis", Purpose: model.PurposeAnalyze,
		DataClass: model.DataSensitive,
		Input:     []model.Message{{Role: "system", Content: system}, {Role: "user", Content: prompt}},
		MaxTokens: opts.MaxTokens, Thinking: model.ThinkingOff,
		ContextBand: model.BandInteractive, Temperature: &temperature,
	})
	if err != nil {
		return fmt.Errorf("analyze: model call: %w", err)
	}
	if resp.Outcome() != model.OutcomeAnswered {
		return fmt.Errorf("analyze: model response outcome %s", resp.Outcome())
	}
	candidates, err := parseCandidateAnalysis(resp.Content, program)
	if err != nil {
		return err
	}
	return jsonEncoder().Encode(analyzeOutput{
		Program: string(program.ID), Model: resp.Model,
		Candidates: candidates, Usage: resp.Usage, Evidence: refs,
	})
}

func loadAnalyzeEvidence(ctx context.Context, repo *postgres.Repo, opts analyzeOptions) (string, []string, error) {
	root, err := filepath.Abs(opts.RawDir)
	if err != nil {
		return "", nil, err
	}
	var parts []string
	var refs []string
	total := 0
	for _, raw := range strings.Split(opts.EvidenceIDs, ",") {
		id := domain.EvidenceID(strings.TrimSpace(raw))
		if id == "" {
			continue
		}
		ev, err := repo.GetEvidence(ctx, id)
		if err != nil {
			return "", nil, fmt.Errorf("analyze: load evidence %s: %w", id, err)
		}
		content, err := readAnalyzeRaw(ev.RawRef, root)
		if err != nil {
			return "", nil, err
		}
		if total+len(content) > opts.MaxEvidence {
			remaining := opts.MaxEvidence - total
			if remaining < 0 {
				remaining = 0
			}
			content = content[:remaining]
		}
		total += len(content)
		ref := shortRef(string(id))
		refs = append(refs, ref)
		parts = append(parts, fmt.Sprintf("EVIDENCE ref=%s url=%s source=%s captured_at=%s\n%s",
			ref, ev.URL, ev.SourceType, ev.CapturedAt.UTC().Format(time.RFC3339), content))
		if total >= opts.MaxEvidence {
			break
		}
	}
	if len(parts) == 0 {
		return "", nil, errors.New("analyze: no evidence content")
	}
	return strings.Join(parts, "\n\n"), refs, nil
}

func readAnalyzeRaw(rawRef, root string) (string, error) {
	if strings.TrimSpace(rawRef) == "" {
		return "", errors.New("analyze: evidence has no raw reference")
	}
	path := rawRef
	if !filepath.IsAbs(path) {
		path = filepath.Join(".", path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("analyze: raw evidence is outside the configured root")
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", fmt.Errorf("analyze: read raw evidence: %w", err)
	}
	redacted, _ := redact.Redact(string(data))
	return redacted, nil
}

func buildAnalyzePrompt(program domain.Program, evidence string) (string, string) {
	system := `You are a read-only security analyst. You do NOT send requests, generate payloads, or claim verification.
Return ONLY JSON: {"candidates":[{"title":"...","asset_id":"...","evidence_ref":"...","hypothesis":"...","why_suspicious":"...","severity_guess":"critical|high|medium|low|info","confidence":0.0,"missing_evidence":["..."]}]}
Rules:
- Candidates must be grounded in the supplied evidence; return fewer or none if the evidence does not justify them.
- asset_id must be one of the program's in-scope asset IDs.
- No exploit payloads or step-by-step attack instructions; describe the suspected weakness and what additional evidence would confirm it.
- This is a hypothesis, not a verified finding.`
	var b strings.Builder
	fmt.Fprintf(&b, "PROGRAM %s (%s)\nSCOPE ASSETS:\n", program.ID, program.Name)
	for _, asset := range program.Scope.Include {
		if asset.InScope && strings.TrimSpace(asset.Value) != "" {
			fmt.Fprintf(&b, "- %s = %s\n", asset.ID, asset.Value)
		}
	}
	b.WriteString("\nCAPTURED EVIDENCE (read-only; no new requests):\n")
	b.WriteString(evidence)
	b.WriteString("\n\nReturn the candidate JSON now.")
	return b.String(), system
}

func parseCandidateAnalysis(content string, program domain.Program) ([]candidateAnalysis, error) {
	start := strings.IndexByte(content, '{')
	end := strings.LastIndexByte(content, '}')
	if start < 0 || end <= start {
		return nil, errors.New("analyze: model returned no JSON object")
	}
	var doc struct {
		Candidates []candidateAnalysis `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &doc); err != nil {
		return nil, fmt.Errorf("analyze: decode candidates: %w", err)
	}
	known := make(map[string]struct{}, len(program.Scope.Include))
	for _, asset := range program.Scope.Include {
		known[string(asset.ID)] = struct{}{}
	}
	for i := range doc.Candidates {
		_, doc.Candidates[i].AssetKnown = known[doc.Candidates[i].AssetID]
		if doc.Candidates[i].Confidence < 0 {
			doc.Candidates[i].Confidence = 0
		}
		if doc.Candidates[i].Confidence > 1 {
			doc.Candidates[i].Confidence = 1
		}
	}
	return doc.Candidates, nil
}

func shortRef(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:12]
}
