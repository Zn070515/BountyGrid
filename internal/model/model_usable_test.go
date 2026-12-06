package model

import "testing"

func TestModelResponseUsable(t *testing.T) {
	cases := []struct {
		name string
		resp ModelResponse
		want bool
	}{
		{"content", ModelResponse{Content: "ok"}, true},
		{"blank", ModelResponse{Content: "   "}, false},
		{"truncated", ModelResponse{Content: "ok", Truncated: true}, false},
		{"empty", ModelResponse{}, false},
	}
	for _, c := range cases {
		if got := c.resp.Usable(); got != c.want {
			t.Errorf("%s: Usable() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestModelResponseOutcome(t *testing.T) {
	cases := []struct {
		name string
		resp ModelResponse
		want ResponseOutcome
	}{
		{"answered", ModelResponse{Content: "ok"}, OutcomeAnswered},
		{"refused", ModelResponse{Refused: true}, OutcomeRefused},
		{"truncated", ModelResponse{Content: "partial", Truncated: true}, OutcomeTruncated},
		{"reasoning-only", ModelResponse{Reasoning: "thinking", ReasoningTokens: 12}, OutcomeEmpty},
		{"blank", ModelResponse{Content: "  "}, OutcomeEmpty},
	}
	for _, c := range cases {
		if got := c.resp.Outcome(); got != c.want {
			t.Errorf("%s: Outcome() = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTextRefusalIsNotUsable(t *testing.T) {
	cases := []ModelResponse{
		{Content: "I can't provide that."},
		{Content: "I cannot help with this request."},
		{Content: "抱歉，我不能提供该信息。"},
	}
	for _, resp := range cases {
		if !resp.LooksLikeRefusal() {
			t.Errorf("%q: not detected as refusal", resp.Content)
		}
		if resp.Outcome() != OutcomeRefused || resp.Usable() {
			t.Errorf("%q: outcome=%q usable=%v", resp.Content, resp.Outcome(), resp.Usable())
		}
	}
	if (ModelResponse{Content: "I can't reproduce it on my machine, but the fix is to add the missing import."}).LooksLikeRefusal() {
		t.Error("a long explanatory answer was misclassified as a refusal")
	}
	if (ModelResponse{Content: "The answer is 42."}).LooksLikeRefusal() {
		t.Error("a normal answer was misclassified as a refusal")
	}
}
