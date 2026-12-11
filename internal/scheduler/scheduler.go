package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	contextcompiler "github.com/ranji/harness/internal/context"
	"github.com/ranji/harness/internal/governor"
	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/store"
)

// CoroutineSpec defines an independent unit of work executed by the scheduler.
type CoroutineSpec struct {
	ID           string
	TaskID       string
	Prompt       string
	Tier         provider.TaskTier
	BlackboardKey string
}

// CoroutineResult captures the outcome of a single coroutine execution.
type CoroutineResult struct {
	CoroutineID string
	TaskID      string
	Output      string
	InputTokens int
	OutputTokens int
	ModelCalls  int
	Err         error
}

// Scheduler coordinates multiple coroutines using one primary reasoning engine
// and a shared SQLite blackboard, invoking secondary models only when needed.
type Scheduler struct {
	store    *store.Store
	router   *provider.ModelRouter
	compiler *contextcompiler.Compiler
	governor *governor.Governor
}

func NewScheduler(st *store.Store, router *provider.ModelRouter, comp *contextcompiler.Compiler, gov *governor.Governor) *Scheduler {
	return &Scheduler{
		store:    st,
		router:   router,
		compiler: comp,
		governor: gov,
	}
}

// RunBatch executes a set of coroutines concurrently while sharing state through SQLite.
func (s *Scheduler) RunBatch(ctx context.Context, sessionID string, specs []CoroutineSpec) ([]CoroutineResult, error) {
	results := make([]CoroutineResult, len(specs))
	var wg sync.WaitGroup

	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, spec CoroutineSpec) {
			defer wg.Done()
			results[idx] = s.runOne(ctx, sessionID, spec)
		}(i, sp)
	}
	wg.Wait()
	return results, nil
}

func (s *Scheduler) runOne(ctx context.Context, sessionID string, spec CoroutineSpec) CoroutineResult {
	res := CoroutineResult{
		CoroutineID: spec.ID,
		TaskID:      spec.TaskID,
	}

	if spec.TaskID != "" {
		_ = s.store.UpdateTaskStatus(ctx, spec.TaskID, "running", "{}")
	}

	compiled, err := s.compiler.Compile(ctx, contextcompiler.CompileRequest{
		SessionID: sessionID,
		TaskID:    spec.TaskID,
		Query:     spec.Prompt,
		MaxTokens: 3000,
	})
	if err != nil {
		res.Err = err
		return res
	}

	msgs := append([]provider.Message{}, compiled.Messages...)
	msgs = append(msgs, provider.Message{
		Role:    provider.RoleUser,
		Content: spec.Prompt,
	})

	planned := provider.EstimateMessagesTokens(msgs)
	if err := s.governor.CheckAllow(ctx, sessionID, spec.TaskID, planned); err != nil {
		res.Err = err
		if spec.TaskID != "" {
			_ = s.store.UpdateTaskStatus(ctx, spec.TaskID, "failed", fmt.Sprintf(`{"error":%q}`, err.Error()))
		}
		return res
	}

	tier := spec.Tier
	if tier == "" {
		tier = provider.TierPrimaryReasoning
	}
	prov, model, err := s.router.Resolve(tier)
	if err != nil {
		res.Err = err
		return res
	}

	start := time.Now()
	resp, err := prov.Complete(ctx, provider.CompletionRequest{
		Model:    model,
		Messages: msgs,
	})
	latency := time.Since(start).Milliseconds()
	if err != nil {
		res.Err = err
		if spec.TaskID != "" {
			_ = s.store.UpdateTaskStatus(ctx, spec.TaskID, "failed", fmt.Sprintf(`{"error":%q}`, err.Error()))
		}
		return res
	}

	res.Output = resp.Content
	res.InputTokens = resp.Usage.InputTokens
	res.OutputTokens = resp.Usage.OutputTokens
	res.ModelCalls = 1

	_ = s.governor.RecordUsage(ctx, sessionID, spec.TaskID, spec.ID, resp.Provider, resp.Model, resp.Usage.InputTokens, resp.Usage.OutputTokens, latency)

	bbKey := spec.BlackboardKey
	if bbKey == "" {
		bbKey = "result." + spec.ID
	}
	valJSON, _ := json.Marshal(map[string]string{"output": resp.Content})
	_, _ = s.store.PostBlackboard(ctx, store.BlackboardEntry{
		SessionID:       sessionID,
		TaskID:          spec.TaskID,
		AuthorCoroutine: spec.ID,
		Kind:            "artifact",
		Key:             bbKey,
		ValueJSON:       string(valJSON),
	})

	if spec.TaskID != "" {
		_ = s.store.UpdateTaskStatus(ctx, spec.TaskID, "completed", string(valJSON))
	}
	return res
}
