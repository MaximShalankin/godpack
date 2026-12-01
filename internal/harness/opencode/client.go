// Package opencode — реализация harness-границы для
// OpenCode в server-режиме (порция 8, spike-отчёт там же):
// один `opencode serve` на проект (свой порт из реестра), сессии и
// транскрипт — по REST, события — SSE /event → мост в event log ядра.
//
// Отличия от claudecode (pane+hooks): trust-диалогов нет, наблюдаемость
// полная без хуков (session.idle, message.part.delta), смена модели —
// полем model в prompt, а не env-инъекцией.
package opencode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client — HTTP-клиент opencode-сервера (один сервер = один проект).
type Client struct {
	Base string // http://127.0.0.1:<port>
	HTTP *http.Client
}

func NewClient(base string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Health — /global/health: сервер жив и отвечает.
func (c *Client) Health() error {
	resp, err := c.httpClient().Get(c.Base + "/global/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health: HTTP %d", resp.StatusCode)
	}
	return nil
}

// OCSession — карточка сессии opencode (подмножество полей).
type OCSession struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Directory string `json:"directory"`
}

// CreateSession — POST /session. Model/permission — не задаём: наследуем
// конфиг opencode (у владельца настроен mlinside и правила).
func (c *Client) CreateSession(title string) (*OCSession, error) {
	body := map[string]any{}
	if title != "" {
		body["title"] = title
	}
	var out OCSession
	if err := c.post("/session", body, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, fmt.Errorf("session.create: пустой id")
	}
	return &out, nil
}

// ModelRef — per-message выбор модели (backend для opencode):
// {"providerID":"mlinside","modelID":"deepseek/..."} — opencode 1.19.3
// требует modelID; старый id отвергается строгой схемой.
type ModelRef struct {
	ProviderID string `json:"providerID"`
	ID         string `json:"modelID"`
}

// PromptAsync — POST /session/{id}/prompt_async: текст уходит в сессию,
// ответ придёт событиями (session.idle) и в /message. model — опционально.
func (c *Client) PromptAsync(sessionID, text string, model *ModelRef) error {
	body := map[string]any{
		"parts": []map[string]any{{"type": "text", "text": text}},
	}
	if model != nil {
		body["model"] = model
	}
	return c.post("/session/"+sessionID+"/prompt_async", body, nil)
}

// Abort — POST /session/{id}/abort: прервать текущий ход (Esc-аналог).
func (c *Client) Abort(sessionID string) error {
	return c.post("/session/"+sessionID+"/abort", map[string]any{}, nil)
}

// Tokens — учёт токенов ответа ассистента.
type Tokens struct {
	Total     int64 `json:"total"`
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

// Message — сообщение транскрипта (GET /session/{id}/message).
type Message struct {
	Info struct {
		ID     string  `json:"id"`
		Role   string  `json:"role"`
		Tokens *Tokens `json:"tokens,omitempty"`
	} `json:"info"`
	Parts []struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	} `json:"parts"`
}

// Text — склейка text-партов сообщения.
func (m Message) Text() string {
	var sb strings.Builder
	for _, p := range m.Parts {
		if p.Type == "text" {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// Messages — полный транскрипт сессии (метрики, backfill, /last).
func (c *Client) Messages(sessionID string) ([]Message, error) {
	var out []Message
	resp, err := c.httpClient().Get(c.Base + "/session/" + sessionID + "/message")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("messages: HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// LastAssistantText — текст последнего assistant-сообщения (для
// Stop-уведомления в Telegram по session.idle).
func (c *Client) LastAssistantText(sessionID string) (string, *Tokens, error) {
	msgs, err := c.Messages(sessionID)
	if err != nil {
		return "", nil, err
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Info.Role == "assistant" {
			if t := strings.TrimSpace(msgs[i].Text()); t != "" {
				return t, msgs[i].Info.Tokens, nil
			}
		}
	}
	return "", nil, nil
}

// post — POST JSON; out может быть nil (только статус).
func (c *Client) post(path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := c.httpClient().Post(c.Base+path, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		slurp, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(slurp)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	io.Copy(io.Discard, resp.Body)
	return nil
}
