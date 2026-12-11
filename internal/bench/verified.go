package bench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	contextcompiler "github.com/ranji/harness/internal/context"
	"github.com/ranji/harness/internal/governor"
	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/scheduler"
	"github.com/ranji/harness/internal/store"
	"github.com/ranji/harness/internal/verify"
)

// VerifiedMetrics extends Metrics with independent go-test verification results.
type VerifiedMetrics struct {
	Mode                  Mode    `json:"mode"`
	TaskName              string  `json:"task_name"`
	InputTokens           int     `json:"input_tokens"`
	OutputTokens          int     `json:"output_tokens"`
	TotalTokens           int     `json:"total_tokens"`
	ModelCalls            int     `json:"model_calls"`
	VerifiedSubtasks      int     `json:"verified_subtasks"`
	TotalSubtasks         int     `json:"total_subtasks"`
	VerificationPassed    bool    `json:"verification_passed"`
	LatencyMs             int64   `json:"latency_ms"`
	ContextDuplication    float64 `json:"context_duplication_ratio"`
	TokensPerVerifiedTask float64 `json:"tokens_per_verified_task"`
}

type codeSubtask struct {
	FileName string
	TestName string
	Prompt   string
}

func defaultVerifiedSubtasks() []codeSubtask {
	return []codeSubtask{
		{
			FileName: "add.go",
			TestName: "TestAdd",
			Prompt:   "Write ONLY valid Go code for package calc: implement `func Add(a, b int) int` returning a + b. No explanations.",
		},
		{
			FileName: "sub.go",
			TestName: "TestSub",
			Prompt:   "Write ONLY valid Go code for package calc: implement `func Sub(a, b int) int` returning a - b. No explanations.",
		},
		{
			FileName: "mul.go",
			TestName: "TestMul",
			Prompt:   "Write ONLY valid Go code for package calc: implement `func Mul(a, b int) int` returning a * b. No explanations.",
		},
	}
}

// RunVerifiedAll runs a 3-way coding benchmark where each mode's generated Go code
// is independently compiled and tested with `go test -v ./...` via verify.Engine.
func RunVerifiedAll(ctx context.Context, prov provider.Provider, model string) ([]VerifiedMetrics, error) {
	subtasks := defaultVerifiedSubtasks()
	m1, err := runVerifiedSingle(ctx, prov, model, subtasks)
	if err != nil {
		return nil, err
	}
	m2, err := runVerifiedMulti(ctx, prov, model, subtasks)
	if err != nil {
		return nil, err
	}
	m3, err := runVerifiedCoroutine(ctx, prov, model, subtasks)
	if err != nil {
		return nil, err
	}
	return []VerifiedMetrics{m1, m2, m3}, nil
}

func runVerifiedSingle(ctx context.Context, prov provider.Provider, model string, subtasks []codeSubtask) (VerifiedMetrics, error) {
	start := time.Now()
	dir, err := setupCalcWorkspace()
	if err != nil {
		return VerifiedMetrics{}, err
	}
	defer os.RemoveAll(dir)

	history := []provider.Message{
		{Role: provider.RoleSystem, Content: "You are a Go developer. Output only valid Go code for package calc."},
	}
	var inTok, outTok, calls int
	for _, sub := range subtasks {
		history = append(history, provider.Message{Role: provider.RoleUser, Content: sub.Prompt})
		resp, err := prov.Complete(ctx, provider.CompletionRequest{Model: model, Messages: history})
		if err != nil {
			return VerifiedMetrics{}, err
		}
		calls++
		inTok += resp.Usage.InputTokens
		outTok += resp.Usage.OutputTokens
		history = append(history, provider.Message{Role: provider.RoleAssistant, Content: resp.Content})
		_ = os.WriteFile(filepath.Join(dir, sub.FileName), []byte(extractGoCode(resp.Content)), 0o644)
	}

	passed, verifiedCount := verifyCalcWorkspace(ctx, dir, subtasks)
	total := inTok + outTok
	return VerifiedMetrics{
		Mode:                  ModeSingleAgent,
		TaskName:              "verified-go-calc",
		InputTokens:           inTok,
		OutputTokens:          outTok,
		TotalTokens:           total,
		ModelCalls:            calls,
		VerifiedSubtasks:      verifiedCount,
		TotalSubtasks:         len(subtasks),
		VerificationPassed:    passed,
		LatencyMs:             time.Since(start).Milliseconds(),
		ContextDuplication:    float64(calls-1) / float64(max1(calls)),
		TokensPerVerifiedTask: float64(total) / float64(max1(verifiedCount)),
	}, nil
}

