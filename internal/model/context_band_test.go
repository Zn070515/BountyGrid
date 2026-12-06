package model

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func largeRequest(maxTokens int) ModelRequest {
	req := testRequest(PurposeAnalyze, DataInternal, maxTokens, 0)
	// PromptTokens approximates runes/4; 160k characters is about 40k tokens.
	req.Input = []Message{{Role: "user", Content: strings.Repeat("a", 160_000)}}
	return req
}

func TestContextBandInteractiveRejectsLongPrompt(t *testing.T) {
	p := &StaticProvider{
		Meta: ProviderInfo{
			Name: "local", Model: "m", Local: true,
			MaxContextTokens: 131072, MaxOutputTokens: 4096,
		},
		Response: "ok",
	}
	r, err := New(Options{Providers: []Provider{p}, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	req := largeRequest(1000)
	req.ContextBand = BandInteractive
	if _, err := r.Route(context.Background(), req); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("err = %v, want ErrNoProvider", err)
	}
	if p.Calls != 0 {
		t.Fatalf("provider called %d times", p.Calls)
	}
}

func TestContextBandBatchAndNoBandAllowLongPrompt(t *testing.T) {
	p := &StaticProvider{
		Meta: ProviderInfo{
			Name: "local", Model: "m", Local: true,
			MaxContextTokens: 131072, MaxOutputTokens: 4096,
		},
		Response: "ok",
	}
	r, err := New(Options{Providers: []Provider{p}, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	for _, band := range []ContextBand{BandBatch, BandAny} {
		req := largeRequest(1000)
		req.ContextBand = band
		if _, err := r.Route(context.Background(), req); err != nil {
			t.Fatalf("band %q: %v", band, err)
		}
	}
	if p.Calls != 2 {
		t.Fatalf("provider called %d times, want 2", p.Calls)
	}
}

func TestContextBandOptionsOverrideInteractiveLimit(t *testing.T) {
	p := &StaticProvider{
		Meta: ProviderInfo{
			Name: "local", Model: "m", Local: true,
			MaxContextTokens: 131072, MaxOutputTokens: 4096,
		},
		Response: "ok",
	}
	r, err := New(Options{
		Providers: []Provider{p}, InteractiveContextTokens: 100_000,
		Now: func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	req := largeRequest(1000)
	req.ContextBand = BandInteractive
	if _, err := r.Route(context.Background(), req); err != nil {
		t.Fatalf("override limit should allow 40k prompt: %v", err)
	}
}

func TestContextBandValidation(t *testing.T) {
	req := testRequest(PurposeAnalyze, DataInternal, 100, 0)
	req.ContextBand = ContextBand("HUGE")
	if err := req.Validate(); err == nil {
		t.Fatal("invalid context band accepted")
	}
}
