package provider

import (
	"context"
	"strings"
	"sync"
)

// MockHandler generates deterministic responses for tests and benchmarks.
type MockHandler func(ctx context.Context, req CompletionRequest) (*CompletionResponse, error)

// MockProvider is a deterministic, zero-network Provider implementation.
type MockProvider struct {
	name    string
	caps    ModelCapabilities
	mu      sync.Mutex
	calls   []CompletionRequest
	handler MockHandler
}

func NewMockProvider(name string, handler MockHandler) *MockProvider {
	if name == "" {
		name = "mock"
	}
	return &MockProvider{
		name: name,
		caps: ModelCapabilities{
			MaxContextTokens: 128000,
			SupportsTools:    true,
			SupportsStream:   true,
			Local:            true,
		},
		handler: handler,
	}
}

func (m *MockProvider) Name() string { return m.name }

func (m *MockProvider) Capabilities() ModelCapabilities { return m.caps }

func (m *MockProvider) Calls() []CompletionRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]CompletionRequest, len(m.calls))
	copy(out, m.calls)
	return out
}

func (m *MockProvider) Complete(ctx context.Context, req CompletionRequest) (*CompletionResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, req)
	m.mu.Unlock()

	if m.handler != nil {
		return m.handler(ctx, req)
	}

	inTok := EstimateMessagesTokens(req.Messages)
	outText := "mock response"
	if len(req.Messages) > 0 {
		last := req.Messages[len(req.Messages)-1].Content
		if len(last) > 40 {
			last = last[:40]
		}
		outText = "ack: " + strings.TrimSpace(last)
	}
	return &CompletionResponse{
		Provider:     m.name,
		Model:        req.Model,
		Content:      outText,
		Usage:        Usage{InputTokens: inTok, OutputTokens: EstimateTokens(outText)},
		FinishReason: "stop",
	}, nil
}

func (m *MockProvider) Stream(ctx context.Context, req CompletionRequest) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent, 2)
	resp, err := m.Complete(ctx, req)
	if err != nil {
		ch <- StreamEvent{Err: err, Done: true}
		close(ch)
		return ch, nil
	}
	ch <- StreamEvent{Delta: resp.Content}
	u := resp.Usage
	ch <- StreamEvent{Done: true, Usage: &u, Response: resp}
	close(ch)
	return ch, nil
}

// EstimateTokens provides a fast, deterministic token estimate (~4 chars/token).
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	n := (len(text) + 3) / 4
	if n < 1 {
		return 1
	}
	return n
}

// EstimateMessagesTokens estimates total input tokens across messages.
func EstimateMessagesTokens(msgs []Message) int {
	total := 0
	for _, m := range msgs {
		total += 4 + EstimateTokens(m.Content)
	}
	return total
}
