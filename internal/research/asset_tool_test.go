package research

import (
	"context"
	"strings"
	"testing"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/harness"
)

func scopedProgram() domain.Program {
	return domain.Program{
		ID: "vulbox/444", Platform: domain.PlatformVulbox,
		Scope: domain.Scope{
			Visibility: domain.ScopePublic, Access: domain.ScopeAccessGranted,
			ContentsKnown: true,
			Include: []domain.Asset{
				{ID: "a1", ProgramID: "vulbox/444", Value: "www.example.com", InScope: true},
				{ID: "a2", ProgramID: "vulbox/444", Value: "api.example.com", InScope: true},
			},
			Exclude:  []domain.Asset{{ID: "a3", ProgramID: "vulbox/444", Value: "x.example.com"}},
			Evidence: []domain.EvidenceID{"ev-scope"},
		},
	}
}

func TestProgramAssetToolListsRealScope(t *testing.T) {
	tool, err := NewProgramAssetTool(scopedProgram(), 10)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), harness.ToolContext{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"program=vulbox/444", "count=2", "a1 value=www.example.com", "a2 value=api.example.com"} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("output missing %q: %s", want, res.Output)
		}
	}
	if len(res.Evidence) != 1 || res.Evidence[0] != "ev-scope" {
		t.Fatalf("evidence = %v", res.Evidence)
	}
}

func TestProgramAssetToolCapsOutput(t *testing.T) {
	program := scopedProgram()
	tool, err := NewProgramAssetTool(program, 1)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := tool.Execute(context.Background(), harness.ToolContext{})
	if !strings.Contains(res.Output, "truncated=1") {
		t.Fatalf("output = %s", res.Output)
	}
}

func TestProgramAssetToolRequiresGrantedKnownScope(t *testing.T) {
	program := scopedProgram()
	program.Scope.Access = domain.ScopeAccessNotGranted
	if _, err := NewProgramAssetTool(program, 10); err == nil {
		t.Fatal("scope without access was accepted")
	}
	program = scopedProgram()
	program.Scope.ContentsKnown = false
	if _, err := NewProgramAssetTool(program, 10); err == nil {
		t.Fatal("scope without known contents was accepted")
	}
}

func TestProgramAssetToolRequiresAssets(t *testing.T) {
	program := scopedProgram()
	program.Scope.Include = nil
	if _, err := NewProgramAssetTool(program, 10); err == nil {
		t.Fatal("empty scope was accepted")
	}
}
