package interp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

type ollamaChatMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaChatOptions struct {
	Temperature float64 `json:"temperature"`
	NumPredict  int     `json:"num_predict"`
	NumCtx      int     `json:"num_ctx"`
}

type ollamaChatReq struct {
	Model     string            `json:"model"`
	Messages  []ollamaChatMsg   `json:"messages"`
	Think     bool              `json:"think"` // false — mandatory for qwen3-family
	Stream    bool              `json:"stream"`
	KeepAlive string            `json:"keep_alive"`
	Options   ollamaChatOptions `json:"options"`
}

// Interpret asks the local ollama model for a one-line interpretation.
// Uses /api/chat with "think": false — mandatory for qwen3-family models
// (see Phase 2: without it the model loops in thinking).
func Interpret(cfg *tconfig.Config, payload string, timeout time.Duration) (string, error) {
	ic := EffectiveConfig(cfg)
	if len([]rune(payload)) > ic.TruncateInput {
		payload = truncate(payload, ic.TruncateInput)
	}
	reqBody := ollamaChatReq{
		Model: ic.Model,
		Messages: []ollamaChatMsg{
			{Role: "system", Content: ic.SystemPrompt},
			{Role: "user", Content: fmt.Sprintf("Событие: %s", payload)},
		},
		Think:     false,
		Stream:    false,
		KeepAlive: ic.KeepAlive,
		Options: ollamaChatOptions{
			Temperature: ic.Temperature,
			NumPredict:  ic.NumPredict,
			NumCtx:      ic.NumCtx,
		},
	}
	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: timeout}
	// Р3.3: endpoint конфигурируем (interpreter.base_url), дефолт прежний.
	apiURL := ic.BaseURL
	if apiURL == "" {
		apiURL = OllamaDefaultURL
	}
	resp, err := client.Post(apiURL, "application/json", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	if out.Error != "" {
		return "", fmt.Errorf("ollama: %s", out.Error)
	}
	return out.Message.Content, nil
}

// truncate усекает строку до maxLen рун (семантика main-хелпера
// truncateString: хвост «...»).
func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}
