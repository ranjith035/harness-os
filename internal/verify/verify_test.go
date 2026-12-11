package verify

import (
	"context"
	"testing"
)

func TestVerifyEnginePassAndFail(t *testing.T) {
	eng := NewEngine(t.TempDir())
	pass := eng.RunCommand(context.Background(), "go_version", "go", "version")
	if !pass.Passed {
		t.Fatalf("expected pass, got %+v", pass)
	}
	fail := eng.RunCommand(context.Background(), "bad_subcmd", "go", "nonexistent-subcommand-xyz")
	if fail.Passed {
		t.Fatalf("expected failure, got %+v", fail)
	}
}