func runVerifiedMulti(ctx context.Context, prov provider.Provider, model string, subtasks []codeSubtask) (VerifiedMetrics, error) {
	start := time.Now()
	dir, err := setupCalcWorkspace()
	if err != nil {
		return VerifiedMetrics{}, err
	}
	defer os.RemoveAll(dir)

	sharedContext := "Module: example.com/calc, Go 1.24, package calc. " + strings.Repeat("constraints ", 25)
	var inTok, outTok, calls int
	var summaries []string
	for _, sub := range subtasks {
		msgs := []provider.Message{
			{Role: provider.RoleSystem, Content: "Sub-agent with isolated context.\n" + sharedContext},
			{Role: provider.RoleUser, Content: sub.Prompt},
		}
		resp, err := prov.Complete(ctx, provider.CompletionRequest{Model: model, Messages: msgs})
		if err != nil {
			return VerifiedMetrics{}, err
		}
		calls++
		inTok += resp.Usage.InputTokens
		outTok += resp.Usage.OutputTokens
		code := extractGoCode(resp.Content)
		_ = os.WriteFile(filepath.Join(dir, sub.FileName), []byte(code), 0o644)
		summaries = append(summaries, sub.FileName+": "+code)
	}
	// Coordinator synthesis call
	coordResp, err := prov.Complete(ctx, provider.CompletionRequest{
		Model: model,
		Messages: []provider.Message{
			{Role: provider.RoleSystem, Content: "Coordinator reviewing sub-agent implementations."},
			{Role: provider.RoleUser, Content: "Confirm package calc consistency:\n" + strings.Join(summaries, "\n")},
		},
	})
	if err != nil {
		return VerifiedMetrics{}, err
	}
	calls++
	inTok += coordResp.Usage.InputTokens
	outTok += coordResp.Usage.OutputTokens

	passed, verifiedCount := verifyCalcWorkspace(ctx, dir, subtasks)
	total := inTok + outTok
	return VerifiedMetrics{
		Mode:                  ModeMultiAgent,
		TaskName:              "verified-go-calc",
		InputTokens:           inTok,
		OutputTokens:          outTok,
		TotalTokens:           total,
		ModelCalls:            calls,
		VerifiedSubtasks:      verifiedCount,
		TotalSubtasks:         len(subtasks),
		VerificationPassed:    passed,
		LatencyMs:             time.Since(start).Milliseconds(),
		ContextDuplication:    1.0,
		TokensPerVerifiedTask: float64(total) / float64(max1(verifiedCount)),
	}, nil
}

