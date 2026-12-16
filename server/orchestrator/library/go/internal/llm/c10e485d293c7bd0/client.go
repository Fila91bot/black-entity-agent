package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"aicoder/internal/config"
	"aicoder/internal/secrets"
)

// HTTPClient je OpenAI-compatible klijent: POST <base>/chat/completions.
type HTTPClient struct {
	cfg  config.Config
	http *http.Client
}

// NewHTTPClient stvara HTTP klijent; httpClient smije biti nil (tada se koristi cfg.Timeout).
func NewHTTPClient(cfg config.Config, httpClient *http.Client) *HTTPClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: cfg.Timeout}
	}
	return &HTTPClient{cfg: cfg, http: httpClient}
}

// New bira implementaciju prema cfg.Provider ("openai" ili "mock").
func New(cfg config.Config, httpClient *http.Client) (Client, error) {
	switch strings.ToLower(cfg.Provider) {
	case config.ProviderMock:
		return NewMock(), nil
	case config.ProviderOpenAI, "":
		return NewHTTPClient(cfg, httpClient), nil
	default:
		return nil, fmt.Errorf("nepodržan provider %q (dozvoljeno: %s, %s)", cfg.Provider, config.ProviderOpenAI, config.ProviderMock)
	}
}

type chatResponse struct {
	Choices []struct {
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// Chat šalje zahtjev modelu i vraća poruku asistenta (tekst i/ili tool_calls).
func (c *HTTPClient) Chat(ctx context.Context, req ChatRequest) (Message, error) {
	if req.Model == "" {
		req.Model = c.cfg.Model
	}
	if req.MaxTokens == 0 {
		req.MaxTokens = c.cfg.MaxTokens
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Message{}, fmt.Errorf("serijalizacija LLM zahtjeva: %w", err)
	}
	endpoint := strings.TrimRight(c.cfg.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Message{}, fmt.Errorf("neispravan LLM upit: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range c.cfg.ExtraHeaders {
		httpReq.Header.Set(k, v)
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return Message{}, fmt.Errorf("LLM poziv nije uspio: %s", secrets.Redact(err.Error()))
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return Message{}, fmt.Errorf("čitanje LLM odgovora: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Message{}, fmt.Errorf("LLM API greška (HTTP %d): %s", resp.StatusCode, bodySnippet(respBody))
	}
	var parsed chatResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Message{}, fmt.Errorf("neispravan JSON LLM odgovora: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return Message{}, fmt.Errorf("LLM API greška: %s", secrets.Redact(parsed.Error.Message))
	}
	if len(parsed.Choices) == 0 {
		return Message{}, fmt.Errorf("LLM odgovor nema nijedan choice")
	}
	msg := parsed.Choices[0].Message
	if msg.Role == "" {
		msg.Role = RoleAssistant
	}
	return msg, nil
}

// bodySnippet vraća skraćeni i redaktirani isječak tijela odgovora za poruku greške.
func bodySnippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return secrets.Redact(s)
}
