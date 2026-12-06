package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/evidence"
	"github.com/Zn070515/BountyGrid/internal/store/postgres"
)

func loadEngagement(path string) (*domain.EngagementAuthorization, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("research: read engagement: %w", err)
	}
	var e domain.EngagementAuthorization
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, fmt.Errorf("research: decode engagement: %w", err)
	}
	if err := e.Validate(); err != nil {
		return nil, err
	}
	return &e, nil
}

// httpEvidenceRecorder persists one redacted request/response pair for the
// active-testing tool. It never stores cookies or authorization headers.
type httpEvidenceRecorder struct {
	repo     *postgres.Repo
	platform domain.Platform
	rawDir   string
	now      func() time.Time
}

func (r *httpEvidenceRecorder) Record(ctx context.Context, ev domain.Evidence, requestBody []byte, responseHeaders http.Header, responseBody []byte, status int) (domain.EvidenceID, error) {
	at := time.Now().UTC()
	if r.now != nil {
		at = r.now().UTC()
	}
	ev.ID = domain.EvidenceID(fmt.Sprintf("http/%s/%s/%d", r.platform, at.Format("20060102"), at.UnixNano()))
	ev.CapturedAt = at
	ev.RawRef = filepath.Join(r.rawDir, safeEvidenceName(string(ev.ID))+".json")
	var headerLines []string
	for name, values := range responseHeaders {
		headerLines = append(headerLines, name+": "+strings.Join(values, ", "))
	}
	sort.Strings(headerLines)
	payload := fmt.Sprintf("method_url=%s\nstatus=%d\n\nresponse_headers:\n%s\n\nrequest_body:\n%s\n\nresponse_body:\n%s",
		ev.URL, status, strings.Join(headerLines, "\n"), string(requestBody), string(responseBody))
	prepared, redacted, _, err := evidence.Prepare(ev, payload)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(ev.RawRef), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(ev.RawRef, []byte(redacted), 0o600); err != nil {
		return "", err
	}
	if err := r.repo.PutEvidence(ctx, prepared); err != nil {
		return "", err
	}
	return prepared.ID, nil
}

func safeEvidenceName(s string) string {
	repl := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "?", "_", "&", "_", "=", "_")
	return repl.Replace(s)
}
