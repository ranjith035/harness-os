package provider

import (
	"context"
	"testing"
)

func TestModelRouterAndMockProvider(t *testing.T) {
	router := NewModelRouter()
	primary := NewMockProvider("primary-mock", nil)
	sec := NewMockProvider("security-mock", func(ctx context.Context, req CompletionRequest) (*CompletionResponse, error) {
		return &CompletionResponse{
			Provider:     "security-mock",
			Model:        req.Model,
			Content:      "security review passed",
			Usage:        Usage{InputTokens: 10, OutputTokens: 3},
			FinishReason: "stop",
		}, nil
	})
	router.Register(primary)
	router.Register(sec)
	router.SetRoute(TierPrimaryReasoning, RouteTarget{Provider: "primary-mock", Model: "m-reason"})
	router.SetRoute(TierSecurityReview, RouteTarget{Provider: "security-mock", Model: "m-sec"})

	p, model, err := router.Resolve(TierSecurityReview)
	if err != nil {
		t.Fatalf("resolve security tier: %v", err)
	}
	resp, err := p.Complete(context.Background(), CompletionRequest{
		Model:    model,
		Messages: []Message{{Role: RoleUser, Content: "audit patch"}},
	})
	if err != nil || resp.Content != "security review passed" {
		t.Fatalf("unexpected response: %+v err=%v", resp, err)
	}
}
