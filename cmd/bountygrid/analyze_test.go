package main

import (
	"strings"
	"testing"

	"github.com/Zn070515/BountyGrid/internal/domain"
)

func analyzeProgram() domain.Program {
	return domain.Program{
		ID: "vulbox/jlc", Platform: domain.PlatformVulbox, Name: "JLC",
		Scope: domain.Scope{
			Visibility: domain.ScopePublic, Access: domain.ScopeAccessGranted, ContentsKnown: true,
			Include: []domain.Asset{
				{ID: "jlc-asset-1", ProgramID: "vulbox/jlc", Value: "jlc.com", InScope: true},
				{ID: "jlc-asset-www", ProgramID: "vulbox/jlc", Value: "www.jlc.com", InScope: true},
				{ID: "jlc-asset-m", ProgramID: "vulbox/jlc", Value: "m.jlc.com", InScope: true},
			},
		},
	}
}

func TestParseAnalyzeOptionsRequiresProgramAndEvidence(t *testing.T) {
	if _, err := parseAnalyzeOptions(nil); err == nil {
		t.Fatal("empty options accepted")
	}
	opts, err := parseAnalyzeOptions([]string{
		"-program", "vulbox/jlc", "-evidence", "ev-1",
		"-endpoint", "http://127.0.0.1:8080/v1", "-provider-model", "m",
	})
	if err != nil {
		t.Fatal(err)
	}
	if opts.MaxTokens != 2000 || opts.MaxEvidence != 48<<10 {
		t.Fatalf("defaults = %+v", opts)
	}
}

func TestBuildAnalyzePromptIncludesScopeAndEvidence(t *testing.T) {
	prompt, system := buildAnalyzePrompt(analyzeProgram(), "EVIDENCE ref=abc content")
	for _, want := range []string{"vulbox/jlc", "jlc.com", "www.jlc.com", "EVIDENCE ref=abc"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q: %s", want, prompt)
		}
	}
	for _, want := range []string{"read-only", "hypothesis", "NOT", "asset_id"} {
		if !strings.Contains(system, want) && !strings.Contains(prompt, want) {
			t.Fatalf("prompt/system missing %q", want)
		}
	}
}

func TestParseCandidateAnalysisMarksKnownAssets(t *testing.T) {
	content := "```json\n{\"candidates\":[{\"title\":\"t\",\"asset_id\":\"jlc-asset-1\",\"evidence_ref\":\"abc\",\"hypothesis\":\"jlc.com issue\",\"why_suspicious\":\"w\",\"severity_guess\":\"low\",\"confidence\":2}]}\n```"
	candidates, rejected, err := parseCandidateAnalysis(content, analyzeProgram())
	if err != nil {
		t.Fatal(err)
	}
	if len(rejected) != 0 || len(candidates) != 1 || !candidates[0].AssetKnown || candidates[0].Confidence != 1 {
		t.Fatalf("candidates = %+v rejected=%+v", candidates, rejected)
	}
}

func TestParseCandidateAnalysisRejectsOutOfScopeHost(t *testing.T) {
	content := `{"candidates":[{"title":"telemetry","asset_id":"jlc-asset-www","hypothesis":"datasink.jlc.com accepts writes","why_suspicious":"no auth","confidence":0.3}]}`
	candidates, rejected, err := parseCandidateAnalysis(content, analyzeProgram())
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 0 || len(rejected) != 1 || !strings.Contains(rejected[0].Reason, "no in-scope host") {
		t.Fatalf("candidates=%+v rejected=%+v", candidates, rejected)
	}
}

func TestParseCandidateAnalysisRejectsAssetMismatch(t *testing.T) {
	content := `{"candidates":[{"title":"mobile redirect","asset_id":"jlc-asset-www","hypothesis":"m.jlc.com redirect","why_suspicious":"cookie","confidence":0.3}]}`
	candidates, rejected, err := parseCandidateAnalysis(content, analyzeProgram())
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 0 || len(rejected) != 1 || !strings.Contains(rejected[0].Reason, "asset_id") {
		t.Fatalf("candidates=%+v rejected=%+v", candidates, rejected)
	}
}

func TestParseCandidateAnalysisAcceptsMatchingAsset(t *testing.T) {
	content := `{"candidates":[{"title":"mobile redirect","asset_id":"jlc-asset-m","hypothesis":"m.jlc.com redirect logic","why_suspicious":"cookie","confidence":0.1}]}`
	candidates, rejected, err := parseCandidateAnalysis(content, analyzeProgram())
	if err != nil {
		t.Fatal(err)
	}
	if len(rejected) != 0 || len(candidates) != 1 || candidates[0].SeverityGuess != "info" {
		t.Fatalf("candidates=%+v rejected=%+v", candidates, rejected)
	}
}

func TestParseCandidateAnalysisRejectsNonJSON(t *testing.T) {
	if _, _, err := parseCandidateAnalysis("no json here", analyzeProgram()); err == nil {
		t.Fatal("non-JSON accepted")
	}
}

func TestMentionedHostsCoversGenericTLDsAndIPs(t *testing.T) {
	c := candidateAnalysis{
		Title:      "hosts",
		Hypothesis: "api.example.ai and foo.example.dev and a.com.hk and 10.0.0.5 and jquery.min.js",
	}
	hosts := mentionedHosts(c)
	want := map[string]bool{"api.example.ai": false, "foo.example.dev": false, "a.com.hk": false, "10.0.0.5": false}
	for _, h := range hosts {
		if _, ok := want[h]; ok {
			want[h] = true
		}
		if h == "jquery.min.js" || h == "min.js" {
			t.Fatalf("static asset matched as host: %v", hosts)
		}
	}
	for h, ok := range want {
		if !ok {
			t.Fatalf("missing host %s in %v", h, hosts)
		}
	}
}

func TestParseCandidateAnalysisKeepsInScopeCandidateWithThirdPartyHosts(t *testing.T) {
	content := `{"candidates":[{"title":"CSP","asset_id":"jlc-asset-www","hypothesis":"www.jlc.com CSP allows unsafe-inline and loads o.alicdn.com","why_suspicious":"weak script policy","confidence":0.4}]}`
	candidates, rejected, err := parseCandidateAnalysis(content, analyzeProgram())
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || len(rejected) != 0 {
		t.Fatalf("candidates=%+v rejected=%+v", candidates, rejected)
	}
}
