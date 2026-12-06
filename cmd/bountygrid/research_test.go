package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/reliability"
)

func TestParseResearchOptionsRequiresAuthz(t *testing.T) {
	if _, err := parseResearchOptions(nil); err == nil {
		t.Fatal("options without -authz accepted")
	}
}

func TestParseResearchOptionsRequiresNewSessionIdentity(t *testing.T) {
	base := []string{
		"-authz", "authz.json", "-endpoint", "http://127.0.0.1:8080/v1",
		"-provider-model", "m",
	}
	if _, err := parseResearchOptions(append(base, "-task", "t1")); err == nil {
		t.Fatal("new session without -program accepted")
	}
	opts, err := parseResearchOptions(append(base, "-task", "t1", "-program", "p1"))
	if err != nil {
		t.Fatal(err)
	}
	if opts.MaxSteps != 5 || opts.SessionTokens != 200000 || opts.ModelMaxTokens != 1024 {
		t.Fatalf("defaults = %+v", opts)
	}
}

func TestLoadResearchAuthz(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "authz.json")
	raw := `{"account_id":"acct-1","program_id":"prog-1","allowed_actions":["READ_SCOPE"],"expires_in_seconds":600}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	authz, err := loadResearchAuthz(path, "prog-1", now)
	if err != nil {
		t.Fatal(err)
	}
	if authz.AccountID != "acct-1" || authz.ProgramID != "prog-1" ||
		len(authz.AllowedActions) != 1 || authz.AllowedActions[0] != domain.ActionReadScope {
		t.Fatalf("authz = %+v", authz)
	}
	if !authz.ExpiresAt.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("expires = %s", authz.ExpiresAt)
	}
	if _, err := loadResearchAuthz(path, "other", now); err == nil {
		t.Fatal("program mismatch accepted")
	}
	expired := filepath.Join(dir, "expired.json")
	rawExpired := `{"account_id":"acct-1","program_id":"prog-1","allowed_actions":["READ_SCOPE"],"expires_at":"2026-12-06T11:00:00Z"}`
	if err := os.WriteFile(expired, []byte(rawExpired), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadResearchAuthz(expired, "", now); err == nil {
		t.Fatal("expired authz accepted")
	}
}

func TestLoadOrCreateResearchSession(t *testing.T) {
	dir := t.TempDir()
	store, err := reliability.NewFileSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	opts := researchOptions{
		TaskID: "task-1", ProgramID: "prog-1", Objective: "inspect scope",
		MaxSteps: 3, SessionTokens: 1000,
	}
	session, err := loadOrCreateResearchSession(store, opts, "prog-1", now)
	if err != nil {
		t.Fatal(err)
	}
	if session.ProgramID != "prog-1" || session.Objective != "inspect scope" ||
		session.Budget.MaxSteps != 3 || session.Budget.MaxTokens != 1000 ||
		len(session.KnownFacts) != 0 {
		t.Fatalf("session = %+v", session)
	}
	if err := store.Save(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadOrCreateResearchSession(store,
		researchOptions{SessionID: session.ID}, "prog-1", now)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ID != session.ID || loaded.Revision != session.Revision {
		t.Fatalf("loaded = %+v", loaded)
	}
	if _, err := loadOrCreateResearchSession(store,
		researchOptions{SessionID: session.ID}, "other", now); err == nil {
		t.Fatal("session program mismatch accepted")
	}
}

func TestStaticPromotionSourceFiresOnce(t *testing.T) {
	v := &domain.Verification{ID: "ver-1", Verdict: domain.VerdictVerified}
	source := &staticPromotionSource{verification: v}
	if _, ok, err := source.Verification(context.Background(), reliability.ActionProposal{}, reliability.ExecutionResult{}); err != nil || !ok {
		t.Fatalf("first call ok=%v err=%v", ok, err)
	}
	if _, ok, _ := source.Verification(context.Background(), reliability.ActionProposal{}, reliability.ExecutionResult{}); ok {
		t.Fatal("source fired twice")
	}
}

func TestEngagementHostsParsesURLFormAssets(t *testing.T) {
	program := domain.Program{
		ID: "vulbox/jlc",
		Scope: domain.Scope{Include: []domain.Asset{
			{ID: "jlc-robots", ProgramID: "vulbox/jlc", Value: "https://www.jlc.com/robots.txt", InScope: true},
		}},
	}
	engagement := &domain.EngagementAuthorization{AssetIDs: []domain.AssetID{"jlc-robots"}}
	hosts := engagementHosts(program, engagement)
	if len(hosts) != 1 || hosts[0] != "www.jlc.com" {
		t.Fatalf("hosts = %v, want [www.jlc.com]", hosts)
	}
}
