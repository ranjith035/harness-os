package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// GeminiProvider implements Provider for Google Gemini Generative Language API.
type GeminiProvider struct {
	baseURL string
	apiKey  string
	client  *http.Client
	caps    ModelCapabilities
}

func NewGeminiProvider(apiKey string) *GeminiProvider {
	return &GeminiProvider{
		baseURL: "https://generativelanguage.googleapis.com/v1beta",
		apiKey:  apiKey,
		client:  &http.Client{Timeout: 90 * time.Second},
		caps: ModelCapabilities{
			MaxContextTokens: 1000000,
			SupportsTools:    true,
			SupportsStream:   false,
		},
	}
}

func (p *GeminiProvider) Name() string                    { return "gemini" }
func (p *GeminiProvider) Capabilities() ModelCapabilities { return p.caps }

func (p *GeminiProvider) Complete(ctx context.Context, req CompletionRequest) (*CompletionResponse, error) {
	var systemParts []string
	var contents []map[string]any
	for _, m := range req.Messages {
		if m.Role == RoleSystem {
			systemParts = append(systemParts, m.Content)
			continue
		}
		role := "user"
		if m.Role == RoleAssistant {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role": role,
			"parts": []map[string]any{
				{"text": m.Content},
			},
		})
	}

	payload := map[string]any{
		"contents": contents,
	}
	if len(systemParts) > 0 {
		payload["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(systemParts, "\n\n")}},
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/models/%s:generateContent?key=%s", p.baseURL, req.Model, p.apiKey)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("gemini request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("gemini status %d: %s", resp.StatusCode, string(raw))
	}

	var parsed struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}

	out := &CompletionResponse{
		Provider: "gemini",
		Model:    req.Model,
		Usage: Usage{
			InputTokens:  parsed.UsageMetadata.PromptTokenCount,
			OutputTokens: parsed.UsageMetadata.CandidatesTokenCount,
		},
	}
	if len(parsed.Candidates) > 0 {
		c := parsed.Candidates[0]
		out.FinishReason = c.FinishReason
		var texts []string
		for _, pt := range c.Content.Parts {
			if pt.Text != "" {
				texts = append(texts, pt.Text)
			}
		}
		out.Content = strings.Join(texts, "\n")
	}
	return out, nil
}

func (p *GeminiProvider) Stream(ctx context.Context, req CompletionRequest) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent, 2)
	resp, err := p.Complete(ctx, req)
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
