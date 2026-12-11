package store

import (
	"context"
	"testing"
)

func TestStoreLifecycleAndFTS5(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	sess, err := st.CreateSession(ctx, "/workspace/demo")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	cp1, err := st.CreateCheckpoint(ctx, sess.ID, "", "initial", `{"step":1}`)
	if err != nil {
		t.Fatalf("create checkpoint: %v", err)
	}

	gotSess, err := st.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if gotSess.ActiveCheckpointID != cp1.ID {
		t.Fatalf("expected active checkpoint %s, got %s", cp1.ID, gotSess.ActiveCheckpointID)
	}

	t1, err := st.CreateTask(ctx, Task{
		SessionID:   sess.ID,
		Title:       "Parse config",
		TokenBudget: 1000,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if err := st.AddTaskTokens(ctx, t1.ID, 120); err != nil {
		t.Fatalf("add task tokens: %v", err)
	}
	gotTask, err := st.GetTask(ctx, t1.ID)
	if err != nil || gotTask.TokensUsed != 120 {
		t.Fatalf("expected 120 tokens used, got %+v (err=%v)", gotTask, err)
	}

	bb, err := st.PostBlackboard(ctx, BlackboardEntry{
		SessionID:       sess.ID,
		TaskID:          t1.ID,
		AuthorCoroutine: "co-1",
		Kind:            "fact",
		Key:             "config.format",
		ValueJSON:       `{"format":"yaml"}`,
	})
	if err != nil || bb.Version != 1 {
		t.Fatalf("post blackboard: %+v (err=%v)", bb, err)
	}

	if _, err := st.AddMemory(ctx, MemoryItem{
		SessionID: sess.ID,
		Kind:      "decision",
		Title:     "Use pure Go SQLite",
		Body:      "Selected modernc.org/sqlite with FTS5 for zero-CGO builds.",
		Tags:      "sqlite fts5 architecture",
	}); err != nil {
		t.Fatalf("add memory: %v", err)
	}

	hits, err := st.SearchMemory(ctx, sess.ID, "FTS5 SQLite", 5)
	if err != nil {
		t.Fatalf("search memory: %v", err)
	}
	if len(hits) != 1 || hits[0].Title != "Use pure Go SQLite" {
		t.Fatalf("unexpected fts5 hits: %+v", hits)
	}

	a1, err := st.AppendAudit(ctx, AuditEntry{
		SessionID:  sess.ID,
		Actor:      "kernel",
		Action:     "session.create",
		Capability: "session.manage",
		Resource:   sess.ID,
		Outcome:    "allow",
	})
	if err != nil {
		t.Fatalf("append audit 1: %v", err)
	}
	a2, err := st.AppendAudit(ctx, AuditEntry{
		SessionID:  sess.ID,
		Actor:      "kernel",
		Action:     "checkpoint.create",
		Capability: "session.manage",
		Resource:   cp1.ID,
		Outcome:    "allow",
	})
	if err != nil {
		t.Fatalf("append audit 2: %v", err)
	}
	if a1.PrevHash != "GENESIS" || a2.PrevHash != a1.EntryHash {
		t.Fatalf("audit hash chain broken: a1.Prev=%s a2.Prev=%s a1.Hash=%s", a1.PrevHash, a2.PrevHash, a1.EntryHash)
	}
}
