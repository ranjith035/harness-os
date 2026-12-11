package bench

import (
	"context"
	"fmt"
	"strings"
	"time"

	contextcompiler "github.com/ranji/harness/internal/context"
	"github.com/ranji/harness/internal/governor"
	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/scheduler"
	"github.com/ranji/harness/internal/store"
)

// Mode identifies the execution architecture under test.
type Mode string

const (
	ModeSingleAgent Mode = "single_agent"
	ModeMultiAgent  Mode = "multi_agent"
	ModeCoroutine   Mode = "coroutine_shared_state"
)

// BenchmarkTask describes a standardized task with N independent subtasks.
type BenchmarkTask struct {
	Name     string
	Subtasks []string
}

// Metrics captures the empirical comparison metrics from Section 7.
type Metrics struct {
	Mode                 Mode    `json:"mode"`
	TaskName             string  `json:"task_name"`
	InputTokens          int     `json:"input_tokens"`
	OutputTokens         int     `json:"output_tokens"`
	TotalTokens          int     `json:"total_tokens"`
	ModelCalls           int     `json:"model_calls"`
	CompletedSubtasks    int     `json:"completed_subtasks"`
	TotalSubtasks        int     `json:"total_subtasks"`
	LatencyMs            int64   `json:"latency_ms"`
	ContextDuplication   float64 `json:"context_duplication_ratio"`
	TokensPerSuccessTask float64 `json:"tokens_per_successful_task"`
}

// RunAll executes the 3-way benchmark using identical providers and tasks.
func RunAll(ctx context.Context, prov provider.Provider, model string, task BenchmarkTask) ([]Metrics, error) {
	m1, err := runSingleAgent(ctx, prov, model, task)
	if err != nil {
		return nil, err
	}
	m2, err := runMultiAgent(ctx, prov, model, task)
	if err != nil {
		return nil, err
	}
	m3, err := runCoroutineSharedState(ctx, prov, model, task)
	if err != nil {
		return nil, err
	}
	return []Metrics{m1, m2, m3}, nil
}

func runSingleAgent(ctx context.Context, prov provider.Provider, model string, task BenchmarkTask) (Metrics, error) {
	start := time.Now()
	history := []provider.Message{
		{Role: provider.RoleSystem, Content: "You are a single linear coding agent solving subtasks sequentially."},
	}
	var inTok, outTok, calls, done int
	for _, sub := range task.Subtasks {
		history = append(history, provider.Message{Role: provider.RoleUser, Content: sub})
		resp, err := prov.Complete(ctx, provider.CompletionRequest{Model: model, Messages: history})
		if err != nil {
			return Metrics{}, err
		}
		calls++
		inTok += resp.Usage.InputTokens
		outTok += resp.Usage.OutputTokens
		history = append(history, provider.Message{Role: provider.RoleAssistant, Content: resp.Content})
		done++
	}
	total := inTok + outTok
	return Metrics{
		Mode:                 ModeSingleAgent,
		TaskName:             task.Name,
		InputTokens:          inTok,
		OutputTokens:         outTok,
		TotalTokens:          total,
		ModelCalls:           calls,
		CompletedSubtasks:    done,
		TotalSubtasks:        len(task.Subtasks),
		LatencyMs:            time.Since(start).Milliseconds(),
		ContextDuplication:   float64(calls-1) / float64(max1(calls)),
		TokensPerSuccessTask: float64(total) / float64(max1(done)),
	}, nil
}

