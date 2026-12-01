package hooks

// notify_seam.go — шов исходящих уведомлений. В
// hook-процессах main ставит пин-путь
// out.notify.text[outbox]; по умолчанию — прямая персистентная очередь
// (тесты и вызовы без вайринга).

import (
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	telegram "github.com/MaximShalankin/godpack/internal/telegram"
)

// NotifyAsync отправляет уведомление, не блокируя хук на Telegram.
var NotifyAsync = telegram.SendMessageAsync

// EditMessage правит уже отправленное сообщение (🔧-сообщения tool-хуков).
var EditMessage = telegram.EditMessage

// NotifyMedia отправляет вложение: photo|voice|video|file|document.
var NotifyMedia = func(cfg *tconfig.Config, chatID, threadID int64, kind, path, caption string) error {
	switch kind {
	case "photo":
		return telegram.SendPhoto(cfg, chatID, threadID, path, caption)
	case "voice":
		return telegram.SendVoice(cfg, chatID, threadID, path, caption)
	case "video":
		return telegram.SendVideo(cfg, chatID, threadID, path, caption)
	default:
		if telegram.IsValidVideo(path) == nil {
			return telegram.SendVideo(cfg, chatID, threadID, path, caption)
		}
		return telegram.SendFile(cfg, chatID, threadID, path, caption)
	}
}

// SendMessageGetID отправляет сообщение и возвращает его id (🔧-сообщения
// tool-хуков).: main ставит контейнерную ветку через pins
// call-мост — в контейнере bot-токена нет.
var SendMessageGetID = telegram.SendMessageGetID

// SendQuestionMessage — карточка вопроса AskUser (question-хук): с
// кнопками или plain-текстом.: контейнерная ветка — мост.
var SendQuestionMessage = func(cfg *tconfig.Config, chatID, threadID int64, msg string, buttons [][]telegram.InlineKeyboardButton) error {
	if len(buttons) > 0 {
		_, err := telegram.SendMessageWithKeyboard(cfg, chatID, threadID, msg, buttons)
		return err
	}
	return telegram.SendMessage(cfg, chatID, threadID, msg)
}

// SendQuestionWithRetry — вопрос AskUser-цикла permission-хука с ретраями
// и статус-файлом.: контейнерная ветка — мост.
var SendQuestionWithRetry = telegram.SendQuestionWithRetry

// SendTyping — эфемерный typing-индикатор.: main ставит
// пин-путь out.notify.typing[telegram].
var SendTyping = telegram.SendTypingAction
