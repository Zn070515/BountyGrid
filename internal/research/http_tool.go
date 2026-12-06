package research

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/harness"
)

// HTTPEvidenceRecorder persists a redacted request/response pair and returns
// the Evidence ID the observation can cite.
type HTTPEvidenceRecorder interface {
	Record(ctx context.Context, ev domain.Evidence, requestBody []byte, responseHeaders http.Header, responseBody []byte, status int) (domain.EvidenceID, error)
}

// HTTPToolConfig bounds one engagement's active requests. The tool enforces the
// engagement budget again at execution time; Policy/Gateway remain the
// authorization authority.
type HTTPToolConfig struct {
	Name             string
	Platform         domain.Platform
	Recorder         HTTPEvidenceRecorder
	MaxRequests      int
	MaxRPS           float64
	MaxBodyBytes     int64
	MaxResponseBytes int64
	Now              func() time.Time
}

// HTTPTool sends one bounded GET/POST to the asset resolved by the Action
// Gateway. The model cannot choose the host: it comes from Decision.AssetTarget.
type HTTPTool struct {
	name        string
	platform    domain.Platform
	recorder    HTTPEvidenceRecorder
	maxRequests int
	maxRPS      float64
	maxBody     int64
	maxResponse int64
	now         func() time.Time

	mu   sync.Mutex
	used int
	last time.Time
}

var _ harness.Tool = (*HTTPTool)(nil)

func NewHTTPTool(cfg HTTPToolConfig) (*HTTPTool, error) {
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = "http_request"
	}
	if cfg.MaxRequests <= 0 {
		return nil, fmt.Errorf("research: http tool requires a positive request budget")
	}
	if cfg.MaxRPS <= 0 || cfg.MaxRPS > 1 {
		return nil, fmt.Errorf("research: http tool max_rps must be in (0, 1]")
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 64 << 10
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = 64 << 10
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &HTTPTool{
		name: cfg.Name, platform: cfg.Platform, recorder: cfg.Recorder,
		maxRequests: cfg.MaxRequests, maxRPS: cfg.MaxRPS,
		maxBody: cfg.MaxBodyBytes, maxResponse: cfg.MaxResponseBytes, now: cfg.Now,
	}, nil
}

func (t *HTTPTool) Spec() harness.ToolSpec {
	return harness.ToolSpec{
		Name: t.name, RequiredAction: domain.ActionActiveHTTP, NetworkEgress: true,
		Description: "send one bounded GET/POST to the authorized in-scope asset",
	}
}

func (t *HTTPTool) Cost() domain.Money { return domain.Money{} }

type httpParams struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

