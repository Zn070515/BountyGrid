package research

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/harness"
)

type fakeEvidenceLookup struct {
	evidence map[domain.EvidenceID]domain.Evidence
}

func (f fakeEvidenceLookup) GetEvidence(_ context.Context, id domain.EvidenceID) (domain.Evidence, error) {
	ev, ok := f.evidence[id]
	if !ok {
		return domain.Evidence{}, domain.ErrNotFound
	}
	return ev, nil
}

func newEvidenceTool(t *testing.T, root string) *EvidenceTool {
	t.Helper()
	lookup := fakeEvidenceLookup{evidence: map[domain.EvidenceID]domain.Evidence{
		"ev-1": {ID: "ev-1", Platform: domain.PlatformButian, SourceType: domain.SourceProgram,
			URL: "https://example.invalid/p/1", PageTitle: "P1", CapturedAt: testNow,
			RawRef: filepath.Join(root, "ev-1.json")},
		"ev-2": {ID: "ev-2", Platform: domain.PlatformButian, SourceType: domain.SourceProgram,
			URL: "https://example.invalid/p/2", PageTitle: "P2", CapturedAt: testNow,
			RawRef: filepath.Join(root, "missing.json")},
	}}
	tool, err := NewEvidenceTool(EvidenceToolConfig{
		Name: "read_scope", Action: domain.ActionReadScope,
		Allowed: []domain.EvidenceID{"ev-1", "ev-2"},
		Lookup:  lookup, RawRoot: root, MaxBytes: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestEvidenceToolReadsAllowedEvidence(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ev-1.json"), []byte(`{"scope":"api.example.invalid"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := newEvidenceTool(t, root)
	params, _ := json.Marshal(map[string]string{})
	res, err := tool.Execute(context.Background(), harness.ToolContext{
		Request: domain.ActionRequest{Parameters: params},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Evidence) != 1 || res.Evidence[0] != "ev-1" {
		t.Fatalf("evidence = %v", res.Evidence)
	}
	for _, want := range []string{"evidence_ref=", "page_title=P1", "api.example.invalid"} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("output missing %q: %s", want, res.Output)
		}
	}
	if strings.Contains(res.Output, "evidence=ev-1") {
		t.Fatalf("raw evidence ID leaked into the redacted observation output: %s", res.Output)
	}
}

func TestEvidenceToolRejectsDisallowedID(t *testing.T) {
	root := t.TempDir()
	tool := newEvidenceTool(t, root)
	params, _ := json.Marshal(map[string]string{"evidence_id": "ev-other"})
	if _, err := tool.Execute(context.Background(), harness.ToolContext{
		Request: domain.ActionRequest{Parameters: params},
	}); err == nil {
		t.Fatal("disallowed evidence accepted")
	}
}

func TestEvidenceToolRejectsPathOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := fakeEvidenceLookup{evidence: map[domain.EvidenceID]domain.Evidence{
		"ev-1": {ID: "ev-1", RawRef: outside},
	}}
	tool, err := NewEvidenceTool(EvidenceToolConfig{
		Name: "read_scope", Action: domain.ActionReadScope,
		Allowed: []domain.EvidenceID{"ev-1"}, Lookup: lookup, RawRoot: root,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), harness.ToolContext{
		Request: domain.ActionRequest{Parameters: json.RawMessage(`{}`)},
	}); err == nil {
		t.Fatal("path outside raw root accepted")
	}
}

func TestEvidenceToolMissingRawFailsClosed(t *testing.T) {
	root := t.TempDir()
	tool := newEvidenceTool(t, root)
	params, _ := json.Marshal(map[string]string{"evidence_id": "ev-2"})
	if _, err := tool.Execute(context.Background(), harness.ToolContext{
		Request: domain.ActionRequest{Parameters: params},
	}); err == nil {
		t.Fatal("missing raw evidence accepted")
	}
}

func TestNewEvidenceToolRequiresAllowlist(t *testing.T) {
	if _, err := NewEvidenceTool(EvidenceToolConfig{
		Name: "read_scope", Action: domain.ActionReadScope,
		Lookup: fakeEvidenceLookup{}, RawRoot: t.TempDir(),
	}); err == nil {
		t.Fatal("empty allowlist accepted")
	}
}
