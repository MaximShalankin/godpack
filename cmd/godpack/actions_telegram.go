package main

// Telegram-адаптер общего слоя действий.

import (
	"strconv"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

type telegramActionIO struct {
	config   *Config
	chatID   int64
	threadID int64
}

// Keyboard — сообщение с кнопками: единый путь действий
// получает клавиатуры, не зная про Telegram-типы.
func (t *telegramActionIO) Keyboard(text string, buttons [][]actions.Button) {
	rows := make([][]InlineKeyboardButton, 0, len(buttons))
	for _, row := range buttons {
		out := make([]InlineKeyboardButton, 0, len(row))
		for _, b := range row {
			out = append(out, InlineKeyboardButton{Text: b.Text, CallbackData: b.Data})
		}
		if len(out) > 0 {
			rows = append(rows, out)
		}
	}
	sendMessageWithKeyboard(t.config, t.chatID, t.threadID, text, rows)
}

func (t *telegramActionIO) Info(text string) {
	sendMessage(t.config, t.chatID, t.threadID, text)
}

func (t *telegramActionIO) InfoToTopic(topicID int64, text string) {
	if t.config == nil || t.config.GroupID == 0 || topicID == 0 {
		t.Info(text)
		return
	}
	sendMessage(t.config, t.config.GroupID, topicID, text)
}

func (t *telegramActionIO) Error(text string) {
	sendMessage(t.config, t.chatID, t.threadID, text)
}

func (t *telegramActionIO) StartProgress(text string) string {
	id, err := sendMessageGetID(t.config, t.chatID, t.threadID, text)
	if err != nil || id <= 0 {
		return "0"
	}
	return strconv.FormatInt(id, 10)
}

func (t *telegramActionIO) UpdateProgress(id, text string, _ bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err == nil && n > 0 {
		if err := editMessage(t.config, t.chatID, n, t.threadID, text); err == nil {
			return
		}
	}
	sendMessage(t.config, t.chatID, t.threadID, text)
}

func (t *telegramActionIO) Attachment(kind, path, caption string) error {
	switch kind {
	case "photo":
		return sendPhoto(t.config, t.chatID, t.threadID, path, caption)
	case "voice":
		return sendVoice(t.config, t.chatID, t.threadID, path, caption)
	case "video":
		return sendVideo(t.config, t.chatID, t.threadID, path, caption)
	default:
		// /file: видео уходит инлайн, как требует владелец;
		// остальные файлы — документом.
		if isValidVideo(path) == nil {
			return sendVideo(t.config, t.chatID, t.threadID, path, caption)
		}
		return sendFile(t.config, t.chatID, t.threadID, path, caption)
	}
}

// dispatchTelegramAction — единая точка входа для команд из Telegram.
// handled=true: команда обработана registry, listener не идёт в старые ветки.
// actor — канонический субъект: tg:<chatID>:<fromID>.
func dispatchTelegramAction(liveConfig *Config, chatID, threadID int64, isGroup bool, text, actor string) (bool, *Config) {
	return dispatchTelegramActionWithIO(liveConfig, chatID, threadID, isGroup, text, nil, actor)
}

// dispatchTelegramActionWithIO — тестируемая форма dispatch: out=nil означает
// настоящий Telegram; тесты передают fake ActionIO.
func dispatchTelegramActionWithIO(liveConfig *Config, chatID, threadID int64, isGroup bool, text string, out ActionIO, actor string) (bool, *Config) {
	name, args, ok := parseSlashCommand(text)
	if !ok {
		return false, nil
	}
	if !actionKnown(name) {
		return false, nil
	}
	// Команды, которым не нужна сессия, работают и в личке. Остальные —
	// только в топике сессии (иначе им негде исполняться).
	sessionless := map[string]bool{
		"stats": true, "toggle": true, "interp": true, "inbox": true,
		"help": true, "auth": true, "schedule": true,
	}
	if !sessionless[name] && !isGroup {
		return false, nil
	}
	// Свежий конфиг: команды Telegram исторически перечитывают его.
	// Р3.1б: снапшот из store (refresh по mtime — свежесть та же).
	cfg := liveConfig
	if c := currentConfig(); c != nil {
		cfg = c
	}
	session := ""
	if isGroup && threadID > 0 {
		session = getSessionByTopic(cfg, threadID)
	}
	if out == nil {
		out = &telegramActionIO{config: cfg, chatID: chatID, threadID: threadID}
	}
	ctx := &ActionContext{
		Config:     cfg,
		LiveConfig: liveConfig,
		Session:    session,
		Source:     eventlog.SourceTelegram,
		ChatID:     chatID,
		ThreadID:   threadID,
		IO:         out,
		Actor:      actor,
	}
	started := time.Now()
	handled, err := DispatchActionName(ctx, name, args)
	if handled {
		logActionActor(actor, eventlog.SourceTelegram, session, name, started, err)
	}
	if handled && err != nil {
		logDebug("action %s: %v", name, err)
	}
	return handled, cfg
}
