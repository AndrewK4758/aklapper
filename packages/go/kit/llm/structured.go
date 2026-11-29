package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultStructuredMaxTokens provides headroom for Gemini 3.8 Flash thinkingLevel=LOW
	// while callers enforce tighter visible word/character limits on parsed JSON fields.
	DefaultStructuredMaxTokens = 640

	// DefaultContactEmailVertexTimeout bounds unary structured-JSON calls to Vertex AI.
	DefaultContactEmailVertexTimeout = 12 * time.Second

	// DefaultContactEmailLocalTimeout allows cold model loads on local llama-swap (:11434).
	DefaultContactEmailLocalTimeout = 60 * time.Second
)

// ChatStructuredRequest configures a unary structured-JSON completion call.
type ChatStructuredRequest struct {
	Messages       []ChatMessage
	MaxTokens      int
	Temperature    *float64
	ResponseSchema *JSONSchema
}

// StructuredProvider is implemented by providers that support native JSON-schema responses.
type StructuredProvider interface {
	ChatStructured(ctx context.Context, req ChatStructuredRequest) (Completion, error)
}

// ResolveProviderTimeout selects the Vertex or local timeout budget based on provider type.
func ResolveProviderTimeout(p Provider, vertexTimeout, localTimeout time.Duration) time.Duration {
	if vertexTimeout <= 0 {
		vertexTimeout = DefaultContactEmailVertexTimeout
	}
	if localTimeout <= 0 {
		localTimeout = DefaultContactEmailLocalTimeout
	}
	if _, isVertex := p.(*VertexClient); isVertex {
		return vertexTimeout
	}
	return localTimeout
}

// ResolveProviderTimeoutFromEnv parses decoupled millisecond env overrides for Vertex vs local providers.
func ResolveProviderTimeoutFromEnv(
	p Provider,
	vertexEnvKey string,
	vertexDefault time.Duration,
	localEnvKey string,
	localDefault time.Duration,
) time.Duration {
	vertexTimeout := parseMillisEnv(vertexEnvKey, vertexDefault)
	localTimeout := parseMillisEnv(localEnvKey, localDefault)
	return ResolveProviderTimeout(p, vertexTimeout, localTimeout)
}

func parseMillisEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms <= 0 {
		return fallback
	}
	return time.Duration(ms) * time.Millisecond
}

// ChatStructured dispatches a unary structured-JSON chat request across supported providers.
func ChatStructured(ctx context.Context, p Provider, req ChatStructuredRequest) (Completion, error) {
	if p == nil {
		return Completion{}, errors.New("llm provider is required")
	}
	if req.ResponseSchema != nil {
		if err := req.ResponseSchema.Validate(); err != nil {
			return Completion{}, err
		}
	}
	if sp, ok := p.(StructuredProvider); ok {
		return sp.ChatStructured(ctx, req)
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultStructuredMaxTokens
	}
	return p.Chat(ctx, req.Messages, maxTokens)
}

// ChatStructured executes a Vertex AI :generateContent request with responseSchema enforcement.
func (v *VertexClient) ChatStructured(ctx context.Context, req ChatStructuredRequest) (Completion, error) {
	if strings.TrimSpace(v.ProjectID) == "" {
		return Completion{}, errors.New("vertex ai provider requires GCP_PROJECT_ID")
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultStructuredMaxTokens
	}
	model := strings.TrimSpace(v.Model)
	if model == "" {
		model = DefaultVertexModel
	}
	loc := normalizeVertexLocation(v.Location)

	payload, err := buildVertexGeneratePayload(
		model,
		req.Messages,
		maxTokens,
		req.Temperature,
		v.ThinkingLevel,
		v.ThinkingBudget,
		false,
		req.ResponseSchema,
	)
	if err != nil {
		return Completion{}, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Completion{}, err
	}
	token, err := v.resolveAccessToken(ctx)
	if err != nil {
		return Completion{}, err
	}

	endpoint := fmt.Sprintf(
		"%s/v1/projects/%s/locations/%s/publishers/google/models/%s:generateContent",
		v.endpointBase(),
		v.ProjectID,
		loc,
		model,
	)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Completion{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)

	res, err := v.httpClient().Do(httpReq)
	if err != nil {
		return Completion{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		logLLMSeam("BOUNDARY_FAULT", "llm.vertex.upstream_http_error", map[string]any{
			"action":   "generateContentStructured",
			"status":   res.StatusCode,
			"model":    model,
			"location": loc,
		})
		return Completion{}, fmt.Errorf("vertex ai structured generateContent failed with status %d", res.StatusCode)
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []vertexPart `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
			TotalTokenCount      int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.NewDecoder(res.Body).Decode(&parsed); err != nil {
		return Completion{}, err
	}
	if len(parsed.Candidates) == 0 {
		return Completion{}, errors.New("vertex ai returned zero candidates")
	}

	text := strings.TrimSpace(extractVertexNonThoughtText(parsed.Candidates[0].Content.Parts))
	if text == "" {
		return Completion{}, errors.New("vertex ai returned empty structured content")
	}
	tokens := parsed.UsageMetadata.TotalTokenCount
	if tokens == 0 {
		tokens = parsed.UsageMetadata.PromptTokenCount + parsed.UsageMetadata.CandidatesTokenCount
	}
	return Completion{
		Text:       text,
		TokensUsed: tokens,
		Model:      model,
	}, nil
}

// ChatStructured executes an OpenAI-compatible /chat/completions request with strict json_schema format.
func (c *LocalClient) ChatStructured(ctx context.Context, req ChatStructuredRequest) (Completion, error) {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultStructuredMaxTokens
	}
	model := strings.TrimSpace(c.ChatModel)
	if model == "" {
		model = DefaultLocalChatModel
	}
	temp := 0.2
	if req.Temperature != nil {
		temp = *req.Temperature
	}

	payload := map[string]any{
		"model":       model,
		"messages":    req.Messages,
		"max_tokens":  maxTokens,
		"temperature": temp,
	}
	if req.ResponseSchema != nil {
		rf, err := req.ResponseSchema.ToOpenAIResponseFormat()
		if err != nil {
			return Completion{}, err
		}
		payload["response_format"] = rf
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return Completion{}, err
	}
	endpoint := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Completion{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	res, err := c.httpClient().Do(httpReq)
	if err != nil {
		return Completion{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		return Completion{}, fmt.Errorf("local llm structured chat failed with status %d", res.StatusCode)
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(res.Body).Decode(&parsed); err != nil {
		return Completion{}, err
	}
	if len(parsed.Choices) == 0 {
		return Completion{}, errors.New("local llm returned zero choices")
	}
	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		return Completion{}, errors.New("local llm returned empty structured content")
	}
	return Completion{
		Text:       content,
		TokensUsed: parsed.Usage.TotalTokens,
		Model:      model,
	}, nil
}
