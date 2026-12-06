package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zn070515/BountyGrid/internal/capability"
	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/gateway"
	"github.com/Zn070515/BountyGrid/internal/harness"
	"github.com/Zn070515/BountyGrid/internal/policy"
	"github.com/Zn070515/BountyGrid/internal/reliability"
	"github.com/Zn070515/BountyGrid/internal/research"
	"github.com/Zn070515/BountyGrid/internal/store/postgres"
)

type reconOptions struct {
	ProgramID      string
	EngagementFile string
	RawDir         string
	Paths          string
	MaxAssets      int
	AssetID        string
	Method         string
	Body           string
	Header         string
	Timeout        time.Duration
}

func parseReconOptions(args []string) (reconOptions, error) {
	var o reconOptions
	fs := flag.NewFlagSet("recon", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.ProgramID, "program", "", "program id")
	fs.StringVar(&o.EngagementFile, "engagement", "", "operator-signed engagement JSON (GET only)")
	fs.StringVar(&o.RawDir, "raw-dir", ".evidence", "root of captured redacted evidence")
	fs.StringVar(&o.Paths, "paths", "/robots.txt,/sitemap.xml,/.well-known/security.txt", "comma-separated fixed paths (no scanning)")
	fs.IntVar(&o.MaxAssets, "max-assets", 0, "maximum engagement assets to visit (0 = all)")
	fs.StringVar(&o.AssetID, "asset", "", "only use this engagement asset id")
	fs.StringVar(&o.Method, "method", "GET", "HTTP method (GET or POST)")
	fs.StringVar(&o.Body, "body", "", "request body for POST")
	fs.StringVar(&o.Header, "header", "", "extra headers, Name: Value; Name2: Value2")
	fs.DurationVar(&o.Timeout, "timeout", 10*time.Minute, "overall command timeout")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if strings.TrimSpace(o.ProgramID) == "" || strings.TrimSpace(o.EngagementFile) == "" {
		return o, errors.New("recon: -program and -engagement are required")
	}
	for _, p := range strings.Split(o.Paths, ",") {
		p = strings.TrimSpace(p)
		if p == "" || !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\r\n") {
			return o, fmt.Errorf("recon: invalid path %q", p)
		}
	}
	if o.MaxAssets < 0 {
		return o, errors.New("recon: -max-assets must not be negative")
	}
	o.Method = strings.ToUpper(strings.TrimSpace(o.Method))
	if o.Method != "GET" && o.Method != "POST" {
		return o, fmt.Errorf("recon: method %q is not allowed", o.Method)
	}
	if o.Method == "GET" && o.Body != "" {
		return o, errors.New("recon: GET must not carry a body")
	}
	if _, err := parseReconHeader(o.Header); err != nil {
		return o, err
	}
	return o, nil
}

func parseReconHeader(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		sep := strings.IndexAny(part, ":=")
		if sep <= 0 {
			return nil, fmt.Errorf("recon: invalid header %q", part)
		}
		name := strings.TrimSpace(part[:sep])
		value := strings.TrimSpace(part[sep+1:])
		if name == "" || strings.ContainsAny(name, "\r\n") || strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("recon: invalid header %q", part)
		}
		out[name] = value
	}
	return out, nil
}

type reconForm struct {
	Action string `json:"action,omitempty"`
	Method string `json:"method,omitempty"`
}

type reconResult struct {
	AssetID         string          `json:"asset_id"`
	Path            string          `json:"path"`
	URL             string          `json:"url"`
	Status          int             `json:"status"`
	EvidenceID      string          `json:"evidence_id,omitempty"`
	Title           string          `json:"title,omitempty"`
	Generator       string          `json:"generator,omitempty"`
	Links           []string        `json:"links,omitempty"`
	ScriptHosts     []string        `json:"script_hosts,omitempty"`
	Forms           []reconForm     `json:"forms,omitempty"`
	SecurityHeaders map[string]bool `json:"security_headers,omitempty"`
	BodyPreview     string          `json:"body_preview,omitempty"`
	Error           string          `json:"error,omitempty"`
}

type reconOutput struct {
	Program  string        `json:"program"`
	EngageID string        `json:"engagement"`
	Results  []reconResult `json:"results"`
	Skipped  []string      `json:"skipped,omitempty"`
}

