package main

// telegram_delivery.go — аудит доставки исходящих Telegram-сообщений.
//
// Зачем: на вопрос «сообщение пришло?» раньше отвечал только
// /tmp/godpack-telegram-debug.log (чистится при перезагрузке), а в основном
// логе и event log не было message_id. Теперь каждый подтверждённый Bot API
// send даёт строку в ~/.godpack.log (через stdout listener'а) и событие
// telegram_sent в журнале сессии, которой принадлежит топик — по нему
// видно и факт доставки, и конкретное сообщение.
//
// Граница: шов срабатывает на текстовых send'ах (SendMessage, включая
// клавиатурные) — это путь финальных ответов, уведомлений и вопросов.
// Загрузки файлов (SendDocument/photo) идут отдельным путём и в аудит
// пока не входят.

import (
	"fmt"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// telegramDelivered — шов telegram.Delivered: основной лог + event log.
func telegramDelivered(chatID, threadID, messageID int64, chars int) {
	if messageID == 0 {
		return
	}
	session := deliverySessionByTopic(threadID)
	// stdout listener'а уходит в ~/.godpack.log; logDebug — сквозной
	// (в т.ч. для hook-процессов, у которых stdout забирает harness).
	fmt.Printf("[telegram] delivered chat=%d thread=%d message_id=%d chars=%d session=%s\n",
		chatID, threadID, messageID, chars, session)
	logDebug("telegram: delivered session=%q chat=%d thread=%d message_id=%d chars=%d",
		session, chatID, threadID, messageID, chars)
	if session == "" {
		return
	}
	appendSessionEvent(session, eventlog.Event{
		Source: eventlog.SourceSystem,
		Type:   eventlog.TypeTelegramSent,
		Role:   eventlog.RoleSystem,
		Text: fmt.Sprintf("📨 Telegram: message_id=%d, %d симв., топик %d",
			messageID, chars, threadID),
		Meta: map[string]any{
			"chat_id":    chatID,
			"thread_id":  threadID,
			"message_id": messageID,
			"chars":      chars,
		},
	})
}

// deliverySessionByTopic — сессия реестра по топику ("" — топик без сессии,
// например личка бота). currentConfig работает и в hook-процессе.
func deliverySessionByTopic(threadID int64) string {
	if threadID <= 0 {
		return ""
	}
	cfg := currentConfig()
	if cfg == nil {
		return ""
	}
	return getSessionByTopic(cfg, threadID)
}
