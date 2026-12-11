package sandbox

import (
	"context"
	"testing"
)

func TestWASMSandboxFailClosed(t *testing.T) {
	sb := NewWASMSandbox()
	if _, err := sb.Run(context.Background(), ExecRequest{}); err == nil {
		t.Fatal("expected fail-closed error for empty WASM module")
	}
	// Minimal valid WASM binary header: \0asm + version 1
	minimalWASM := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	if _, err := sb.Run(context.Background(), ExecRequest{
		WASMBytes:    minimalWASM,
		AllowNetwork: true,
	}); err == nil {
		t.Fatal("expected fail-closed error when AllowNetwork is true")
	}

	res, err := sb.Run(context.Background(), ExecRequest{
		WASMBytes: minimalWASM,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("expected minimal WASM module to instantiate cleanly, got res=%+v err=%v", res, err)
	}
}