func runRecon(ctx context.Context, args []string) error {
	opts, err := parseReconOptions(args)
	if err != nil {
		return err
	}
	engagement, err := loadEngagement(opts.EngagementFile)
	if err != nil {
		return err
	}
	if engagement.ProgramID != domain.ProgramID(opts.ProgramID) {
		return errors.New("recon: engagement program does not match -program")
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
	program, err := repo.GetProgram(ctx, engagement.ProgramID)
	if err != nil {
		return fmt.Errorf("recon: load program: %w", err)
	}
	assets := make(map[domain.AssetID]domain.Asset)
	for _, id := range engagement.AssetIDs {
		asset, _, ok := program.Scope.ResolveAsset(id)
		if !ok || program.Scope.CheckAsset(asset) != domain.ScopeMatchIncluded {
			return fmt.Errorf("recon: engagement asset %s is not in the granted scope", id)
		}
		assets[id] = asset
	}
	rules, err := loadOptionalRules("")
	if err != nil {
		return err
	}
	engine := policy.NewEngineWithRules(rules)
	auditStore := postgres.NewAuditStore(pool)
	g := gateway.New(repo, engine, auditStore, postgres.NewPostgresApprovalLedger(pool))
	recorder := &httpEvidenceRecorder{repo: repo, platform: program.Platform, rawDir: opts.RawDir}
	httpTool, err := research.NewHTTPTool(research.HTTPToolConfig{
		Name: "http_request", Platform: program.Platform, Recorder: recorder,
		MaxRequests: engagement.MaxRequests, MaxRPS: engagement.MaxRPS,
		MaxBodyBytes: engagement.MaxBodyBytes, MaxResponseBytes: 64 << 10,
	})
	if err != nil {
		return err
	}
	reg := harness.NewRegistry()
	if err := reg.Register(httpTool); err != nil {
		return err
	}
	h := harness.New(reg, g, auditStore, &harness.Sandbox{
		AllowedHosts: engagementHosts(program, engagement), AllowLoopback: false,
	}, &harness.Budget{MaxCost: domain.Money{Currency: "CNY"}})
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

	paths := splitPaths(opts.Paths)
	assetIDs := make([]domain.AssetID, 0, len(assets))
	for id := range assets {
		assetIDs = append(assetIDs, id)
	}
	sort.Slice(assetIDs, func(i, j int) bool { return assetIDs[i] < assetIDs[j] })
	if opts.MaxAssets > 0 && len(assetIDs) > opts.MaxAssets {
		assetIDs = assetIDs[:opts.MaxAssets]
	}
	if opts.AssetID != "" {
		if _, ok := assets[domain.AssetID(opts.AssetID)]; !ok {
			return fmt.Errorf("recon: -asset %s is not in the engagement", opts.AssetID)
		}
		assetIDs = []domain.AssetID{domain.AssetID(opts.AssetID)}
	}
	extraHeaders, err := parseReconHeader(opts.Header)
	if err != nil {
		return err
	}
	out := reconOutput{Program: string(program.ID), EngageID: string(engagement.ID)}
	now := time.Now().UTC()
	for _, assetID := range assetIDs {
		for _, path := range paths {
			paramMap := map[string]any{"method": opts.Method, "path": path}
			if opts.Body != "" {
				paramMap["body"] = opts.Body
			}
			if len(extraHeaders) > 0 {
				paramMap["headers"] = extraHeaders
			}
			params, _ := json.Marshal(paramMap)
			keySeed := []string{"recon", string(engagement.ID), string(assetID), path}
			if opts.Method == "POST" {
				keySeed = append(keySeed, fmt.Sprint(now.UnixNano()))
			}
			req := domain.ActionRequest{
				ID:        reliability.StableID("recon", append(keySeed, fmt.Sprint(now.UnixNano()))...),
				Actor:     domain.ActorRef{Kind: domain.ActorHarness, ID: "recon"},
				AccountID: engagement.AccountID, ProgramID: program.ID,
				AssetID: &assetID, Action: domain.ActionActiveHTTP, Method: opts.Method,
				Parameters: params, Purpose: "bounded recon probe", RequestedAt: now,
				IdempotencyKey: reliability.StableID(keySeed[0], keySeed[1:]...),
			}
			decision, result, err := h.Execute(ctx, "http_request", gateway.EvaluateInput{
				Request: req, Engagement: engagement, Now: now,
			})
			if err != nil {
				out.Skipped = append(out.Skipped, fmt.Sprintf("%s %s: %v", assetID, path, err))
				if decision.Decision == domain.DecisionDeny || isBudgetDenied(err) {
					return jsonEncoder().Encode(out)
				}
				continue
			}
			row := reconResult{AssetID: string(assetID), Path: path, Status: extractStatus(result.Output)}
			if len(result.Evidence) > 0 {
				row.EvidenceID = string(result.Evidence[0])
				ev, err := repo.GetEvidence(ctx, result.Evidence[0])
				if err == nil {
					raw, rerr := readAnalyzeRaw(ev.RawRef, mustAbs(opts.RawDir))
					if rerr == nil {
						enrichRecon(&row, raw)
						if opts.Method == "POST" {
							_, body := parseEvidencePayload(raw)
							if len(body) > 400 {
								body = body[:400]
							}
							row.BodyPreview = body
						}
					}
				}
			}
			out.Results = append(out.Results, row)
		}
	}
	return jsonEncoder().Encode(out)
}

func splitPaths(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func mustAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

func isBudgetDenied(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "daily limit") ||
		strings.Contains(strings.ToLower(err.Error()), "budget")
}

func extractStatus(output string) int {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "status=") {
			var n int
			_, _ = fmt.Sscanf(line, "status=%d", &n)
			return n
		}
	}
	return 0
}

