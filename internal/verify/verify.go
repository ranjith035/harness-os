package verify

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// CheckResult records the outcome of an independent verification check.
type CheckResult struct {
	Name       string
	Passed     bool
	Output     string
	DurationMs int64
}

// Engine runs independent verification checks (tests, builds, assertions).
type Engine struct {
	workspaceRoot string
}

func NewEngine(workspaceRoot string) *Engine {
	return &Engine{workspaceRoot: workspaceRoot}
}

// RunCommand executes a verification command (e.g., `go test ./...`) in the workspace.
func (e *Engine) RunCommand(ctx context.Context, name string, bin string, args ...string) CheckResult {
	start := time.Now()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = e.workspaceRoot
	out, err := cmd.CombinedOutput()
	dur := time.Since(start).Milliseconds()

	res := CheckResult{
		Name:       name,
		Passed:     err == nil,
		Output:     string(out),
		DurationMs: dur,
	}
	if err != nil && res.Output == "" {
		res.Output = fmt.Sprintf("command failed: %v", err)
	}
	return res
}
