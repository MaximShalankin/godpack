package main

// tgoutbox_worker.go — отправка персистентной очереди исходящих
// Telegram-сообщений (фаза 1). Хуки только enqueue; воркер
// живёт в listener'е и отправляет с retry, не блокируя процесс-хук.

import (
	"time"

	"github.com/MaximShalankin/godpack/internal/tgoutbox"
)

func startTGOutboxWorker() {
	store := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}
	go func() {
		for {
			// currentConfig — снапшот store: без чтения диска и без
			// [config] Loading-логов на каждом пустом тике.
			cfg := currentConfig()
			if cfg == nil {
				logDebug("tgoutbox: config unavailable")
				time.Sleep(time.Second)
				continue
			}
			n, err := store.RunOnce(func(e tgoutbox.Entry) error {
				logDebug("tgoutbox: sending id=%s chat=%d thread=%d text_len=%d attempt=%d",
					e.ID, e.ChatID, e.ThreadID, len(e.Text), e.Attempts+1)
				return sendMessage(cfg, e.ChatID, e.ThreadID, e.Text)
			})
			if err != nil {
				logDebug("tgoutbox: %v", err)
			}
			if n == 0 {
				time.Sleep(200 * time.Millisecond)
			} else {
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()
}
