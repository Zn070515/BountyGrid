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
	"regexp"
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
	MentionedHosts  []string `json:"mentioned_hosts,omitempty"`
}

type rejectedCandidate struct {
	Title   string   `json:"title"`
	AssetID string   `json:"asset_id"`
	Reason  string   `json:"reason"`
	Hosts   []string `json:"hosts,omitempty"`
}

type analyzeOutput struct {
	Program    string              `json:"program"`
	Model      string              `json:"model"`
	Candidates []candidateAnalysis `json:"candidates"`
	Rejected   []rejectedCandidate `json:"rejected,omitempty"`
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
	candidates, rejected, err := parseCandidateAnalysis(resp.Content, program)
	if err != nil {
		return err
	}
	return jsonEncoder().Encode(analyzeOutput{
		Program: string(program.ID), Model: resp.Model,
		Candidates: candidates, Rejected: rejected, Usage: resp.Usage, Evidence: refs,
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
- Only hosts listed in SCOPE ASSETS are valid. A candidate that depends on any other host is invalid and will be rejected.
- asset_id must be the asset whose host the candidate actually concerns, not merely the page you were reading.
- Client-side absence of a control does not prove the server lacks it; say what evidence would be needed.
- Do not assign medium/high severity without evidence of impact; program rules such as "XSS needs cookie/worm impact" apply.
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

func parseCandidateAnalysis(content string, program domain.Program) ([]candidateAnalysis, []rejectedCandidate, error) {
	start := strings.IndexByte(content, '{')
	end := strings.LastIndexByte(content, '}')
	if start < 0 || end <= start {
		return nil, nil, errors.New("analyze: model returned no JSON object")
	}
	var doc struct {
		Candidates []candidateAnalysis `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &doc); err != nil {
		return nil, nil, fmt.Errorf("analyze: decode candidates: %w", err)
	}
	assets := make(map[string]domain.Asset, len(program.Scope.Include))
	for _, asset := range program.Scope.Include {
		assets[string(asset.ID)] = asset
	}
	accepted := make([]candidateAnalysis, 0, len(doc.Candidates))
	rejected := make([]rejectedCandidate, 0)
	for _, c := range doc.Candidates {
		if c.Confidence < 0 {
			c.Confidence = 0
		}
		if c.Confidence > 1 {
			c.Confidence = 1
		}
		c.MentionedHosts = mentionedHosts(c)
		asset, known := assets[c.AssetID]
		c.AssetKnown = known
		if !known {
			rejected = append(rejected, rejectedCandidate{Title: c.Title, AssetID: c.AssetID, Reason: "unknown asset_id", Hosts: c.MentionedHosts})
			continue
		}
		if len(c.MentionedHosts) == 0 {
			rejected = append(rejected, rejectedCandidate{Title: c.Title, AssetID: c.AssetID, Reason: "no concrete host in the candidate"})
			continue
		}
		var inside, outside []string
		for _, host := range c.MentionedHosts {
			if program.Scope.CheckAsset(domain.Asset{Value: host, InScope: true}) == domain.ScopeMatchIncluded {
				inside = append(inside, host)
			} else {
				outside = append(outside, host)
			}
		}
		if len(inside) == 0 {
			rejected = append(rejected, rejectedCandidate{
				Title: c.Title, AssetID: c.AssetID,
				Reason: "no in-scope host: " + strings.Join(outside, ", "), Hosts: c.MentionedHosts,
			})
			continue
		}
		if !mentionedMatchesAsset(asset, c.MentionedHosts) {
			rejected = append(rejected, rejectedCandidate{
				Title: c.Title, AssetID: c.AssetID,
				Reason: "asset_id does not match the mentioned host", Hosts: c.MentionedHosts,
			})
			continue
		}
		if c.Confidence < 0.2 {
			c.SeverityGuess = "info"
		}
		accepted = append(accepted, c)
	}
	return accepted, rejected, nil
}

var (
	urlHostRE   = regexp.MustCompile(`(?i)https?://([a-z0-9][a-z0-9.\-]*)`)
	bareHostRE  = regexp.MustCompile(`(?i)\b((?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,24})\b`)
	ipv4RE      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	fileLikeTLD = map[string]struct{}{
		"js": {}, "css": {}, "json": {}, "html": {}, "htm": {}, "php": {},
		"png": {}, "jpg": {}, "jpeg": {}, "gif": {}, "svg": {}, "ico": {},
		"woff": {}, "woff2": {}, "ttf": {}, "map": {}, "txt": {}, "xml": {},
		"webp": {},
	}
)

func mentionedHosts(c candidateAnalysis) []string {
	text := strings.Join([]string{
		c.Title, c.Hypothesis, c.WhySuspicious, strings.Join(c.MissingEvidence, " "),
	}, "\n")
	seen := make(map[string]struct{})
	var out []string
	add := func(host string) {
		host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if host == "" {
			return
		}
		if _, ok := seen[host]; ok {
			return
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	for _, m := range urlHostRE.FindAllStringSubmatch(text, -1) {
		add(m[1])
	}
	for _, m := range bareHostRE.FindAllStringSubmatch(text, -1) {
		host := m[1]
		if i := strings.LastIndexByte(host, '.'); i >= 0 {
			if _, fileLike := fileLikeTLD[strings.ToLower(host[i+1:])]; fileLike {
				continue
			}
		}
		add(host)
	}
	for _, m := range ipv4RE.FindAllString(text, -1) {
		add(m)
	}
	return out
}

func mentionedMatchesAsset(asset domain.Asset, hosts []string) bool {
	pattern := strings.ToLower(strings.TrimSpace(asset.Value))
	for _, host := range hosts {
		if host == pattern {
			return true
		}
		if strings.HasPrefix(pattern, "*.") && strings.HasSuffix(host, pattern[1:]) && len(host) > len(pattern)-1 {
			return true
		}
	}
	return false
}

func shortRef(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:12]
}
