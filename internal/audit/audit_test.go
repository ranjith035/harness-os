package audit

import (
	"context"
	"testing"

	"github.com/ranji/harness/internal/store"
)

func TestAuditTamperDetection(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sess, _ := st.CreateSession(ctx, ".")
	log := NewLogger(st)
	_ = log.Record(ctx, sess.ID, "kernel", "a1", "fs.read", "main.go", "allow", "{}")
	_ = log.Record(ctx, sess.ID, "kernel", "a2", "fs.commit", "main.go", "allow", "{}")

	entries, err := st.ListAudit(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyChain(entries); err != nil {
		t.Fatalf("expected valid chain, got %v", err)
	}

	entries[0].Outcome = "tampered"
	if err := VerifyChain(entries); err == nil {
		t.Fatal("expected tamper detection error")
	}
}
