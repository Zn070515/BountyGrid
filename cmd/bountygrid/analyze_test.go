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
	content := "```json\n{\"candidates\":[{\"title\":\"t\",\"asset_id\":\"jlc-asset-1\",\"evidence_ref\":\"abc\",\"hypothesis\":\"h\",\"why_suspicious\":\"w\",\"severity_guess\":\"low\",\"confidence\":2}]}\n```"
	candidates, err := parseCandidateAnalysis(content, analyzeProgram())
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || !candidates[0].AssetKnown || candidates[0].Confidence != 1 {
		t.Fatalf("candidates = %+v", candidates)
	}
	unknown := "{\"candidates\":[{\"title\":\"t\",\"asset_id\":\"elsewhere\"}]}"
	candidates, err = parseCandidateAnalysis(unknown, analyzeProgram())
	if err != nil {
		t.Fatal(err)
	}
	if candidates[0].AssetKnown {
		t.Fatal("unknown asset marked known")
	}
}

func TestParseCandidateAnalysisRejectsNonJSON(t *testing.T) {
	if _, err := parseCandidateAnalysis("no json here", analyzeProgram()); err == nil {
		t.Fatal("non-JSON accepted")
	}
}
