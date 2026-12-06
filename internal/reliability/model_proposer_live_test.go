package reliability

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
	"github.com/Zn070515/BountyGrid/internal/model"
	"github.com/Zn070515/BountyGrid/internal/model/openai"
)

// TestModelProposerLive is opt-in: it calls the local Strata endpoint. Run with
// BOUNTYGRID_LIVE_MODEL=1 and Strata serving the configured model.
func TestModelProposerLive(t *testing.T) {
	if os.Getenv("BOUNTYGRID_LIVE_MODEL") == "" {
		t.Skip("set BOUNTYGRID_LIVE_MODEL=1 to call the local model")
	}
	provider, err := openai.New(openai.Config{
		Model:    "qwen4-35b-a3b-balanced",
		Endpoint: "http://127.0.0.1:8080/v1",
		Timeout:  60 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	router, err := model.New(model.Options{
		Providers: []model.Provider{provider},
		PolicyResolver: model.PolicyResolverFunc(func(context.Context, model.ModelRequest) (model.ModelPolicy, error) {
			return model.ModelPolicy{Egress: domain.ModelEgressLocalOnly}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	proposer, err := NewModelProposer(ModelProposerConfig{
		Router: router, Tools: []string{"read_scope"}, MaxTokens: 512,
	})
	if err != nil {
		t.Fatal(err)
	}
	proposals, usage, err := proposer.ProposeWithUsage(context.Background(), ProposeInput{
		Session: SessionSnapshot{ID: "sess-live", TaskID: "task-live"},
		Context: CompiledContext{Text: "The program scope is not yet read. No facts are known."},
		Authorization: Authorization{
			AccountID: "acct-live", ProgramID: "prog-live",
			AllowedActions: []domain.Action{domain.ActionReadScope},
		},
		Budget: Budget{MaxSteps: 5, MaxToolCalls: 5, MaxTokens: 10000},
		Step:   1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(proposals) == 0 || proposals[0].Action != domain.ActionReadScope {
		t.Fatalf("proposals = %+v", proposals)
	}
	t.Logf("proposals=%d usage=%+v first=%+v", len(proposals), usage, proposals[0])
}
