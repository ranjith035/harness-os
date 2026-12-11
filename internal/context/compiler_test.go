package contextcompiler

import (
	"context"
	"testing"

	"github.com/ranji/harness/internal/store"
)

func TestCompilerDeltaDeduplication(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sess, err := st.CreateSession(ctx, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PostBlackboard(ctx, store.BlackboardEntry{
		SessionID:       sess.ID,
		AuthorCoroutine: "co-1",
		Kind:            "fact",
		Key:             "lang",
		ValueJSON:       `"go"`,
	}); err != nil {
		t.Fatal(err)
	}

	comp := NewCompiler(st)
	c1, err := comp.Compile(ctx, CompileRequest{SessionID: sess.ID, MaxTokens: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if len(c1.IncludedKeys) != 1 || c1.SkippedDupes != 0 {
		t.Fatalf("unexpected first compile: %+v", c1)
	}

	// Second compile without changes should skip the unchanged blackboard key.
	c2, err := comp.Compile(ctx, CompileRequest{SessionID: sess.ID, MaxTokens: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if len(c2.IncludedKeys) != 0 || c2.SkippedDupes != 1 {
		t.Fatalf("expected 1 skipped dupe on second compile, got %+v", c2)
	}
}
