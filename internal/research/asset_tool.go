package research

import (
	"context"
	"fmt"
	"strings"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/harness"
)

// ProgramAssetTool exposes the program's authoritative in-scope assets to the
// planner. It performs no network request: it is a read-only view of the scope
// snapshot that sync already persisted.
type ProgramAssetTool struct {
	programID domain.ProgramID
	assets    []domain.Asset
	evidence  []domain.EvidenceID
	maxAssets int
}

var _ harness.Tool = (*ProgramAssetTool)(nil)

func NewProgramAssetTool(program domain.Program, maxAssets int) (*ProgramAssetTool, error) {
	if strings.TrimSpace(string(program.ID)) == "" {
		return nil, fmt.Errorf("research: program asset tool requires a program id")
	}
	if program.Scope.Access != domain.ScopeAccessGranted || !program.Scope.ContentsKnown {
		return nil, fmt.Errorf("research: program %s scope is not granted/known", program.ID)
	}
	assets := make([]domain.Asset, 0, len(program.Scope.Include))
	for _, asset := range program.Scope.Include {
		if asset.InScope && strings.TrimSpace(asset.Value) != "" {
			assets = append(assets, asset)
		}
	}
	if len(assets) == 0 {
		return nil, fmt.Errorf("research: program %s has no in-scope assets", program.ID)
	}
	if maxAssets <= 0 {
		maxAssets = 200
	}
	return &ProgramAssetTool{
		programID: program.ID, assets: assets,
		evidence:  append([]domain.EvidenceID(nil), program.Scope.Evidence...),
		maxAssets: maxAssets,
	}, nil
}

func (t *ProgramAssetTool) Spec() harness.ToolSpec {
	return harness.ToolSpec{
		Name: "list_assets", RequiredAction: domain.ActionReadScope,
		Description: "list the authoritative in-scope assets of this program",
	}
}

func (t *ProgramAssetTool) Cost() domain.Money { return domain.Money{} }

func (t *ProgramAssetTool) Execute(context.Context, harness.ToolContext) (harness.ToolResult, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "program=%s\ncount=%d\n", t.programID, len(t.assets))
	limit := len(t.assets)
	if limit > t.maxAssets {
		limit = t.maxAssets
	}
	for i := 0; i < limit; i++ {
		asset := t.assets[i]
		fmt.Fprintf(&b, "asset_id=%s value=%s\n", asset.ID, asset.Value)
	}
	if limit < len(t.assets) {
		fmt.Fprintf(&b, "truncated=%d\n", len(t.assets)-limit)
	}
	return harness.ToolResult{Output: b.String(), Evidence: t.evidence}, nil
}
