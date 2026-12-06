package research

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/harness"
)

type fakeRecorder struct {
	calls int
	body  []byte
}

func (r *fakeRecorder) Record(_ context.Context, _ domain.Evidence, _ []byte, _ http.Header, responseBody []byte, _ int) (domain.EvidenceID, error) {
	r.calls++
	r.body = append([]byte(nil), responseBody...)
	return "ev-http-1", nil
}

func testEgress(t *testing.T, srv *httptest.Server, methods ...string) *harness.Egress {
	t.Helper()
	allowed := map[string]struct{}{}
	for _, m := range methods {
		allowed[m] = struct{}{}
	}
	target := strings.TrimPrefix(srv.URL, "http://")
	e := harness.NewEgress(&harness.Sandbox{
		AllowedHosts: []string{"127.0.0.1"}, AllowLoopback: true,
	}).AllowUnvalidatedGrantsForTests()
	return e.WithGrant(harness.ExecutionGrant{
		AllowedMethods: allowed, AssetTarget: target,
	})
}

func httpParamsJSON(t *testing.T, p httpParams) []byte {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestHTTPToolGETRecordsEvidence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/health" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte("ok-body"))
	}))
	defer srv.Close()
	recorder := &fakeRecorder{}
	tool, err := NewHTTPTool(HTTPToolConfig{
		Platform: domain.PlatformVulbox, Recorder: recorder,
		MaxRequests: 2, MaxRPS: 1, MaxBodyBytes: 1024, MaxResponseBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	target := strings.TrimPrefix(srv.URL, "http://")
	res, err := tool.Execute(context.Background(), harness.ToolContext{
		Egress:   testEgress(t, srv, http.MethodGet),
		Decision: domain.ActionDecision{AssetTarget: target},
		Request: domain.ActionRequest{Parameters: httpParamsJSON(t, httpParams{
			Method: "GET", Path: "/health",
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, "status=200") || !strings.Contains(res.Output, "ok-body") {
		t.Fatalf("output = %s", res.Output)
	}
	if len(res.Evidence) != 1 || res.Evidence[0] != "ev-http-1" || recorder.calls != 1 {
		t.Fatalf("evidence = %v recorder=%d", res.Evidence, recorder.calls)
	}
	if string(recorder.body) != "ok-body" {
		t.Fatalf("recorded body = %q", recorder.body)
	}
}

func TestHTTPToolPOSTSendsBody(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 64)
		n, _ := r.Body.Read(buf)
		got = string(buf[:n])
		_, _ = w.Write([]byte("posted"))
	}))
	defer srv.Close()
	tool, _ := NewHTTPTool(HTTPToolConfig{
		Platform: domain.PlatformVulbox, Recorder: &fakeRecorder{},
		MaxRequests: 2, MaxRPS: 1, MaxBodyBytes: 1024, MaxResponseBytes: 1024,
	})
	target := strings.TrimPrefix(srv.URL, "http://")
	if _, err := tool.Execute(context.Background(), harness.ToolContext{
		Egress:   testEgress(t, srv, http.MethodPost),
		Decision: domain.ActionDecision{AssetTarget: target},
		Request: domain.ActionRequest{Parameters: httpParamsJSON(t, httpParams{
			Method: "POST", Path: "/submit", Body: "hello=1",
		})},
	}); err != nil {
		t.Fatal(err)
	}
	if got != "hello=1" {
		t.Fatalf("body = %q", got)
	}
}

func TestHTTPToolRejectsForbiddenHeader(t *testing.T) {
	tool, _ := NewHTTPTool(HTTPToolConfig{
		MaxRequests: 1, MaxRPS: 1, MaxBodyBytes: 1024, MaxResponseBytes: 1024,
	})
	_, err := tool.Execute(context.Background(), harness.ToolContext{
		Request: domain.ActionRequest{Parameters: httpParamsJSON(t, httpParams{
			Method: "GET", Path: "/", Headers: map[string]string{"Authorization": "Bearer x"},
		})},
	})
	if err == nil {
		t.Fatal("Authorization header accepted")
	}
}

func TestHTTPToolEnforcesRequestBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	tool, _ := NewHTTPTool(HTTPToolConfig{
		MaxRequests: 1, MaxRPS: 1, MaxBodyBytes: 1024, MaxResponseBytes: 1024,
	})
	target := strings.TrimPrefix(srv.URL, "http://")
	ctx := harness.ToolContext{
		Egress:   testEgress(t, srv, http.MethodGet),
		Decision: domain.ActionDecision{AssetTarget: target},
		Request: domain.ActionRequest{Parameters: httpParamsJSON(t, httpParams{
			Method: "GET", Path: "/", Body: "",
		})},
	}
	if _, err := tool.Execute(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), ctx); err == nil {
		t.Fatal("second request exceeded the engagement budget but was accepted")
	}
}

func TestBuildRequestURLHandlesBareAndURLTargets(t *testing.T) {
	cases := []struct {
		target, path, want string
	}{
		{"www.jlc.com", "/", "https://www.jlc.com/"},
		{"127.0.0.1:18080", "/health", "http://127.0.0.1:18080/health"},
		{"http://127.0.0.1:18080", "/health", "http://127.0.0.1:18080/health"},
		{"https://www.jlc.com", "/robots.txt", "https://www.jlc.com/robots.txt"},
	}
	for _, c := range cases {
		got, err := buildRequestURL(c.target, c.path)
		if err != nil {
			t.Fatalf("%s: %v", c.target, err)
		}
		if got != c.want {
			t.Fatalf("%s -> %s, want %s", c.target, got, c.want)
		}
	}
	if _, err := buildRequestURL("ftp://www.jlc.com", "/"); err == nil {
		t.Fatal("unsupported URL scheme accepted")
	}
}

func TestTruncateUTF8DoesNotSplitRunes(t *testing.T) {
	s := "abc你好"
	cut := truncateUTF8(s, 5) // 5 bytes lands inside 你
	if cut != "abc" {
		t.Fatalf("cut = %q, want abc", cut)
	}
	if got := truncateUTF8(s, len(s)); got != s {
		t.Fatalf("full = %q", got)
	}
}
