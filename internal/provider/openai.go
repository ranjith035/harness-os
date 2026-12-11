package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAICompatProvider implements Provider for OpenAI, Qwen/DashScope, Ollama, vLLM, and compatible APIs.
type OpenAICompatProvider struct {
	name    string
	baseURL string
	apiKey  string
	client  *http.Client
	caps    ModelCapabilities
}

func NewOpenAICompatProvider(name, baseURL, apiKey string, local bool) *OpenAICompatProvider {
	timeout := 2 * time.Minute
	if local {
		timeout = 5 * time.Minute
	}
	return &OpenAICompatProvider{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		client:  &http.Client{Timeout: timeout},
		caps: ModelCapabilities{
			MaxContextTokens: 128000,
			SupportsTools:    true,
			SupportsStream:   true,
			Local:            local,
		},
	}
}

func (p *OpenAICompatProvider) Name() string                    { return p.name }
func (p *OpenAICompatProvider) Capabilities() ModelCapabilities { return p.caps }

func marshalOpenAIMessages(msgs []Message) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		item := map[string]any{
			"role":    string(m.Role),
			"content": m.Content,
		}
		if m.Name != "" {
			item["name"] = m.Name
		}
		if m.ToolCallID != "" {
			item["tool_call_id"] = m.ToolCallID
		}
		if len(m.ToolCalls) > 0 {
			tcs := make([]map[string]any, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				argsBytes, _ := json.Marshal(tc.Arguments)
				if tc.Arguments == nil {
					argsBytes = []byte("{}")
				}
				tcs = append(tcs, map[string]any{
					"id":   tc.ID,
					"type": "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": string(argsBytes),
					},
				})
			}
			item["tool_calls"] = tcs
		}
		out = append(out, item)
	}
	return out
}

func (p *OpenAICompatProvider) Complete(ctx context.Context, req CompletionRequest) (*CompletionResponse, error) {
	payload := map[string]any{
		"model":    req.Model,
		"messages": marshalOpenAIMessages(req.Messages),
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	}
	if req.Temperature > 0 {
		payload["temperature"] = req.Temperature
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  t.Parameters,
				},
			})
		}
		payload["tools"] = tools
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%s request failed: %w", p.name, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s status %d: %s", p.name, resp.StatusCode, string(raw))
	}

	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode %s response: %w", p.name, err)
	}
	out := &CompletionResponse{
		Provider: p.name,
		Model:    parsed.Model,
		Usage: Usage{
			InputTokens:  parsed.Usage.PromptTokens,
			OutputTokens: parsed.Usage.CompletionTokens,
		},
	}
	if len(parsed.Choices) > 0 {
		ch := parsed.Choices[0]
		out.Content = ch.Message.Content
		out.FinishReason = ch.FinishReason
		for _, tc := range ch.Message.ToolCalls {
			var args map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: args,
			})
		}
	}
	return out, nil
}

func (p *OpenAICompatProvider) Stream(ctx context.Context, req CompletionRequest) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent, 32)
	payload := map[string]any{
		"model":          req.Model,
		"messages":       marshalOpenAIMessages(req.Messages),
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	}
	if req.Temperature > 0 {
		payload["temperature"] = req.Temperature
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  t.Parameters,
				},
			})
		}
		payload["tools"] = tools
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	go func() {
		defer close(ch)
		resp, err := p.client.Do(httpReq)
		if err != nil {
			ch <- StreamEvent{Err: fmt.Errorf("%s stream failed: %w", p.name, err), Done: true}
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode >= 300 {
			raw, _ := io.ReadAll(resp.Body)
			ch <- StreamEvent{Err: fmt.Errorf("%s status %d: %s", p.name, resp.StatusCode, string(raw)), Done: true}
			return
		}

		var fullText strings.Builder
		type tcAcc struct {
			id   string
			name string
			args strings.Builder
		}
		toolAcc := make(map[int]*tcAcc)
		var finalUsage Usage
		var finishReason string
		modelName := req.Model

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				break
			}
			var chunk struct {
				Model   string `json:"model"`
				Choices []struct {
					FinishReason string `json:"finish_reason"`
					Delta        struct {
						Content   string `json:"content"`
						ToolCalls []struct {
							Index    int    `json:"index"`
							ID       string `json:"id"`
							Function struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
						} `json:"tool_calls"`
					} `json:"delta"`
				} `json:"choices"`
				Usage *struct {
					PromptTokens     int `json:"prompt_tokens"`
					CompletionTokens int `json:"completion_tokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				continue
			}
			if chunk.Model != "" {
				modelName = chunk.Model
			}
			if chunk.Usage != nil {
				finalUsage.InputTokens = chunk.Usage.PromptTokens
				finalUsage.OutputTokens = chunk.Usage.CompletionTokens
			}
			if len(chunk.Choices) > 0 {
				c := chunk.Choices[0]
				if c.FinishReason != "" {
					finishReason = c.FinishReason
				}
				if c.Delta.Content != "" {
					fullText.WriteString(c.Delta.Content)
					ch <- StreamEvent{Delta: c.Delta.Content}
				}
				for _, tc := range c.Delta.ToolCalls {
					acc, ok := toolAcc[tc.Index]
					if !ok {
						acc = &tcAcc{}
						toolAcc[tc.Index] = acc
					}
					if tc.ID != "" {
						acc.id = tc.ID
					}
					if tc.Function.Name != "" {
						acc.name = tc.Function.Name
					}
					if tc.Function.Arguments != "" {
						acc.args.WriteString(tc.Function.Arguments)
					}
				}
			}
		}
		if err := scanner.Err(); err != nil {
			ch <- StreamEvent{Err: err, Done: true}
			return
		}

		outResp := &CompletionResponse{
			Provider:     p.name,
			Model:        modelName,
			Content:      fullText.String(),
			Usage:        finalUsage,
			FinishReason: finishReason,
		}
		if outResp.Usage.InputTokens == 0 {
			outResp.Usage.InputTokens = EstimateMessagesTokens(req.Messages)
		}
		if outResp.Usage.OutputTokens == 0 {
			outResp.Usage.OutputTokens = EstimateTokens(outResp.Content)
		}
		for i := 0; i < len(toolAcc); i++ {
			acc := toolAcc[i]
			if acc == nil {
				continue
			}
			var args map[string]any
			_ = json.Unmarshal([]byte(acc.args.String()), &args)
			outResp.ToolCalls = append(outResp.ToolCalls, ToolCall{
				ID:        acc.id,
				Name:      acc.name,
				Arguments: args,
			})
		}
		u := outResp.Usage
		ch <- StreamEvent{Done: true, Usage: &u, Response: outResp}
	}()
	return ch, nil
}
