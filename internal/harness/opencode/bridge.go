package opencode

// bridge.go — SSE→ядро мост (порция 8а): читает /event
// сервера проекта и отдаёт отфильтрованные по sessionID события в
// emit-шов. Маппинг типов opencode → eventlog и запись в журнал —
// забота ядра (порция 8б): мост не знает про eventlog.

import (
	"context"
	"time"
)

// Bridge — мост событий одной opencode-сессии.
type Bridge struct {
	Client    *Client
	SessionID string
	// Emit вызывается для каждого события сессии (и безсессионных
	// server.* — они интересны диагностике). Не должен блокироваться
	// надолго — мост один на поток.
	Emit func(ev Event)
}

// Run — читает SSE до ctx.Done(); события других сессий пропускаются.
// Живёт, пока жив ctx (внутри — реконнекты Client.Events).
func (b *Bridge) Run(ctx context.Context) {
	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		sessClient := &Client{Base: b.Client.Base, HTTP: b.Client.HTTP}
		sessClient.Events(ctx, ch)
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			sid := ev.SessionID()
			if sid != "" && b.SessionID != "" && sid != b.SessionID {
				continue
			}
			if b.Emit != nil {
				b.Emit(ev)
			}
		}
	}
}

// RunBridge — удобная форма: мост одной строкой.
func RunBridge(ctx context.Context, base, sessionID string, emit func(Event)) {
	(&Bridge{Client: NewClient(base), SessionID: sessionID, Emit: emit}).Run(ctx)
}

// PollStatus — лёгкий health-сигнал моста: раз в interval спрашивает
// /global/health; false → сервер умер (ядро решит: перезапуск/алерт).
func (b *Bridge) PollStatus(ctx context.Context, interval time.Duration, alive func(bool)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			alive(b.Client.Health() == nil)
		}
	}
}
