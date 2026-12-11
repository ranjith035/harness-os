package bench

import (
	"context"
	"strings"
	"testing"

	"github.com/ranji/harness/internal/provider"
)

func TestVerifiedCodingBenchmark(t *testing.T) {
	prov := provider.NewMockProvider("verified-mock", func(ctx context.Context, req provider.CompletionRequest) (*provider.CompletionResponse, error) {
		last := req.Messages[len(req.Messages)-1].Content
		var code string
		switch {
		case strings.Contains(last, "Add("):
			code = "```go\npackage calc\nfunc Add(a, b int) int { return a + b }\n```"
		case strings.Contains(last, "Sub("):
			code = "```go\npackage calc\nfunc Sub(a, b int) int { return a - b }\n```"
		case strings.Contains(last, "Mul("):
			code = "```go\npackage calc\nfunc Mul(a, b int) int { return a * b }\n```"
		default:
			code = "looks consistent"
		}
		return &provider.CompletionResponse{
			Provider: "verified-mock",
			Model:    req.Model,
			Content:  code,
			Usage: provider.Usage{
				InputTokens:  provider.EstimateMessagesTokens(req.Messages),
				OutputTokens: provider.EstimateTokens(code),
			},
			FinishReason: "stop",
		}, nil
	})

	metrics, err := RunVerifiedAll(context.Background(), prov, "mock-1")
	if err != nil {
		t.Fatalf("RunVerifiedAll failed: %v", err)
	}
	for _, m := range metrics {
		if !m.VerificationPassed || m.VerifiedSubtasks != 3 {
			t.Fatalf("expected all 3 subtasks verified for %s, got %+v", m.Mode, m)
		}
	}
}
