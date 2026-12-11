package scheduler

import (
	"context"
	"testing"

	contextcompiler "github.com/ranji/harness/internal/context"
	"github.com/ranji/harness/internal/governor"
	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/store"
)

func TestSchedulerConcurrentBlackboard(t *testing.T) {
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
	t1, _ := st.CreateTask(ctx, store.Task{SessionID: sess.ID, Title: "subtask 1"})
	t2, _ := st.CreateTask(ctx, store.Task{SessionID: sess.ID, Title: "subtask 2"})

	router := provider.NewModelRouter()
	router.Register(provider.NewMockProvider("mock", nil))
	router.SetRoute(provider.TierPrimaryReasoning, provider.RouteTarget{Provider: "mock", Model: "mock-1"})

	sched := NewScheduler(st, router, contextcompiler.NewCompiler(st), governor.NewGovernor(st, governor.Budget{SessionMaxTokens: 10000}))
	results, err := sched.RunBatch(ctx, sess.ID, []CoroutineSpec{
		{ID: "co-1", TaskID: t1.ID, Prompt: "analyze a", BlackboardKey: "a"},
		{ID: "co-2", TaskID: t2.ID, Prompt: "analyze b", BlackboardKey: "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Err != nil || results[1].Err != nil {
		t.Fatalf("unexpected coroutine results: %+v", results)
	}
	bb, err := st.ListBlackboard(ctx, sess.ID)
	if err != nil || len(bb) != 2 {
		t.Fatalf("expected 2 blackboard entries, got %d (err=%v)", len(bb), err)
	}
}