func runMultiAgent(ctx context.Context, prov provider.Provider, model string, task BenchmarkTask) (Metrics, error) {
	start := time.Now()
	sharedContext := "Repository overview and shared constraints for task: " + task.Name + ". " + strings.Repeat("context ", 30)
	var inTok, outTok, calls, done int
	// Each sub-agent gets its own isolated prompt history + full shared context, plus a coordinator synthesis call.
	var summaries []string
	for _, sub := range task.Subtasks {
		msgs := []provider.Message{
			{Role: provider.RoleSystem, Content: "Sub-agent with isolated context.\n" + sharedContext},
			{Role: provider.RoleUser, Content: sub},
		}
		resp, err := prov.Complete(ctx, provider.CompletionRequest{Model: model, Messages: msgs})
		if err != nil {
			return Metrics{}, err
		}
		calls++
		inTok += resp.Usage.InputTokens
		outTok += resp.Usage.OutputTokens
		summaries = append(summaries, resp.Content)
		done++
	}
	// Coordinator aggregation call
	coordResp, err := prov.Complete(ctx, provider.CompletionRequest{
		Model: model,
		Messages: []provider.Message{
			{Role: provider.RoleSystem, Content: "Coordinator synthesizing sub-agent outputs."},
			{Role: provider.RoleUser, Content: strings.Join(summaries, "\n")},
		},
	})
	if err != nil {
		return Metrics{}, err
	}
	calls++
	inTok += coordResp.Usage.InputTokens
	outTok += coordResp.Usage.OutputTokens
	total := inTok + outTok
	return Metrics{
		Mode:                 ModeMultiAgent,
		TaskName:             task.Name,
		InputTokens:          inTok,
		OutputTokens:         outTok,
		TotalTokens:          total,
		ModelCalls:           calls,
		CompletedSubtasks:    done,
		TotalSubtasks:        len(task.Subtasks),
		LatencyMs:            time.Since(start).Milliseconds(),
		ContextDuplication:   1.0,
		TokensPerSuccessTask: float64(total) / float64(max1(done)),
	}, nil
}

func runCoroutineSharedState(ctx context.Context, prov provider.Provider, model string, task BenchmarkTask) (Metrics, error) {
	start := time.Now()
	st, err := store.Open(":memory:")
	if err != nil {
		return Metrics{}, err
	}
	defer st.Close()

	sess, err := st.CreateSession(ctx, ".")
	if err != nil {
		return Metrics{}, err
	}
	if _, err := st.AddMemory(ctx, store.MemoryItem{
		SessionID: sess.ID,
		Kind:      "repo",
		Title:     task.Name,
		Body:      "Repository overview and shared constraints for task: " + task.Name + ". " + strings.Repeat("context ", 30),
		Tags:      task.Name,
	}); err != nil {
		return Metrics{}, err
	}

	router := provider.NewModelRouter()
	router.Register(prov)
	router.SetRoute(provider.TierPrimaryReasoning, provider.RouteTarget{Provider: prov.Name(), Model: model})

	comp := contextcompiler.NewCompiler(st)
	gov := governor.NewGovernor(st, governor.Budget{SessionMaxTokens: 1000000})
	sched := scheduler.NewScheduler(st, router, comp, gov)

	specs := make([]scheduler.CoroutineSpec, 0, len(task.Subtasks))
	for i, sub := range task.Subtasks {
		t, err := st.CreateTask(ctx, store.Task{SessionID: sess.ID, Title: sub})
		if err != nil {
			return Metrics{}, err
		}
		specs = append(specs, scheduler.CoroutineSpec{
			ID:     fmt.Sprintf("co-%d", i+1),
			TaskID: t.ID,
			Prompt: sub,
			Tier:   provider.TierPrimaryReasoning,
		})
	}

	results, err := sched.RunBatch(ctx, sess.ID, specs)
	if err != nil {
		return Metrics{}, err
	}

	var inTok, outTok, calls, done int
	for _, r := range results {
		inTok += r.InputTokens
		outTok += r.OutputTokens
		calls += r.ModelCalls
		if r.Err == nil {
			done++
		}
	}
	total := inTok + outTok
	return Metrics{
		Mode:                 ModeCoroutine,
		TaskName:             task.Name,
		InputTokens:          inTok,
		OutputTokens:         outTok,
		TotalTokens:          total,
		ModelCalls:           calls,
		CompletedSubtasks:    done,
		TotalSubtasks:        len(task.Subtasks),
		LatencyMs:            time.Since(start).Milliseconds(),
		ContextDuplication:   0.0,
		TokensPerSuccessTask: float64(total) / float64(max1(done)),
	}, nil
}

func max1(v int) int {
	if v < 1 {
		return 1
	}
	return v
}
