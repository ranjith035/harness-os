package session

import (
	"context"
	"testing"

	"github.com/ranji/harness/internal/store"
)

func TestSessionCreateCheckpointResumeRollback(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mgr := NewManager(st)
	sess, err := mgr.Create(ctx, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	cp1ID := sess.ActiveCheckpointID

	cp2, err := mgr.Checkpoint(ctx, sess.ID, "after edit", Snapshot{Summary: "edited main.go"})
	if err != nil {
		t.Fatal(err)
	}

	resumed, activeCP, err := mgr.Resume(ctx, sess.ID)
	if err != nil || resumed.ID != sess.ID || activeCP.ID != cp2.ID {
		t.Fatalf("unexpected resume: sess=%+v cp=%+v err=%v", resumed, activeCP, err)
	}

	rolled, err := mgr.Rollback(ctx, sess.ID, cp1ID)
	if err != nil || rolled.ID != cp1ID {
		t.Fatalf("rollback failed: %+v err=%v", rolled, err)
	}
	_, afterCP, err := mgr.Resume(ctx, sess.ID)
	if err != nil || afterCP.ID != cp1ID {
		t.Fatalf("expected active checkpoint %s after rollback, got %+v", cp1ID, afterCP)
	}
}
