package opencode

// SSE-ридер событий opencode-сервера (порция 8а):
// GET /event — поток "data: {json}\n\n". Мост в event log ядра —
// через emit-шов (ядро подставит appendSessionEvent в порции 8б).

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Event — событие SSE-потока opencode (type + properties).
type Event struct {
	Type       string          `json:"type"`
	Properties json.RawMessage `json:"properties"`
}

// SessionID — properties.sessionID / properties.info.id / вложенные
// формы: вытаскиваем id сессии для фильтра моста. "" — событие без
// привязки (server.connected, heartbeat, plugin.*).
func (e Event) SessionID() string {
	var p struct {
		SessionID string `json:"sessionID"`
		Info      struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionID"`
		} `json:"info"`
	}
	if json.Unmarshal(e.Properties, &p) != nil {
		return ""
	}
	if p.SessionID != "" {
		return p.SessionID
	}
	if p.Info.SessionID != "" {
		return p.Info.SessionID
	}
	return p.Info.ID
}

// Events — читает SSE-поток до ctx.Done(). Реконнект с backoff: обрыв
// сети/перезапуск сервера не должен убивать мост. Ошибки чтения
// проглатываются (мост живёт, пока жив ctx).
func (c *Client) Events(ctx context.Context, out chan<- Event) {
	backoff := 200 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		err := c.streamEvents(ctx, out)
		if ctx.Err() != nil {
			return
		}
		_ = err // логирует ядро при желании; мост переживает обрывы
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

func (c *Client) streamEvents(ctx context.Context, out chan<- Event) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/event", nil)
	if err != nil {
		return err
	}
	// SSE — длинный поток: клиент без общего таймаута.
	hc := &http.Client{}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errHTTP(resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev Event
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) != nil {
			continue
		}
		select {
		case out <- ev:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return sc.Err()
}

type errHTTP int

func (e errHTTP) Error() string { return "unexpected HTTP status" }
