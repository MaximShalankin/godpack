package hooks

// usage_enqueue.go — постановка задания учёта токенов.
// Хук не читает транскрипт (гонки и задержка): он лишь добавляет
// {session, cwd, transcript} в очередь, которую разбирает воркер
// listener'а. Stop ставится с задержкой: транскрипт может дописаться
// после хука.

import (
	"time"

	"github.com/MaximShalankin/godpack/internal/usage"
)

func enqueueUsageCheck(sessionName, cwd, transcript, event string, delay time.Duration) {
	if transcript == "" {
		return
	}
	item := usage.QueueItem{
		TS:         time.Now().Unix(),
		Session:    sessionName,
		CWD:        cwd,
		Transcript: transcript,
		Event:      event,
	}
	if delay > 0 {
		item.DueAt = time.Now().Add(delay).UnixMilli()
	}
	if err := usage.Enqueue(item); err != nil {
		logDebug("usage: enqueue failed: %v", err)
	}
}