func (t *HTTPTool) Execute(ctx context.Context, tc harness.ToolContext) (harness.ToolResult, error) {
	var p httpParams
	if len(tc.Request.Parameters) == 0 {
		return harness.ToolResult{}, fmt.Errorf("research: http_request requires parameters")
	}
	if err := json.Unmarshal(tc.Request.Parameters, &p); err != nil {
		return harness.ToolResult{}, fmt.Errorf("research: decode http_request: %w", err)
	}
	method := strings.ToUpper(strings.TrimSpace(p.Method))
	switch method {
	case http.MethodGet, http.MethodPost:
	default:
		return harness.ToolResult{}, fmt.Errorf("research: http_request method %q is not allowed", p.Method)
	}
	path := strings.TrimSpace(p.Path)
	if path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.Contains(path, "://") || strings.ContainsAny(path, "\r\n") {
		return harness.ToolResult{}, fmt.Errorf("research: http_request path must be a single absolute path")
	}
	if int64(len(p.Body)) > t.maxBody {
		return harness.ToolResult{}, fmt.Errorf("research: request body exceeds %d bytes", t.maxBody)
	}
	if method == http.MethodGet && p.Body != "" {
		return harness.ToolResult{}, fmt.Errorf("research: GET request must not carry a body")
	}
	headers, err := sanitizeHeaders(p.Headers)
	if err != nil {
		return harness.ToolResult{}, err
	}
	target := strings.TrimSpace(tc.Decision.AssetTarget)
	if target == "" {
		return harness.ToolResult{}, fmt.Errorf("research: decision has no asset target")
	}
	rawURL, err := buildRequestURL(target, path)
	if err != nil {
		return harness.ToolResult{}, err
	}
	if tc.Egress == nil {
		return harness.ToolResult{}, fmt.Errorf("research: http_request requires a grant-bound egress")
	}
	if err := t.reserve(ctx); err != nil {
		return harness.ToolResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader([]byte(p.Body)))
	if err != nil {
		return harness.ToolResult{}, fmt.Errorf("research: build request: %w", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := tc.Egress.Do(ctx, req)
	if err != nil {
		return harness.ToolResult{}, fmt.Errorf("research: http request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, t.maxResponse+1))
	if err != nil {
		return harness.ToolResult{}, fmt.Errorf("research: read response: %w", err)
	}
	truncated := int64(len(body)) > t.maxResponse
	if truncated {
		body = []byte(truncateUTF8(string(body), int(t.maxResponse)))
	}
	evID := domain.EvidenceID("")
	if t.recorder != nil {
		ev := domain.Evidence{
			Platform: t.platform, SourceType: domain.SourceProgram,
			Transport: domain.TransportHTTPRequest, URL: rawURL,
			PageTitle: "HTTP " + method + " " + path, CapturedAt: t.now(),
		}
		id, rerr := t.recorder.Record(ctx, ev, []byte(p.Body), resp.Header, body, resp.StatusCode)
		if rerr != nil {
			return harness.ToolResult{}, fmt.Errorf("research: record http evidence: %w", rerr)
		}
		evID = id
	}
	preview := truncateUTF8(string(body), 2048)
	out := fmt.Sprintf("status=%d\ncontent_type=%s\nlength=%d\ntruncated=%v\nurl=%s\nbody_preview:\n%s",
		resp.StatusCode, resp.Header.Get("Content-Type"), len(body), truncated, rawURL, preview)
	var evidence []domain.EvidenceID
	if evID != "" {
		evidence = []domain.EvidenceID{evID}
	}
	return harness.ToolResult{Output: out, Evidence: evidence}, nil
}

func (t *HTTPTool) reserve(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.used >= t.maxRequests {
		return fmt.Errorf("research: engagement request budget exhausted")
	}
	interval := time.Duration(float64(time.Second) / t.maxRPS)
	if !t.last.IsZero() {
		if wait := interval - t.now().Sub(t.last); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	t.used++
	t.last = t.now()
	return nil
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func sanitizeHeaders(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for rawName, value := range in {
		name := strings.TrimSpace(rawName)
		if name == "" || strings.ContainsAny(name, "\r\n:") || strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("research: invalid request header")
		}
		switch strings.ToLower(name) {
		case "accept", "content-type", "user-agent", "x-csrf-token":
			out[name] = value
		default:
			return nil, fmt.Errorf("research: header %q is not allowed", name)
		}
	}
	return out, nil
}

// buildRequestURL handles both bare host[:port] assets and URL-form assets.
// A URL-form asset keeps its scheme/host; a bare target defaults to https
// except for loopback test servers.
func buildRequestURL(target, path string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", fmt.Errorf("research: decision has no asset target")
	}
	if strings.Contains(target, "://") {
		u, err := url.Parse(target)
		if err != nil || u.Host == "" {
			return "", fmt.Errorf("research: invalid URL asset target %q", target)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return "", fmt.Errorf("research: unsupported URL asset scheme %q", u.Scheme)
		}
		return u.Scheme + "://" + u.Host + path, nil
	}
	scheme := "https"
	if isLoopbackTarget(target) {
		scheme = "http"
	}
	return scheme + "://" + target + path, nil
}

func isLoopbackTarget(target string) bool {
	host := target
	if h, _, err := net.SplitHostPort(target); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
