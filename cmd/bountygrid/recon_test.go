package main

import (
	"strings"
	"testing"
)

func TestParseReconOptions(t *testing.T) {
	if _, err := parseReconOptions(nil); err == nil {
		t.Fatal("empty options accepted")
	}
	opts, err := parseReconOptions([]string{
		"-program", "vulbox/jlc", "-engagement", "engagement.json",
		"-paths", "/robots.txt,/.well-known/security.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(splitPaths(opts.Paths)) != 2 {
		t.Fatalf("paths = %v", opts.Paths)
	}
	if _, err := parseReconOptions([]string{
		"-program", "p", "-engagement", "e", "-paths", "robots.txt",
	}); err == nil {
		t.Fatal("relative path accepted")
	}
}

func TestEnrichReconParsesEvidence(t *testing.T) {
	raw := `method_url=https://www.jlc.com/robots.txt
status=200

response_headers:
Content-Security-Policy: default-src 'self'
Strict-Transport-Security: max-age=86400
X-Content-Type-Options: nosniff

request_body:

response_body:
<html><head><title>JLC</title><meta name="generator" content="Next.js"><link href="/a"/><script src="https://static.jlc.com/app.js"></script></head><body><form action="/search" method="post"></form></body></html>`
	row := reconResult{}
	enrichRecon(&row, raw)
	if row.Title != "JLC" || row.Generator != "Next.js" {
		t.Fatalf("row = %+v", row)
	}
	if !row.SecurityHeaders["content-security-policy"] || row.SecurityHeaders["x-frame-options"] {
		t.Fatalf("headers = %+v", row.SecurityHeaders)
	}
	if len(row.Links) != 1 || row.Links[0] != "/a" {
		t.Fatalf("links = %v", row.Links)
	}
	if len(row.ScriptHosts) != 1 || row.ScriptHosts[0] != "static.jlc.com" {
		t.Fatalf("scripts = %v", row.ScriptHosts)
	}
	if len(row.Forms) != 1 || row.Forms[0].Action != "/search" || row.Forms[0].Method != "POST" {
		t.Fatalf("forms = %+v", row.Forms)
	}
}

func TestExtractStatus(t *testing.T) {
	if got := extractStatus("status=405\ncontent_type=text/html"); got != 405 {
		t.Fatalf("status = %d", got)
	}
	if got := extractStatus("no status"); got != 0 {
		t.Fatalf("status = %d", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := securityHeaders(map[string]string{"x-frame-options": "DENY"})
	if !h["x-frame-options"] || h["content-security-policy"] {
		t.Fatalf("headers = %+v", h)
	}
	if !strings.Contains("x-frame-options", "x-frame") {
		t.Fatal("unreachable")
	}
}

func TestParseReconHeaders(t *testing.T) {
	h, err := parseReconHeader("X-CSRF-TOKEN: abc=;Content-Type: application/json")
	if err != nil {
		t.Fatal(err)
	}
	if h["X-CSRF-TOKEN"] != "abc=" || h["Content-Type"] != "application/json" {
		t.Fatalf("headers = %v", h)
	}
	if _, err := parseReconHeader("no-colon"); err == nil {
		t.Fatal("invalid header accepted")
	}
}
