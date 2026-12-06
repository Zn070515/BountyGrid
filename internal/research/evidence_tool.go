package research

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/harness"
	"github.com/Zn070515/BountyGrid/internal/redact"
)

// EvidenceLookup resolves a stored Evidence row. The PostgreSQL Repo satisfies
// it.
type EvidenceLookup interface {
	GetEvidence(ctx context.Context, id domain.EvidenceID) (domain.Evidence, error)
}

// EvidenceToolConfig configures a real read-only evidence tool. Evidence is
// captured outside the harness by the read-only Reader (sidecar); this tool
// only reads already-redacted Evidence, so the browser client never reaches
// the model or the harness.
type EvidenceToolConfig struct {
	Name     string
	Action   domain.Action
	Allowed  []domain.EvidenceID
	Lookup   EvidenceLookup
	RawRoot  string
	MaxBytes int64
}

type EvidenceTool struct {
	name     string
	action   domain.Action
	allowed  map[domain.EvidenceID]struct{}
	order    []domain.EvidenceID
	lookup   EvidenceLookup
	rawRoot  string
	maxBytes int64
}

var _ harness.Tool = (*EvidenceTool)(nil)

func NewEvidenceTool(cfg EvidenceToolConfig) (*EvidenceTool, error) {
	if strings.TrimSpace(cfg.Name) == "" || !cfg.Action.Valid() {
		return nil, fmt.Errorf("research: evidence tool requires a name and valid action")
	}
	if cfg.Lookup == nil {
		return nil, fmt.Errorf("research: evidence tool requires a lookup")
	}
	if strings.TrimSpace(cfg.RawRoot) == "" {
		return nil, fmt.Errorf("research: evidence tool requires a raw evidence root")
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 8 << 10
	}
	allowed := make(map[domain.EvidenceID]struct{}, len(cfg.Allowed))
	order := make([]domain.EvidenceID, 0, len(cfg.Allowed))
	for _, id := range cfg.Allowed {
		if _, ok := allowed[id]; ok || strings.TrimSpace(string(id)) == "" {
			continue
		}
		allowed[id] = struct{}{}
		order = append(order, id)
	}
	if len(order) == 0 {
		return nil, fmt.Errorf("research: evidence tool has no allowed evidence IDs")
	}
	root, err := filepath.Abs(cfg.RawRoot)
	if err != nil {
		return nil, fmt.Errorf("research: resolve raw evidence root: %w", err)
	}
	return &EvidenceTool{
		name: cfg.Name, action: cfg.Action, allowed: allowed, order: order,
		lookup: cfg.Lookup, rawRoot: root, maxBytes: cfg.MaxBytes,
	}, nil
}

func (t *EvidenceTool) Spec() harness.ToolSpec {
	return harness.ToolSpec{
		Name: t.name, RequiredAction: t.action,
		Description: "read an already-captured, redacted evidence record",
	}
}

func (t *EvidenceTool) Cost() domain.Money { return domain.Money{} }

func (t *EvidenceTool) Execute(ctx context.Context, tc harness.ToolContext) (harness.ToolResult, error) {
	var params struct {
		EvidenceID domain.EvidenceID `json:"evidence_id"`
	}
	if len(tc.Request.Parameters) > 0 {
		if err := json.Unmarshal(tc.Request.Parameters, &params); err != nil {
			return harness.ToolResult{}, fmt.Errorf("research: evidence parameters: %w", err)
		}
	}
	id := params.EvidenceID
	if id == "" {
		id = t.order[0]
	}
	if _, ok := t.allowed[id]; !ok {
		return harness.ToolResult{}, fmt.Errorf("research: evidence %s is not in the program allowlist", id)
	}
	ev, err := t.lookup.GetEvidence(ctx, id)
	if err != nil {
		return harness.ToolResult{}, fmt.Errorf("research: load evidence %s: %w", id, err)
	}
	content, err := t.readRaw(ev.RawRef)
	if err != nil {
		return harness.ToolResult{}, err
	}
	redacted, _ := redact.Redact(content)
	if int64(len(redacted)) > t.maxBytes {
		redacted = redacted[:t.maxBytes]
	}
	// The observation layer redacts the whole tool output. Evidence IDs from the
	// adapters contain a 19-digit UnixNano suffix, which the bank-card pattern
	// would replace. Emit a short content-addressed reference instead; the raw
	// ID still travels in ToolResult.Evidence.
	sum := sha256.Sum256([]byte(ev.ID))
	ref := hex.EncodeToString(sum[:])[:12]
	out := fmt.Sprintf("evidence_ref=%s\nplatform=%s\nsource_type=%s\nurl=%s\npage_title=%s\ncaptured_at=%s\ncontent:\n%s",
		ref, ev.Platform, ev.SourceType, ev.URL, ev.PageTitle,
		ev.CapturedAt.UTC().Format("2006-01-02T15:04:05Z"), redacted)
	return harness.ToolResult{Output: out, Evidence: []domain.EvidenceID{ev.ID}}, nil
}

func (t *EvidenceTool) readRaw(rawRef string) (string, error) {
	if strings.TrimSpace(rawRef) == "" {
		return "", fmt.Errorf("research: evidence has no raw reference")
	}
	path := rawRef
	if !filepath.IsAbs(path) {
		path = filepath.Join(".", path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("research: resolve raw evidence: %w", err)
	}
	rel, err := filepath.Rel(t.rawRoot, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("research: raw evidence is outside the configured root")
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", fmt.Errorf("research: read raw evidence: %w", err)
	}
	if int64(len(data)) > t.maxBytes {
		data = data[:t.maxBytes]
	}
	return string(data), nil
}