func runVerifiedCoroutine(ctx context.Context, prov provider.Provider, model string, subtasks []codeSubtask) (VerifiedMetrics, error) {
	start := time.Now()
	dir, err := setupCalcWorkspace()
	if err != nil {
		return VerifiedMetrics{}, err
	}
	defer os.RemoveAll(dir)

	st, err := store.Open(":memory:")
	if err != nil {
		return VerifiedMetrics{}, err
	}
	defer st.Close()

	sess, err := st.CreateSession(ctx, dir)
	if err != nil {
		return VerifiedMetrics{}, err
	}
	if _, err := st.AddMemory(ctx, store.MemoryItem{
		SessionID: sess.ID,
		Kind:      "repo",
		Title:     "calc",
		Body:      "Module: example.com/calc, Go 1.24, package calc. " + strings.Repeat("constraints ", 25),
		Tags:      "calc package go",
	}); err != nil {
		return VerifiedMetrics{}, err
	}

	router := provider.NewModelRouter()
	router.Register(prov)
	router.SetRoute(provider.TierPrimaryReasoning, provider.RouteTarget{Provider: prov.Name(), Model: model})

	comp := contextcompiler.NewCompiler(st)
	gov := governor.NewGovernor(st, governor.Budget{SessionMaxTokens: 1000000})
	sched := scheduler.NewScheduler(st, router, comp, gov)

	specs := make([]scheduler.CoroutineSpec, 0, len(subtasks))
	for i, sub := range subtasks {
		t, err := st.CreateTask(ctx, store.Task{SessionID: sess.ID, Title: sub.FileName})
		if err != nil {
			return VerifiedMetrics{}, err
		}
		specs = append(specs, scheduler.CoroutineSpec{
			ID:     fmt.Sprintf("co-%d", i+1),
			TaskID: t.ID,
			Prompt: sub.Prompt,
			Tier:   provider.TierPrimaryReasoning,
		})
	}

	results, err := sched.RunBatch(ctx, sess.ID, specs)
	if err != nil {
		return VerifiedMetrics{}, err
	}

	var inTok, outTok, calls int
	for i, r := range results {
		inTok += r.InputTokens
		outTok += r.OutputTokens
		calls += r.ModelCalls
		if r.Err == nil {
			_ = os.WriteFile(filepath.Join(dir, subtasks[i].FileName), []byte(extractGoCode(r.Output)), 0o644)
		}
	}

	passed, verifiedCount := verifyCalcWorkspace(ctx, dir, subtasks)
	total := inTok + outTok
	return VerifiedMetrics{
		Mode:                  ModeCoroutine,
		TaskName:              "verified-go-calc",
		InputTokens:           inTok,
		OutputTokens:          outTok,
		TotalTokens:           total,
		ModelCalls:            calls,
		VerifiedSubtasks:      verifiedCount,
		TotalSubtasks:         len(subtasks),
		VerificationPassed:    passed,
		LatencyMs:             time.Since(start).Milliseconds(),
		ContextDuplication:    0.0,
		TokensPerVerifiedTask: float64(total) / float64(max1(verifiedCount)),
	}, nil
}

func setupCalcWorkspace() (string, error) {
	dir, err := os.MkdirTemp("", "harness-bench-*")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/calc\n\ngo 1.24\n"), 0o644); err != nil {
		return "", err
	}
	testSrc := `package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 { t.Fatal("Add failed") }
}
func TestSub(t *testing.T) {
	if Sub(5, 3) != 2 { t.Fatal("Sub failed") }
}
func TestMul(t *testing.T) {
	if Mul(3, 4) != 12 { t.Fatal("Mul failed") }
}
`
	if err := os.WriteFile(filepath.Join(dir, "calc_test.go"), []byte(testSrc), 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

func verifyCalcWorkspace(ctx context.Context, dir string, subtasks []codeSubtask) (bool, int) {
	eng := verify.NewEngine(dir)
	res := eng.RunCommand(ctx, "go test", "go", "test", "-v", "./...")
	count := 0
	for _, sub := range subtasks {
		if strings.Contains(res.Output, "--- PASS: "+sub.TestName) {
			count++
		}
	}
	return res.Passed, count
}

func extractGoCode(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "```go"); idx != -1 {
		s = s[idx+5:]
		if end := strings.Index(s, "```"); end != -1 {
			s = s[:end]
		}
	} else if idx := strings.Index(s, "```"); idx != -1 {
		s = s[idx+3:]
		if end := strings.Index(s, "```"); end != -1 {
			s = s[:end]
		}
	}
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "package ") {
		s = "package calc\n\n" + s
	}
	return s + "\n"
}
