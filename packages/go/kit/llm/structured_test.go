package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func thankYouTestSchema() *JSONSchema {
	return &JSONSchema{
		Name: "contact_thank_you",
		Type: "object",
		Properties: map[string]*JSONSchema{
			"subject": {Type: "string"},
			"paragraphs": {
				Type:  "array",
				Items: &JSONSchema{Type: "string"},
			},
		},
		Required: []string{"subject", "paragraphs"},
	}
}

func TestChatStructuredVertexPayloadAndResponse(t *testing.T) {
	var capturedBody map[string]any
	var capturedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
			t.Errorf("decode vertex request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{
				"content": {
					"parts": [
						{"text": "internal reasoning", "thought": true},
						{"text": "{\"subject\":\"Thanks for reaching out\",\"paragraphs\":[\"Paragraph one.\",\"Paragraph two.\"]}"}
					]
				}
			}],
			"usageMetadata": {"promptTokenCount": 42, "candidatesTokenCount": 31, "totalTokenCount": 73}
		}`))
	}))
	defer srv.Close()

	client := &VertexClient{
		ProjectID:       "test-proj",
		Location:        "global",
		Model:           DefaultVertexModel,
		ThinkingLevel:   DefaultVertexThinkingLevel,
		AccessToken:     "test-token",
		EndpointBaseURL: srv.URL,
		HTTPClient:      srv.Client(),
	}

	comp, err := ChatStructured(context.Background(), client, ChatStructuredRequest{
		Messages: []ChatMessage{
			{Role: "system", Content: "Return JSON only."},
			{Role: "user", Content: "Draft a thank-you note."},
		},
		ResponseSchema: thankYouTestSchema(),
	})
	if err != nil {
		t.Fatalf("ChatStructured(VertexClient) failed: %v", err)
	}
	if !strings.HasSuffix(capturedPath, ":generateContent") {
		t.Fatalf("expected :generateContent path, got %q", capturedPath)
	}
	genCfg, ok := capturedBody["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("missing generationConfig in payload: %#v", capturedBody)
	}
	if got := int(genCfg["maxOutputTokens"].(float64)); got != DefaultStructuredMaxTokens {
		t.Fatalf("expected default maxOutputTokens=%d, got %d", DefaultStructuredMaxTokens, got)
	}
	if genCfg["responseMimeType"] != "application/json" {
		t.Fatalf("expected responseMimeType=application/json, got %#v", genCfg["responseMimeType"])
	}
	if _, ok := genCfg["responseSchema"].(map[string]any); !ok {
		t.Fatalf("expected responseSchema object in generationConfig, got %#v", genCfg["responseSchema"])
	}
	thinkingCfg, ok := genCfg["thinkingConfig"].(map[string]any)
	if !ok || thinkingCfg["thinkingLevel"] != "LOW" {
		t.Fatalf("expected thinkingConfig.thinkingLevel=LOW, got %#v", genCfg["thinkingConfig"])
	}
	var parsed struct {
		Subject    string   `json:"subject"`
		Paragraphs []string `json:"paragraphs"`
	}
	if err := json.Unmarshal([]byte(comp.Text), &parsed); err != nil {
		t.Fatalf("expected valid JSON text, got %q: %v", comp.Text, err)
	}
	if parsed.Subject != "Thanks for reaching out" || len(parsed.Paragraphs) != 2 {
		t.Fatalf("unexpected parsed response: %#v", parsed)
	}
	if comp.TokensUsed != 73 {
		t.Fatalf("expected TokensUsed=73, got %d", comp.TokensUsed)
	}
}

func TestChatStructuredLocalPayloadAndResponse(t *testing.T) {
	var capturedBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
			t.Errorf("decode local request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices": [{
				"message": {
					"content": "{\"subject\":\"Thank you for your note\",\"paragraphs\":[\"First paragraph.\",\"Second paragraph.\"]}"
				}
			}],
			"usage": {"total_tokens": 55}
		}`))
	}))
	defer srv.Close()

	client := &LocalClient{
		BaseURL:    srv.URL + "/v1",
		ChatModel:  "inference",
		HTTPClient: srv.Client(),
	}

	temp := 0.1
	comp, err := ChatStructured(context.Background(), client, ChatStructuredRequest{
		Messages: []ChatMessage{
			{Role: "system", Content: "Return JSON."},
			{Role: "user", Content: "Hello."},
		},
		Temperature:    &temp,
		ResponseSchema: thankYouTestSchema(),
	})
	if err != nil {
		t.Fatalf("ChatStructured(LocalClient) failed: %v", err)
	}
	if got := int(capturedBody["max_tokens"].(float64)); got != DefaultStructuredMaxTokens {
		t.Fatalf("expected max_tokens=%d, got %d", DefaultStructuredMaxTokens, got)
	}
	rf, ok := capturedBody["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_schema" {
		t.Fatalf("expected response_format.type=json_schema, got %#v", capturedBody["response_format"])
	}
	js, ok := rf["json_schema"].(map[string]any)
	if !ok || js["strict"] != true || js["name"] != "contact_thank_you" {
		t.Fatalf("expected strict json_schema named contact_thank_you, got %#v", rf["json_schema"])
	}
	if comp.TokensUsed != 55 || !strings.Contains(comp.Text, "Thank you for your note") {
		t.Fatalf("unexpected completion: %#v", comp)
	}
}

