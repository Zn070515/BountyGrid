package reliability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
)

func storedSession(t *testing.T) *ResearchSession {
	t.Helper()
	// The generated ID contains "/" ("sess/..."), which used to be rejected by
	// the file store. Keep the default so the round-trip test covers it.
	s := NewResearchSession("sess/round-trip", "task-store", testNow)
	s.ProgramID = "prog-store"
	s.Objective = "confirm the scope listing"
	s.Budget = Budget{MaxSteps: 5, StepsUsed: 1, MaxToolCalls: 4, ToolCallsUsed: 1, MaxTokens: 1000, TokensUsed: 25}

	if err := s.AddObservation(NewObservation("web_fetch", []byte(`{"url":"/scope"}`), "resp-hash",
		"scope listing returned three hosts", []domain.EvidenceID{"ev-1"}, testNow)); err != nil {
		t.Fatal(err)
	}
	fact := mustFact(t, "fact-store", LevelClaim, []domain.EvidenceID{"ev-1"})
	fact.ProgramID = "prog-store"
	if err := s.AddFact(fact); err != nil {
		t.Fatal(err)
	}
	if err := s.AddHypothesis(Hypothesis{
		ID: "hyp-store", Statement: "the export endpoint is in scope",
		Evidence: []domain.EvidenceID{"ev-1"}, Confidence: 0.6,
		Status: HypothesisOpen, CreatedAt: testNow, UpdatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAttempt(Attempt{
		Step: 1, ToolName: "web_fetch", Action: domain.ActionReadScope,
		ArgsHash: "sha256:args", ObservationID: "obs-store",
		StartedAt: testNow, FinishedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddUnknown(Unknown{ID: "unknown-store", Question: "is the export route authorized?"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddCandidateFinding(CandidateFinding{
		ID: "candidate-store", TaskID: "task-store", ProgramID: "prog-store",
		Title: "IDOR on export", VulnType: "IDOR", Confidence: 0.5, CreatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFileSessionStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := storedSession(t)
	if err := store.Save(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(t.Context(), want.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, want)
	}
	ids, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []string{want.ID}) {
		t.Fatalf("list = %v, want [%s]", ids, want.ID)
	}
}

// The envelope carries the authoritative revision, but the embedded session is
// also marshaled. They must agree: a consumer that decodes the envelope and
// uses env.Session directly otherwise sees the pre-save revision and its next
// Save is rejected with a false conflict.
func TestFileSessionStorePersistsOneRevision(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("sess/revision", "task-revision", testNow)
	if err := store.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	path, err := store.path(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var env sessionEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env.Revision != 1 || env.Session.Revision != env.Revision {
		t.Fatalf("envelope revision=%d session revision=%d, want both 1", env.Revision, env.Session.Revision)
	}
}

// Save must tolerate a nil context the same way Load/List do (contextErr treats
// nil as "no cancellation"). Dereferencing it in withLock used to panic.
func TestFileSessionStoreSaveWithNilContext(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("sess/nil-context", "task-nil-context", testNow)
	if err := store.Save(nil, s); err != nil {
		t.Fatalf("save with nil context: %v", err)
	}
}

// TestFileSessionStoreDoesNotBreakLiveLock proves stale-lock recovery is based
// on an OS lock, not mtime. A writer holding the lock keeps it even when the
// file's mtime is old; another Save must wait instead of deleting the live lock
// and entering the revision CAS concurrently.
func TestFileSessionStoreDoesNotBreakLiveLock(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("sess/live-lock", "task-live-lock", testNow)
	path, err := store.path(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := path + sessionLockSuffix
	if err := os.WriteFile(lockPath, []byte("live writer"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	holder, err := os.OpenFile(lockPath, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close() }()
	locked, err := tryLockFile(holder)
	if err != nil || !locked {
		t.Fatalf("test could not take the lock: locked=%v err=%v", locked, err)
	}
	defer func() { _ = unlockFile(holder) }()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err = store.Save(ctx, s)
	if err == nil {
		t.Fatal("Save broke a live lock and overwrote the session")
	}
	if !strings.Contains(err.Error(), "wait for session lock") {
		t.Fatalf("err = %v, want a wait-for-lock error", err)
	}
}

func TestFileSessionStoreListSortsAndIgnoresForeignFiles(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sess/b", "sess/a"} {
		s := NewResearchSession(id, "task-list", testNow)
		if err := store.Save(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"notes.txt":           "not a session",
		".session-x.tmp":      "temp",
		"session-!!!.json":    "bad base64",
		"session-.json":       "empty id",
		"session-QUJD.json":   `{"version":1}`, // decodes to "ABC" but is not listed as ours
		"unrelated-session-x": "other",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// session-QUJD.json decodes to a valid id, so List reports it; the point is
	// that foreign/un-decodable files are skipped and the order is sorted.
	want := []string{"ABC", "sess/a", "sess/b"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("list = %v, want %v", ids, want)
	}
}

func TestFileSessionStoreRejectsInvalidIDs(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("valid", "task-invalid", testNow)
	for _, id := range []string{"", " padded", strings.Repeat("a", maxSessionIDBytes+1), "a\x00b"} {
		s.ID = id
		if err := store.Save(t.Context(), s); err == nil {
			t.Fatalf("id %q was accepted", id)
		}
	}
}

func TestFileSessionStoreLoadErrors(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: want ErrNotFound, got %v", err)
	}

	s := NewResearchSession("sess-corrupt", "task-load", testNow)
	path, err := store.path(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(t.Context(), s.ID); err == nil {
		t.Fatal("corrupt file was accepted")
	}

	writeEnvelope := func(version int, id string) {
		raw, err := json.Marshal(sessionEnvelope{Version: version, SavedAt: testNow, Session: *s})
		if err != nil {
			t.Fatal(err)
		}
		if id != "" {
			var probe map[string]any
			if err := json.Unmarshal(raw, &probe); err != nil {
				t.Fatal(err)
			}
			probe["session"].(map[string]any)["ID"] = id
			raw, err = json.Marshal(probe)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeEnvelope(sessionSchemaVersion+1, "")
	if _, err := store.Load(t.Context(), s.ID); err == nil {
		t.Fatal("unsupported version was accepted")
	}
	writeEnvelope(sessionSchemaVersion, "sess-other")
	if _, err := store.Load(t.Context(), s.ID); err == nil {
		t.Fatal("id mismatch was accepted")
	}
}

func TestFileSessionStoreRejectsInvalidSession(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(t.Context(), nil); err == nil {
		t.Fatal("nil session was saved")
	}
	s := NewResearchSession("sess-invalid", "task-invalid", testNow)
	s.State = "UNKNOWN"
	if err := store.Save(t.Context(), s); err == nil {
		t.Fatal("invalid session state was saved")
	}
}

func TestFileSessionStoreHonorsContext(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := NewResearchSession("sess-ctx", "task-ctx", testNow)
	if err := store.Save(ctx, s); !errors.Is(err, context.Canceled) {
		t.Fatalf("save: want context.Canceled, got %v", err)
	}
	if _, err := store.Load(ctx, s.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("load: want context.Canceled, got %v", err)
	}
	if _, err := store.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("list: want context.Canceled, got %v", err)
	}
}

func TestFileSessionStoreOverwritesAtomically(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("sess/atomic", "task-atomic", testNow)
	if err := store.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if s.Revision != 1 {
		t.Fatalf("revision after first save = %d, want 1", s.Revision)
	}
	s.Objective = "second version"
	s.UpdatedAt = testNow.Add(time.Minute)
	if err := store.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if s.Revision != 2 {
		t.Fatalf("revision after second save = %d, want 2", s.Revision)
	}
	got, err := store.Load(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Objective != "second version" || got.Revision != 2 {
		t.Fatalf("reloaded objective/revision = %q/%d", got.Objective, got.Revision)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		// The lock file is a stable coordination inode; deleting it after use
		// would let two processes lock different inodes at the same path. Temp
		// files, however, must never survive a save.
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover temp file %s", entry.Name())
		}
	}
}

func TestFileSessionStoreRejectsStaleRevision(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("sess/cas", "task-cas", testNow)
	if err := store.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	first, err := store.Load(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Load(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 || second.Revision != 1 {
		t.Fatalf("loaded revisions = %d/%d, want 1/1", first.Revision, second.Revision)
	}

	first.Objective = "first writer"
	first.UpdatedAt = testNow.Add(time.Minute)
	if err := store.Save(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	second.Objective = "stale writer"
	second.UpdatedAt = testNow.Add(2 * time.Minute)
	if err := store.Save(t.Context(), second); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("stale save err = %v, want ErrSessionConflict", err)
	}
	got, err := store.Load(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Objective != "first writer" || got.Revision != 2 {
		t.Fatalf("winner = %q rev=%d, want first writer/2", got.Objective, got.Revision)
	}
}

func TestFileSessionStoreConcurrentSavesHaveOneWinner(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("sess/concurrent", "task-concurrent", testNow)
	if err := store.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	const writers = 8
	copies := make([]*ResearchSession, writers)
	for i := range copies {
		copies[i], err = store.Load(t.Context(), s.ID)
		if err != nil {
			t.Fatal(err)
		}
		copies[i].Objective = fmt.Sprintf("writer-%d", i)
		copies[i].UpdatedAt = testNow.Add(time.Duration(i+1) * time.Minute)
	}
	results := make(chan error, writers)
	for _, copySession := range copies {
		go func(session *ResearchSession) {
			results <- store.Save(context.Background(), session)
		}(copySession)
	}
	successes, conflicts := 0, 0
	for i := 0; i < writers; i++ {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, ErrSessionConflict):
			conflicts++
		default:
			t.Fatalf("unexpected save error: %v", err)
		}
	}
	if successes != 1 || conflicts != writers-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/%d", successes, conflicts, writers-1)
	}
	got, err := store.Load(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 2 {
		t.Fatalf("final revision = %d, want 2", got.Revision)
	}
}

type failingSessionStore struct{ err error }

func (f failingSessionStore) Save(context.Context, *ResearchSession) error { return f.err }

func (f failingSessionStore) Claim(context.Context, string) (SessionLease, error) {
	return noopLease{}, nil
}

func TestFileSessionStoreClaimIsExclusive(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Claim(context.Background(), "sess-claim")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(context.Background(), "sess-claim"); !errors.Is(err, ErrSessionInUse) {
		t.Fatalf("second claim err = %v, want ErrSessionInUse", err)
	}
	first.Release()
	first.Release() // idempotent
	second, err := store.Claim(context.Background(), "sess-claim")
	if err != nil {
		t.Fatalf("claim after release: %v", err)
	}
	second.Release()
}

func TestLoopRunRequiresExclusiveSessionLease(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session := loopSession(t)
	held, err := store.Claim(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	loop, err := NewLoop(LoopConfig{
		Proposer: &fakeProposer{fn: func(ProposeInput) ([]ActionProposal, error) {
			return []ActionProposal{testProposal(domain.ActionViewRules, 0.9)}, nil
		}},
		Executor:      &fakeExecutor{},
		Authorization: loopAuthorization(),
		MaxSteps:      1,
		Store:         store,
		Now:           fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loop.Run(context.Background(), session); !errors.Is(err, ErrSessionInUse) {
		t.Fatalf("run without the lease err = %v, want ErrSessionInUse", err)
	}
	held.Release()
	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("run after release: %v", err)
	}
}
func (f failingSessionStore) Load(context.Context, string) (*ResearchSession, error) {
	return nil, f.err
}
func (f failingSessionStore) List(context.Context) ([]string, error) { return nil, f.err }

func TestLoopCheckpointsAndPersistsSession(t *testing.T) {
	store, err := NewFileSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proposer := &fakeProposer{fn: func(ProposeInput) ([]ActionProposal, error) {
		return []ActionProposal{testProposal(domain.ActionViewRules, 0.9)}, nil
	}}
	executor := &fakeExecutor{fn: func(ActionProposal) (ExecutionResult, error) {
		return ExecutionResult{Evidence: []domain.EvidenceID{"ev-loop"}}, nil
	}}
	loop, err := NewLoop(LoopConfig{
		Proposer: proposer, Executor: executor, Authorization: loopAuthorization(),
		MaxSteps: 2, Store: store, Now: fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := NewResearchSession("sess/persist", "task-persist", testNow)
	s.ProgramID = "prog-loop"
	s.Budget = Budget{MaxSteps: 10, MaxToolCalls: 10, MaxTokens: 100000}
	if _, err := loop.Run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Attempts) != 2 || len(got.RecentObservations) != 2 {
		t.Fatalf("attempts=%d observations=%d, want 2 each", len(got.Attempts), len(got.RecentObservations))
	}
	if got.Budget.StepsUsed != 2 || got.Budget.ToolCallsUsed != 2 {
		t.Fatalf("budget = %+v", got.Budget)
	}
}

func TestLoopAbortsWhenCheckpointFails(t *testing.T) {
	boom := errors.New("disk full")
	proposer := &fakeProposer{fn: func(ProposeInput) ([]ActionProposal, error) {
		return []ActionProposal{testProposal(domain.ActionViewRules, 0.9)}, nil
	}}
	loop, err := NewLoop(LoopConfig{
		Proposer: proposer, Executor: &fakeExecutor{}, Authorization: loopAuthorization(),
		MaxSteps: 1, Store: failingSessionStore{err: boom}, Now: fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = loop.Run(t.Context(), loopSession(t))
	if !errors.Is(err, boom) {
		t.Fatalf("want checkpoint error, got %v", err)
	}
}

func TestResumeReopensOnlyStalledOrParked(t *testing.T) {
	s := loopSession(t)
	s.State = StateStalled
	if err := s.Resume(testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if s.State != StateRunning {
		t.Fatalf("state = %s", s.State)
	}
	if err := s.Resume(testNow.Add(2 * time.Minute)); !errors.Is(err, ErrInvalidResume) {
		t.Fatalf("running session resumed: %v", err)
	}
	s.State = StateCompleted
	if err := s.Resume(testNow); !errors.Is(err, ErrInvalidResume) {
		t.Fatalf("completed session resumed: %v", err)
	}
	var nilSession *ResearchSession
	if err := nilSession.Resume(testNow); err == nil {
		t.Fatal("nil session resumed")
	}
}
