package research

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/gateway"
	"github.com/Zn070515/BountyGrid/internal/harness"
	"github.com/Zn070515/BountyGrid/internal/reliability"
)

var testNow = time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)

type testGate struct {
	decision   domain.ActionDecision
	evalErr    error
	authErr    error
	evaluated  int
	authorized int
	got        gateway.EvaluateInput
}

func (g *testGate) Evaluate(_ context.Context, in gateway.EvaluateInput) (domain.ActionDecision, error) {
	g.evaluated++
	g.got = in
	if g.evalErr != nil {
		return domain.ActionDecision{}, g.evalErr
	}
	d := g.decision
	d.Action = in.Request.Action
	d.RequestID = in.Request.ID
	d.ProgramID = in.Request.ProgramID
	return d, nil
}

func (g *testGate) AuthorizeWith(context.Context, domain.DecisionID, gateway.AuthorizeInput) error {
	g.authorized++
	return g.authErr
}

type testTool struct {
	spec  harness.ToolSpec
	calls int
	out   string
	err   error
}

func (t *testTool) Spec() harness.ToolSpec { return t.spec }
func (t *testTool) Cost() domain.Money     { return domain.Money{} }
func (t *testTool) Execute(context.Context, harness.ToolContext) (harness.ToolResult, error) {
	t.calls++
	return harness.ToolResult{Output: t.out, Evidence: []domain.EvidenceID{"ev-1"}}, t.err
}

func testHarness(t *testing.T, tool *testTool, gate *testGate) *harness.Harness {
	t.Helper()
	reg := harness.NewRegistry()
	if err := reg.Register(tool); err != nil {
		t.Fatal(err)
	}
	h := harness.New(reg, gate, nil, &harness.Sandbox{},
		&harness.Budget{MaxCost: domain.Money{Amount: 100, Currency: "CNY"}})
	h.SetClock(func() time.Time { return testNow })
	return h
}

func testExecutor(t *testing.T, tool *testTool, gate *testGate) *HarnessExecutor {
	t.Helper()
	exec, err := NewHarnessExecutor(HarnessExecutorConfig{
		Harness:   testHarness(t, tool, gate),
		Actor:     domain.ActorRef{Kind: domain.ActorHarness, ID: "harness-1"},
		AccountID: "acct-1", ProgramID: "prog-1", Purpose: "research",
		Now: func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	return exec
}

func proposal(action domain.Action, tool string) reliability.ActionProposal {
	return reliability.ActionProposal{
		ID: "proposal-1", Action: action, Tool: tool,
		Parameters: json.RawMessage(`{"program":"p"}`), Confidence: 0.9,
	}
}

func TestHarnessExecutorAllowsAndMapsObservation(t *testing.T) {
	tool := &testTool{spec: harness.ToolSpec{Name: "read_scope", RequiredAction: domain.ActionReadScope}, out: "scope body"}
	gate := &testGate{decision: domain.ActionDecision{ID: "d1", Decision: domain.DecisionAllow}}
	exec := testExecutor(t, tool, gate)
	res, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "read_scope"))
	if err != nil {
		t.Fatal(err)
	}
	if tool.calls != 1 || gate.evaluated != 1 || gate.authorized != 1 {
		t.Fatalf("tool=%d eval=%d auth=%d", tool.calls, gate.evaluated, gate.authorized)
	}
	if res.Failure != nil || res.Observation.Content != "scope body" ||
		len(res.Observation.Evidence) != 1 {
		t.Fatalf("result = %+v", res)
	}
	req := gate.got.Request
	if req.AccountID != "acct-1" || req.ProgramID != "prog-1" || req.Action != domain.ActionReadScope {
		t.Fatalf("request = %+v", req)
	}
	if req.IdempotencyKey != "" {
		t.Fatalf("read-only request carried idempotency key %q", req.IdempotencyKey)
	}
}

func TestHarnessExecutorDenyIsPolicyFailure(t *testing.T) {
	tool := &testTool{spec: harness.ToolSpec{Name: "read_scope", RequiredAction: domain.ActionReadScope}}
	gate := &testGate{decision: domain.ActionDecision{ID: "d1", Decision: domain.DecisionDeny}}
	exec := testExecutor(t, tool, gate)
	res, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "read_scope"))
	if err == nil {
		t.Fatal("deny returned no error")
	}
	var denied harness.DeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("err = %v, want DeniedError", err)
	}
	if tool.calls != 0 {
		t.Fatalf("denied tool ran %d times", tool.calls)
	}
	if res.Failure == nil || res.Failure.ErrorClass != "POLICY_DENIED" {
		t.Fatalf("failure = %+v", res.Failure)
	}
}

func TestHarnessExecutorUnknownToolIsExecutionError(t *testing.T) {
	gate := &testGate{decision: domain.ActionDecision{ID: "d1", Decision: domain.DecisionAllow}}
	tool := &testTool{spec: harness.ToolSpec{Name: "read_scope", RequiredAction: domain.ActionReadScope}}
	exec := testExecutor(t, tool, gate)
	res, err := exec.Execute(context.Background(), proposal(domain.ActionReadScope, "missing_tool"))
	if err == nil {
		t.Fatal("unknown tool returned no error")
	}
	if res.Failure == nil || res.Failure.ErrorClass != "EXECUTION_ERROR" {
		t.Fatalf("failure = %+v", res.Failure)
	}
}

func TestHarnessExecutorIdempotencyKeyIsStable(t *testing.T) {
	gate := &testGate{decision: domain.ActionDecision{ID: "d1", Decision: domain.DecisionAllow}}
	tool := &testTool{spec: harness.ToolSpec{Name: "read_scope", RequiredAction: domain.ActionReadScope}}
	exec := testExecutor(t, tool, gate)
	p := proposal(domain.ActionReadScope, "read_scope")
	if a, b := exec.idempotencyKey(p), exec.idempotencyKey(p); a == "" || a != b {
		t.Fatalf("keys = %q / %q", a, b)
	}
	p.Parameters = json.RawMessage(`{"program":"other"}`)
	if exec.idempotencyKey(p) == exec.idempotencyKey(proposal(domain.ActionReadScope, "read_scope")) {
		t.Fatal("different parameters produced the same key")
	}
}