func TestChatStructuredRejectsInvalidSchemaAndNilProvider(t *testing.T) {
	if _, err := ChatStructured(context.Background(), nil, ChatStructuredRequest{}); err == nil {
		t.Fatal("expected error for nil provider")
	}
	invalid := &JSONSchema{Type: "unsupported"}
	client := &LocalClient{BaseURL: "http://127.0.0.1:1"}
	if _, err := ChatStructured(context.Background(), client, ChatStructuredRequest{
		Messages:       []ChatMessage{{Role: "user", Content: "hi"}},
		ResponseSchema: invalid,
	}); err == nil {
		t.Fatal("expected schema validation error")
	}
}

func TestResolveProviderTimeoutDecouplesVertexAndLocal(t *testing.T) {
	vertex := &VertexClient{}
	local := &LocalClient{}

	if got := ResolveProviderTimeout(vertex, 12*time.Second, 60*time.Second); got != 12*time.Second {
		t.Fatalf("expected 12s for VertexClient, got %v", got)
	}
	if got := ResolveProviderTimeout(local, 12*time.Second, 60*time.Second); got != 60*time.Second {
		t.Fatalf("expected 60s for LocalClient, got %v", got)
	}
}

func TestChatStructuredLiveLocalOffload(t *testing.T) {
	if os.Getenv("RUN_LIVE_LOCAL_LLM_TEST") != "1" {
		t.Skip("set RUN_LIVE_LOCAL_LLM_TEST=1 to verify live :11434 json_schema structured output")
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultContactEmailLocalTimeout)
	defer cancel()

	client := &LocalClient{
		BaseURL:   DefaultLocalBaseURL,
		ChatModel: DefaultLocalChatModel,
	}
	comp, err := ChatStructured(ctx, client, ChatStructuredRequest{
		Messages: []ChatMessage{
			{Role: "system", Content: "Respond immediately with a short JSON object containing subject and 2 brief plain-text thank-you paragraphs."},
			{Role: "user", Content: "Visitor Ada asked about Go microservices."},
		},
		MaxTokens:      1024,
		ResponseSchema: thankYouTestSchema(),
	})
	if err != nil {
		t.Fatalf("live :11434 ChatStructured failed: %v", err)
	}
	var parsed struct {
		Subject    string   `json:"subject"`
		Paragraphs []string `json:"paragraphs"`
	}
	if err := json.Unmarshal([]byte(comp.Text), &parsed); err != nil {
		t.Fatalf("live :11434 returned invalid JSON %q: %v", comp.Text, err)
	}
	if strings.TrimSpace(parsed.Subject) == "" || len(parsed.Paragraphs) == 0 {
		t.Fatalf("live :11434 returned empty structured fields: %#v", parsed)
	}
}
