package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// ExecRequest describes a capability-isolated sandbox execution.
type ExecRequest struct {
	WASMBytes    []byte
	Args         []string
	Stdin        []byte
	Timeout      time.Duration
	MemoryPages  uint32 // 64KiB per page; defaults to 256 (16MiB)
	AllowNetwork bool   // Always denied in WASM sandbox; fail-closed if requested
}

// ExecResult captures sandbox execution output.
type ExecResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Duration time.Duration
}

// Sandbox is the isolation interface (WASM/wazero, containers, microVMs).
type Sandbox interface {
	Run(ctx context.Context, req ExecRequest) (*ExecResult, error)
}

// WASMSandbox runs WebAssembly modules using pure-Go wazero with zero host FS/network access.
// Invariant: never weakens isolation under low-resource conditions (fails closed).
type WASMSandbox struct{}

func NewWASMSandbox() *WASMSandbox {
	return &WASMSandbox{}
}

func (w *WASMSandbox) Run(ctx context.Context, req ExecRequest) (*ExecResult, error) {
	if len(req.WASMBytes) == 0 {
		return nil, errors.New("sandbox: empty WASM module (fail-closed)")
	}
	if req.AllowNetwork {
		return nil, errors.New("sandbox: network capability is forbidden in WASM sandbox (fail-closed)")
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	memPages := req.MemoryPages
	if memPages == 0 {
		memPages = 256 // 16 MiB cap
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cfg := wazero.NewRuntimeConfig().
		WithMemoryLimitPages(memPages).
		WithCloseOnContextDone(true)
	rt := wazero.NewRuntimeWithConfig(runCtx, cfg)
	defer rt.Close(context.Background())

	if _, err := wasi_snapshot_preview1.Instantiate(runCtx, rt); err != nil {
		return nil, fmt.Errorf("sandbox: init wasi (fail-closed): %w", err)
	}

	var stdout, stderr bytes.Buffer
	modCfg := wazero.NewModuleConfig().
		WithStdout(&stdout).
		WithStderr(&stderr).
		WithStdin(bytes.NewReader(req.Stdin)).
		WithArgs(append([]string{"module"}, req.Args...)...)

	start := time.Now()
	_, err := rt.InstantiateWithConfig(runCtx, req.WASMBytes, modCfg)
	dur := time.Since(start)
	if err != nil {
		return &ExecResult{
			Stdout:   stdout.String(),
			Stderr:   stderr.String(),
			ExitCode: 1,
			Duration: dur,
		}, fmt.Errorf("sandbox execution error: %w", err)
	}
	return &ExecResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: 0,
		Duration: dur,
	}, nil
}
