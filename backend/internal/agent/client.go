package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/genai"
)

const (
	// ModelFlashLite is used for fast dual-mode trip importing.
	ModelFlashLite = "gemini-3.5-flash-lite"
	// ModelFlash is used for constrained multi-option rescue selection.
	ModelFlash = "gemini-3.8-flash"
)

var (
	// ErrGeminiNotConfigured indicates GEMINI_API_KEY is missing.
	ErrGeminiNotConfigured = errors.New("gemini API key is not configured")
	// ErrRateLimited indicates the upstream model returned HTTP 429 / RESOURCE_EXHAUSTED.
	ErrRateLimited = errors.New("upstream model rate limited")
)

// StructuredGenerator abstracts Gemini structured JSON generation for testability.
type StructuredGenerator interface {
	GenerateJSON(ctx context.Context, model, systemPrompt, userPrompt string, schema *genai.Schema) ([]byte, error)
}

// GeminiClient wraps the official Google GenAI Go SDK.
type GeminiClient struct {
	client *genai.Client
}

// NewGeminiClient initializes a Gemini API client using GEMINI_API_KEY.
func NewGeminiClient(ctx context.Context, apiKey string) (*GeminiClient, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, ErrGeminiNotConfigured
	}
	c, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  key,
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		return nil, fmt.Errorf("create genai client: %w", err)
	}
	return &GeminiClient{client: c}, nil
}

// GenerateJSON invokes a Gemini model with strict ResponseSchema JSON output.
func (g *GeminiClient) GenerateJSON(ctx context.Context, model, systemPrompt, userPrompt string, schema *genai.Schema) ([]byte, error) {
	if g == nil || g.client == nil {
		return nil, ErrGeminiNotConfigured
	}

	cfg := &genai.GenerateContentConfig{
		ResponseMIMEType: "application/json",
		ResponseSchema:   schema,
		SystemInstruction: &genai.Content{
			Parts: []*genai.Part{{Text: systemPrompt}},
		},
	}

	resp, err := g.client.Models.GenerateContent(ctx, model, genai.Text(userPrompt), cfg)
	if err != nil {
		if isRateLimitErr(err) {
			return nil, fmt.Errorf("%w: %v", ErrRateLimited, err)
		}
		return nil, fmt.Errorf("gemini generate content: %w", err)
	}

	text := strings.TrimSpace(resp.Text())
	if text == "" {
		return nil, errors.New("gemini returned empty response")
	}
	return []byte(text), nil
}

func isRateLimitErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "429") || strings.Contains(msg, "resource_exhausted") || strings.Contains(msg, "rate limit")
}
