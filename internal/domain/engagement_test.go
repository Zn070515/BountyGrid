package domain

import (
	"errors"
	"testing"
	"time"
)

func validEngagement() EngagementAuthorization {
	return EngagementAuthorization{
		ID: "eng/jlc/1", Operator: "operator", AccountID: "vulbox/account",
		ProgramID: "vulbox/jlc", AssetIDs: []AssetID{"a1", "a2"},
		AllowedActions: []Action{ActionPassiveAnalysis, ActionActiveHTTP},
		AllowedMethods: []string{"GET", "POST"},
		MaxRequests:    10, MaxRPS: 0.5, MaxBodyBytes: 1024,
		ExpiresAt: time.Now().Add(time.Hour),
	}
}

func TestEngagementValidationAndAllows(t *testing.T) {
	e := validEngagement()
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	asset := AssetID("a1")
	if err := e.Allows(ActionActiveHTTP, "post", &asset, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.Allows(ActionActiveHTTP, "DELETE", &asset, time.Now()); !errors.Is(err, ErrEngagementScope) {
		t.Fatalf("DELETE err = %v", err)
	}
	other := AssetID("a3")
	if err := e.Allows(ActionActiveHTTP, "GET", &other, time.Now()); !errors.Is(err, ErrEngagementScope) {
		t.Fatalf("other asset err = %v", err)
	}
	if err := e.Allows(ActionReportSubmit, "POST", &asset, time.Now()); !errors.Is(err, ErrEngagementScope) {
		t.Fatalf("REPORT_SUBMIT err = %v", err)
	}
	if err := e.Allows(ActionActiveHTTP, "GET", &asset, time.Now().Add(2*time.Hour)); !errors.Is(err, ErrEngagementExpired) {
		t.Fatalf("expired err = %v", err)
	}
}

func TestEngagementRejectsHumanOnlyAndBadLimits(t *testing.T) {
	for _, mutate := range []func(*EngagementAuthorization){
		func(e *EngagementAuthorization) { e.AllowedActions = []Action{ActionReportSubmit} },
		func(e *EngagementAuthorization) { e.AllowedMethods = []string{"DELETE"} },
		func(e *EngagementAuthorization) { e.AssetIDs = nil },
		func(e *EngagementAuthorization) { e.MaxRequests = 5000 },
		func(e *EngagementAuthorization) { e.MaxRPS = 2 },
		func(e *EngagementAuthorization) { e.MaxBodyBytes = 1 << 20 },
	} {
		e := validEngagement()
		mutate(&e)
		if err := e.Validate(); err == nil {
			t.Fatalf("invalid engagement accepted: %+v", e)
		}
	}
}

func TestEngagementHashChangesWithContent(t *testing.T) {
	e := validEngagement()
	before, err := e.Hash()
	if err != nil {
		t.Fatal(err)
	}
	e.AssetIDs = append(e.AssetIDs, "a3")
	after, _ := e.Hash()
	if before == after {
		t.Fatal("hash did not change")
	}
}
