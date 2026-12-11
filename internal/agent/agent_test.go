package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/store"
)

func TestAgentRunTurnAndShadowCommit(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ws := t.TempDir()
	step := 0
	mock := provider.NewMockProvider("mock", func(ctx context.Context, req provider.CompletionRequest) (*provider.CompletionResponse, error) {
		step++
		if step == 1 {
			return &provider.CompletionResponse{
				Provider: "mock",
				Model:    "mock-1",
				ToolCalls: []provider.ToolCall{{
					ID:   "tc-1",
					Name: "propose_write",
					Arguments: map[string]any{
						"path":    "hello.txt",
						"content": "hello harness",
					},
				}},
				Usage: provider.Usage{InputTokens: 20, OutputTokens: 10},
			}, nil
		}
		return &provider.CompletionResponse{
			Provider: "mock",
			Model:    "mock-1",
			Content:  "Staged hello.txt in ShadowFS.",
			Usage:    provider.Usage{InputTokens: 25, OutputTokens: 8},
		}, nil
	})

	runner, err := NewRunner(ctx, Config{
		Store:     st,
		Provider:  mock,
		Model:     "mock-1",
		Workspace: ws,
		Approve:   func(cap, res, reason string) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}

	out, err := runner.RunTurn(ctx, "Create hello.txt", 4)
	if err != nil {
		t.Fatal(err)
	}
	if out != "Staged hello.txt in ShadowFS." {
		t.Fatalf("unexpected output: %q", out)
	}

	// Must not be on disk before CommitShadow.
	if _, err := os.Stat(filepath.Join(ws, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected file not on disk before commit")
	}

	committed, err := runner.CommitShadow(ctx)
	if err != nil || len(committed) != 1 {
		t.Fatalf("commit failed: %v %+v", err, committed)
	}
	data, err := os.ReadFile(filepath.Join(ws, "hello.txt"))
	if err != nil || string(data) != "hello harness" {
		t.Fatalf("unexpected committed content: %q err=%v", string(data), err)
	}
}

func TestParseFallbackToolCallNameArguments(t *testing.T) {
	calls := parseFallbackToolCalls("```json\n{\"name\": \"list_files\", \"arguments\": {\"subdir\": \"\"}}\n{\"name\": \"search_pattern\", \"arguments\": {\"pattern\": \"main\"}}\n```")
	if len(calls) != 2 || calls[0].Name != "list_files" || calls[1].Name != "search_pattern" {
		t.Fatalf("expected 2 tool calls, got %+v", calls)
	}
}

func TestExecCommandPolicyApprovalGate(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ws := t.TempDir()
	deniedRunner, err := NewRunner(ctx, Config{
		Store:     st,
		Provider:  provider.NewMockProvider("mock", nil),
		Model:     "mock-1",
		Workspace: ws,
		Approve:   func(cap, res, reason string) bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deniedRunner.execTool(ctx, provider.ToolCall{
		Name:      "exec_command",
		Arguments: map[string]any{"command": "cmd", "args": []any{"/c", "echo", "hi"}},
	}); err == nil {
		t.Fatal("expected exec_command to be rejected when user denies approval")
	}

	allowedRunner, err := NewRunner(ctx, Config{
		Store:     st,
		Provider:  provider.NewMockProvider("mock", nil),
		Model:     "mock-1",
		Workspace: ws,
		Approve:   func(cap, res, reason string) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := allowedRunner.execTool(ctx, provider.ToolCall{
		Name:      "exec_command",
		Arguments: map[string]any{"command": "cmd", "args": []any{"/c", "echo", "harness-ok"}},
	})
	if err != nil || out == "" {
		t.Fatalf("expected exec_command to succeed when approved, got out=%q err=%v", out, err)
	}
}
