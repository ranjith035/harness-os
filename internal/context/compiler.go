package contextcompiler

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/store"
)

// CompileRequest specifies what context a coroutine/task needs.
type CompileRequest struct {
	SessionID   string
	TaskID      string
	Query       string
	MaxTokens   int
	MemoryLimit int
}

// CompiledContext is the minimal, deduplicated context packet sent to a model.
type CompiledContext struct {
	Messages       []provider.Message
	EstimatedToken int
	IncludedKeys   []string
	SkippedDupes   int
}

// Compiler builds minimal, delta-only context from SQLite FTS5 memory and the shared blackboard.
type Compiler struct {
	store     *store.Store
	mu        sync.Mutex
	delivered map[string]map[string]string // sessionID -> key -> contentHash/version
}

func NewCompiler(st *store.Store) *Compiler {
	return &Compiler{
		store:     st,
		delivered: make(map[string]map[string]string),
	}
}

// ResetSession clears delta-tracking for a session (e.g., on full compaction).
func (c *Compiler) ResetSession(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.delivered, sessionID)
}

func (c *Compiler) Compile(ctx context.Context, req CompileRequest) (*CompiledContext, error) {
	if req.MaxTokens <= 0 {
		req.MaxTokens = 4000
	}
	if req.MemoryLimit <= 0 {
		req.MemoryLimit = 6
	}

	c.mu.Lock()
	seen, ok := c.delivered[req.SessionID]
	if !ok {
		seen = make(map[string]string)
		c.delivered[req.SessionID] = seen
	}
	c.mu.Unlock()

	var sections []string
	var included []string
	skipped := 0
	usedTokens := 0

	// 1. Active task context
	if req.TaskID != "" {
		t, err := c.store.GetTask(ctx, req.TaskID)
		if err == nil {
			block := fmt.Sprintf("[TASK %s | status=%s | budget=%d/%d]\n%s\n%s",
				t.ID, t.Status, t.TokensUsed, t.TokenBudget, t.Title, t.Description)
			tok := provider.EstimateTokens(block)
			if usedTokens+tok <= req.MaxTokens {
				sections = append(sections, block)
				usedTokens += tok
				included = append(included, "task:"+t.ID)
			}
		}
	}

	// 2. Shared blackboard deltas
	bbEntries, err := c.store.ListBlackboard(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	for _, e := range bbEntries {
		bbKey := "bb:" + e.Key
		verTag := fmt.Sprintf("v%d", e.Version)
		c.mu.Lock()
		prev := seen[bbKey]
		c.mu.Unlock()
		if prev == verTag {
			skipped++
			continue
		}
		line := fmt.Sprintf("[BLACKBOARD %s v%d by %s (%s)] %s", e.Key, e.Version, e.AuthorCoroutine, e.Kind, e.ValueJSON)
		tok := provider.EstimateTokens(line)
		if usedTokens+tok > req.MaxTokens {
			break
		}
		sections = append(sections, line)
		usedTokens += tok
		included = append(included, bbKey)
		c.mu.Lock()
		seen[bbKey] = verTag
		c.mu.Unlock()
	}

	// 3. FTS5-ranked memory slices
	if req.Query != "" {
		mems, err := c.store.SearchMemory(ctx, req.SessionID, req.Query, req.MemoryLimit)
		if err != nil {
			return nil, err
		}
		for _, m := range mems {
			mKey := "mem:" + m.ID
			c.mu.Lock()
			prev := seen[mKey]
			c.mu.Unlock()
			if prev == m.ContentHash {
				skipped++
				continue
			}
			block := fmt.Sprintf("[MEMORY %s: %s]\n%s", m.Kind, m.Title, m.Body)
			tok := provider.EstimateTokens(block)
			if usedTokens+tok > req.MaxTokens {
				break
			}
			sections = append(sections, block)
			usedTokens += tok
			included = append(included, mKey)
			c.mu.Lock()
			seen[mKey] = m.ContentHash
			c.mu.Unlock()
		}
	}

	var msgs []provider.Message
	if len(sections) > 0 {
		msgs = append(msgs, provider.Message{
			Role:    provider.RoleSystem,
			Content: "Compiled harness state:\n" + strings.Join(sections, "\n\n"),
		})
	}
	return &CompiledContext{
		Messages:       msgs,
		EstimatedToken: usedTokens,
		IncludedKeys:   included,
		SkippedDupes:   skipped,
	}, nil
}