var (
	titleRE     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	generatorRE = regexp.MustCompile(`(?is)<meta[^>]+name=["']generator["'][^>]*content=["']([^"']+)`)
	hrefRE      = regexp.MustCompile(`(?is)href=["']([^"']+)`)
	srcRE       = regexp.MustCompile(`(?is)<script[^>]+src=["']([^"']+)`)
	formRE      = regexp.MustCompile(`(?is)<form([^>]*)>`)
	actionRE    = regexp.MustCompile(`(?is)action=["']([^"']*)`)
	methodRE    = regexp.MustCompile(`(?is)method=["']([^"']*)`)
)

func enrichRecon(row *reconResult, raw string) {
	headers, body := parseEvidencePayload(raw)
	row.SecurityHeaders = securityHeaders(headers)
	if m := titleRE.FindStringSubmatch(body); len(m) == 2 {
		row.Title = strings.TrimSpace(m[1])
	}
	if m := generatorRE.FindStringSubmatch(body); len(m) == 2 {
		row.Generator = strings.TrimSpace(m[1])
	}
	row.Links = uniqueStrings(hrefRE.FindAllStringSubmatch(body, -1), 1, 50)
	row.ScriptHosts = scriptHosts(body)
	for _, m := range formRE.FindAllStringSubmatch(body, -1) {
		attrs := ""
		if len(m) > 1 {
			attrs = m[1]
		}
		f := reconForm{}
		if a := actionRE.FindStringSubmatch(attrs); len(a) == 2 {
			f.Action = a[1]
		}
		if mm := methodRE.FindStringSubmatch(attrs); len(mm) == 2 {
			f.Method = strings.ToUpper(mm[1])
		}
		if f.Action != "" || f.Method != "" {
			row.Forms = append(row.Forms, f)
		}
	}
}

func parseEvidencePayload(raw string) (map[string]string, string) {
	headers := map[string]string{}
	lines := strings.Split(raw, "\n")
	inHeaders := false
	bodyStart := -1
	for i, line := range lines {
		switch {
		case strings.TrimSpace(line) == "response_headers:":
			inHeaders = true
		case strings.TrimSpace(line) == "request_body:":
			inHeaders = false
		case strings.TrimSpace(line) == "response_body:":
			bodyStart = i + 1
			inHeaders = false
		case inHeaders && strings.Contains(line, ":"):
			parts := strings.SplitN(line, ":", 2)
			headers[strings.ToLower(strings.TrimSpace(parts[0]))] = strings.TrimSpace(parts[1])
		}
		if bodyStart >= 0 {
			break
		}
	}
	body := ""
	if bodyStart >= 0 && bodyStart <= len(lines) {
		body = strings.Join(lines[bodyStart:], "\n")
	}
	return headers, body
}

func securityHeaders(headers map[string]string) map[string]bool {
	names := []string{
		"content-security-policy", "x-frame-options", "x-content-type-options",
		"referrer-policy", "strict-transport-security", "permissions-policy",
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = headers[n] != ""
	}
	return out
}

func uniqueStrings(matches [][]string, group, limit int) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, m := range matches {
		if group >= len(m) {
			continue
		}
		v := strings.TrimSpace(m[group])
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func scriptHosts(body string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, m := range srcRE.FindAllStringSubmatch(body, -1) {
		if len(m) < 2 {
			continue
		}
		host := hostFromURL(m[1])
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
		if len(out) >= 30 {
			break
		}
	}
	return out
}

func hostFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
