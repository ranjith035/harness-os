package bench

import (
	"context"
	"testing"

	"github.com/ranji/harness/internal/provider"
)

func TestThreeWayBenchmark(t *testing.T) {
	prov := provider.NewMockProvider("bench-mock", nil)
	task := BenchmarkTask{
		Name: "refactor-module",
		Subtasks: []string{
			"inspect package dependencies",
			"update config parser",
			"add unit tests",
			"verify error handling",
		},
	}

	metrics, err := RunAll(context.Background(), prov, "mock-1", task)
	if err != nil {
		t.Fatalf("RunAll failed: %v", err)
	}
	if len(metrics) != 3 {
		t.Fatalf("expected 3 benchmark modes, got %d", len(metrics))
	}
	var single, multi, co Metrics
	for _, m := range metrics {
		switch m.Mode {
		case ModeSingleAgent:
			single = m
		case ModeMultiAgent:
			multi = m
		case ModeCoroutine:
			co = m
		}
	}
	if co.CompletedSubtasks != 4 || co.ModelCalls >= multi.ModelCalls {
		t.Fatalf("expected coroutine mode to complete all subtasks with fewer calls than multi-agent: co=%+v multi=%+v single=%+v", co, multi, single)
	}
	if co.TotalTokens >= multi.TotalTokens {
		t.Fatalf("expected coroutine shared-state to use fewer tokens than multi-agent: co=%d multi=%d", co.TotalTokens, multi.TotalTokens)
	}
}
