package main

// pins_keyboard.go — провайдер out.notify.keyboard:
// сообщение с inline-кнопками. Кнопки — данные: текст + callback data,
// без Telegram-специфики на уровне контракта.
//
// Адресация: session (топик сессии) либо General группы; произвольный
// chat_id в 0.1 не принимаем.

import (
	"context"
	"fmt"
	"strings"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

// keyboardSend / pinMessage — швы для тестов.
var keyboardSend = telegram.SendMessageWithKeyboard
var pinMessage = telegram.PinChatMessage

func telegramKeyboardProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	text := pinString(payload["text"])
	if strings.TrimSpace(text) == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен text", pins.ErrBadRequest)
	}
	buttons, err := parsePinButtons(payload["buttons"])
	if err != nil {
		return pins.ProviderResult{}, err
	}
	//: не-owner с session привязан к её топику (явный чужой
	// thread_id → отказ); owner сохраняет run.notify=own семантику ниже.
	if err := bindNotifySession(cfg, c); err != nil {
		return pins.ProviderResult{}, err
	}
	chatID := cfg.GroupID
	// Явный thread_id (run.notify=own: топик прогона) бьёт топик сессии;
	// 0/отсутствует — адресация по сессии, как раньше.
	threadID := pinInt64(payload["thread_id"])
	if session := pinString(payload["session"]); session != "" {
		if info := cfg.Sessions[session]; info != nil && threadID == 0 {
			threadID = info.TopicID
		}
	}
	if chatID == 0 {
		return pins.ProviderResult{}, fmt.Errorf("%w: группа не настроена", pins.ErrBadRequest)
	}
	id, err := keyboardSend(cfg, chatID, threadID, text, buttons)
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	// Гейт-сообщение закрепляем, чтобы кнопки не терялись под
	// последующими сообщениями топика. Best-effort:
	// без админ-прав Telegram вернёт ошибку — не валим вызов.
	if pinBool(payload["pin"]) && id != 0 {
		if perr := pinMessage(cfg, chatID, id); perr != nil {
			telegram.LogTelegram("pins keyboard: pin message %d failed: %v", id, perr)
		}
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"message_id": id, "chat_id": chatID, "thread_id": threadID,
	}}, nil
}

// consoleKeyboardProvider — headless/тестовый провайдер: печатает текст и
// число кнопок в stdout listener'а, message_id=0.
func consoleKeyboardProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	payload := c.PayloadMap()
	text := pinString(payload["text"])
	buttons, err := parsePinButtons(payload["buttons"])
	if err != nil {
		return pins.ProviderResult{}, err
	}
	fmt.Printf("[pins] keyboard: %s (%d rows)\n", text, len(buttons))
	return pins.ProviderResult{OK: true, Detail: map[string]any{"message_id": int64(0), "rows": len(buttons)}}, nil
}

func parsePinButtons(v any) ([][]telegram.InlineKeyboardButton, error) {
	rows, ok := v.([]any)
	if !ok || len(rows) == 0 {
		return nil, fmt.Errorf("%w: buttons: нужен непустой массив", pins.ErrBadRequest)
	}
	out := make([][]telegram.InlineKeyboardButton, 0, len(rows))
	for ri, row := range rows {
		items, ok := row.([]any)
		if !ok || len(items) == 0 {
			return nil, fmt.Errorf("%w: buttons[%d]: нужен непустой массив", pins.ErrBadRequest, ri)
		}
		line := make([]telegram.InlineKeyboardButton, 0, len(items))
		for ci, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: buttons[%d][%d]: object", pins.ErrBadRequest, ri, ci)
			}
			text := pinString(m["text"])
			data := pinString(m["data"])
			if text == "" || data == "" {
				return nil, fmt.Errorf("%w: buttons[%d][%d]: нужны text и data", pins.ErrBadRequest, ri, ci)
			}
			if len(data) > 64 {
				return nil, fmt.Errorf("%w: buttons[%d][%d]: data > 64 байт", pins.ErrBadRequest, ri, ci)
			}
			line = append(line, telegram.InlineKeyboardButton{Text: text, CallbackData: data})
		}
		out = append(out, line)
	}
	return out, nil
}
