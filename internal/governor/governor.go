package governor

import (
	"context"
	"fmt"
	"sync"

	"github.com/ranji/harness/internal/store"
)

// Budget defines token limits for a session and/or task.
type Budget struct {
	SessionMaxTokens int
	TaskMaxTokens    int
}

// Governor enforces token budgets and records usage into SQLite.
type Governor struct {
	store  *store.Store
	budget Budget
	mu     sync.Mutex
	totals map[string]int // sessionID -> total tokens used
}

func NewGovernor(st *store.Store, budget Budget) *Governor {
	return &Governor{
		store:  st,
		budget: budget,
		totals: make(map[string]int),
	}
}

// CheckAllow verifies whether a planned invocation fits within session and task budgets.
func (g *Governor) CheckAllow(ctx context.Context, sessionID, taskID string, plannedTokens int) error {
	g.mu.Lock()
	used := g.totals[sessionID]
	g.mu.Unlock()

	if g.budget.SessionMaxTokens > 0 && used+plannedTokens > g.budget.SessionMaxTokens {
		return fmt.Errorf("session token budget exceeded: used=%d planned=%d max=%d", used, plannedTokens, g.budget.SessionMaxTokens)
	}
	if taskID != "" {
		t, err := g.store.GetTask(ctx, taskID)
		if err == nil {
			limit := t.TokenBudget
			if limit <= 0 {
				limit = g.budget.TaskMaxTokens
			}
			if limit > 0 && t.TokensUsed+plannedTokens > limit {
				return fmt.Errorf("task %s token budget exceeded: used=%d planned=%d max=%d", taskID, t.TokensUsed, plannedTokens, limit)
			}
		}
	}
	return nil
}

// RecordUsage updates session and task token counters and logs an ExecutionEvent.
func (g *Governor) RecordUsage(ctx context.Context, sessionID, taskID, coroutineID, prov, model string, inputTok, outputTok int, latencyMs int64) error {
	total := inputTok + outputTok
	g.mu.Lock()
	g.totals[sessionID] += total
	g.mu.Unlock()

	if taskID != "" {
		if err := g.store.AddTaskTokens(ctx, taskID, total); err != nil {
			return err
		}
	}
	_, err := g.store.RecordEvent(ctx, store.ExecutionEvent{
		SessionID:    sessionID,
		TaskID:       taskID,
		CoroutineID:  coroutineID,
		EventType:    "model_call",
		Provider:     prov,
		Model:        model,
		InputTokens:  inputTok,
		OutputTokens: outputTok,
		LatencyMs:    latencyMs,
	})
	return err
}

func (g *Governor) SessionTokens(sessionID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.totals[sessionID]
}
