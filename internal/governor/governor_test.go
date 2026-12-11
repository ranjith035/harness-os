package governor

import (
	"context"
	"testing"

	"github.com/ranji/harness/internal/store"
)

func TestGovernorBudgetsAndAccounting(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sess, err := st.CreateSession(ctx, ".")
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(ctx, store.Task{
		SessionID:   sess.ID,
		Title:       "budgeted-task",
		TokenBudget: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	gov := NewGovernor(st, Budget{SessionMaxTokens: 200, TaskMaxTokens: 100})
	if err := gov.CheckAllow(ctx, sess.ID, task.ID, 60); err != nil {
		t.Fatalf("expected 60 tokens allowed, got %v", err)
	}
	if err := gov.RecordUsage(ctx, sess.ID, task.ID, "co-1", "mock", "mock-1", 40, 20, 12); err != nil {
		t.Fatalf("record usage: %v", err)
	}
	if gov.SessionTokens(sess.ID) != 60 {
		t.Fatalf("expected 60 session tokens, got %d", gov.SessionTokens(sess.ID))
	}
	if err := gov.CheckAllow(ctx, sess.ID, task.ID, 50); err == nil {
		t.Fatal("expected task budget error when 60 + 50 > 100")
	}
}
