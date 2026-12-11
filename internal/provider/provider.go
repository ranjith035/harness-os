package provider

import (
	"context"
	"fmt"
	"sync"
)

// Role represents a normalized conversation participant role.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is a model-independent chat message.
type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ToolSpec defines a structured tool available to a model.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall represents a model-requested tool invocation.
type ToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// ModelCapabilities describes what a provider/model supports.
type ModelCapabilities struct {
	MaxContextTokens int  `json:"max_context_tokens"`
	SupportsTools    bool `json:"supports_tools"`
	SupportsStream   bool `json:"supports_stream"`
	Local            bool `json:"local"`
}

// Usage captures normalized token consumption.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// CompletionRequest is a model-agnostic inference request.
type CompletionRequest struct {
	Model       string     `json:"model"`
	Messages    []Message  `json:"messages"`
	Tools       []ToolSpec `json:"tools,omitempty"`
	MaxTokens   int        `json:"max_tokens,omitempty"`
	Temperature float64    `json:"temperature,omitempty"`
}

// CompletionResponse is a model-agnostic inference response.
type CompletionResponse struct {
	Provider     string     `json:"provider"`
	Model        string     `json:"model"`
	Content      string     `json:"content"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	Usage        Usage      `json:"usage"`
	FinishReason string     `json:"finish_reason"`
}

// StreamEvent represents a streaming chunk or final completed response.
type StreamEvent struct {
	Delta    string
	Done     bool
	Usage    *Usage
	Response *CompletionResponse
	Err      error
}

// Provider is the model-independent abstraction implemented by all LLM backends.
type Provider interface {
	Name() string
	Capabilities() ModelCapabilities
	Complete(ctx context.Context, req CompletionRequest) (*CompletionResponse, error)
	Stream(ctx context.Context, req CompletionRequest) (<-chan StreamEvent, error)
}

// TaskTier guides the ModelRouter in selecting an appropriate model.
type TaskTier string

const (
	TierPrimaryReasoning TaskTier = "primary_reasoning"
	TierFastExtraction   TaskTier = "fast_extraction"
	TierSecurityReview   TaskTier = "security_review"
	TierLocalOffline     TaskTier = "local_offline"
)

// RouteTarget pairs a registered provider name with a specific model ID.
type RouteTarget struct {
	Provider string
	Model    string
}

// ModelRouter selects an appropriate provider and model for each task tier.
type ModelRouter struct {
	mu        sync.RWMutex
	providers map[string]Provider
	routes    map[TaskTier]RouteTarget
	fallback  RouteTarget
}

// NewModelRouter creates a new ModelRouter.
func NewModelRouter() *ModelRouter {
	return &ModelRouter{
		providers: make(map[string]Provider),
		routes:    make(map[TaskTier]RouteTarget),
	}
}

func (r *ModelRouter) Register(p Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[p.Name()] = p
	if r.fallback.Provider == "" {
		r.fallback = RouteTarget{Provider: p.Name(), Model: "default"}
	}
}

func (r *ModelRouter) SetRoute(tier TaskTier, target RouteTarget) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routes[tier] = target
}

func (r *ModelRouter) SetFallback(target RouteTarget) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fallback = target
}

func (r *ModelRouter) Resolve(tier TaskTier) (Provider, string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	target, ok := r.routes[tier]
	if !ok {
		target = r.fallback
	}
	p, exists := r.providers[target.Provider]
	if !exists {
		return nil, "", fmt.Errorf("provider %q not registered for tier %q", target.Provider, tier)
	}
	return p, target.Model, nil
}
