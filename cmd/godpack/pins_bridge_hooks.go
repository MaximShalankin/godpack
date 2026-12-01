package main

// pins_bridge_hooks.go — контейнерные ветки хук-отправок через pins
// call-мост: 🔧-сообщения, permission/AskUser-карточки.
// Host-путь не меняется (прямой транспорт/пины слушателя). Адресацию
// payload не несёт: host-ACL моста привязывает её к топику сессии.

import (
	"context"
	"fmt"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

// pinBridgeMessageID — message_id из Detail первого провайдера ответа
// моста (0 — провайдер его не вернул).
func pinBridgeMessageID(res pins.Result) int64 {
	for _, r := range res.Results {
		if id := pinInt64(r.Detail["message_id"]); id > 0 {
			return id
		}
	}
	return 0
}

// pinButtonsPayload — [][]telegram.InlineKeyboardButton → данные пина
// out.notify.keyboard (ряды {text,data}).
func pinButtonsPayload(buttons [][]telegram.InlineKeyboardButton) []any {
	rows := make([]any, 0, len(buttons))
	for _, row := range buttons {
		items := make([]any, 0, len(row))
		for _, b := range row {
			items = append(items, map[string]any{"text": b.Text, "data": b.CallbackData})
		}
		rows = append(rows, items)
	}
	return rows
}

// pinBridgeResultErr — общая развёртка не-OK ответа моста в error.
func pinBridgeResultErr(pin string, res pins.Result) error {
	msg := res.Error
	if len(res.Results) > 0 && res.Results[0].Error != "" {
		msg = res.Results[0].Error
	}
	return fmt.Errorf("%s: %s", pin, msg)
}

// hookSendMessageGetID — 🔧-сообщение PreToolUse с message_id для
// последующей правки (шов hooks.SendMessageGetID).: и
// host-путь идёт через шину (out.notify.text[telegram], message_id из
// Detail провайдера); прямая отправка — fallback недоступной шины
// (не-listener контекст/тесты), как у sendNotifyCore.
func hookSendMessageGetID(cfg *Config, chatID, threadID int64, text string) (int64, error) {
	if !inContainerFn() {
		if pinsBus != nil {
			payload := map[string]any{"text": text}
			if chatID != 0 {
				payload["chat_id"] = chatID
			}
			if threadID != 0 {
				payload["thread_id"] = threadID
			}
			ctx, cancel := context.WithTimeout(context.Background(), notifyCallTimeout)
			defer cancel()
			res, err := pinsBus.Call(ctx, pins.Call{
				Pin:     "out.notify.text",
				Target:  "telegram",
				Caller:  pins.Principal{Kind: pins.PrincipalHook},
				Payload: payload,
			})
			if err == nil && res.OK {
				return pinBridgeMessageID(res), nil
			}
			logDebug("out.notify.text hook fallback: %v", err)
		}
		return sendMessageGetID(cfg, chatID, threadID, text)
	}
	res, err := callPinViaBridge("out.notify.text", "telegram",
		map[string]any{"text": text}, 0)
	if err != nil {
		return 0, err
	}
	if !res.OK {
		return 0, pinBridgeResultErr("out.notify.text", res)
	}
	return pinBridgeMessageID(res), nil
}

// hookSendPermissionCard — карточка разрешения gated-политики (шов
// hooks.SendPermissionCard). message_id нужен для снятия клавиатуры
// после решения.: host-путь — через шину
// (out.notify.keyboard[telegram]); прямая отправка — fallback.
func hookSendPermissionCard(cfg *Config, chatID, threadID int64, text string, buttons [][]telegram.InlineKeyboardButton) (int64, error) {
	if !inContainerFn() {
		if pinsBus != nil {
			payload := map[string]any{
				"text": text, "buttons": pinButtonsPayload(buttons),
			}
			if threadID != 0 {
				payload["thread_id"] = threadID
			}
			ctx, cancel := context.WithTimeout(context.Background(), notifyCallTimeout)
			defer cancel()
			res, err := pinsBus.Call(ctx, pins.Call{
				Pin:     "out.notify.keyboard",
				Target:  "telegram",
				Caller:  pins.Principal{Kind: pins.PrincipalHook},
				Payload: payload,
			})
			if err == nil && res.OK {
				return pinBridgeMessageID(res), nil
			}
			logDebug("out.notify.keyboard hook fallback: %v", err)
		}
		return telegram.SendMessageWithKeyboard(cfg, chatID, threadID, text, buttons)
	}
	res, err := callPinViaBridge("out.notify.keyboard", "telegram", map[string]any{
		"text": text, "buttons": pinButtonsPayload(buttons),
	}, 0)
	if err != nil {
		return 0, err
	}
	if !res.OK {
		return 0, pinBridgeResultErr("out.notify.keyboard", res)
	}
	return pinBridgeMessageID(res), nil
}

// hookSendQuestionWithRetry — вопрос AskUser-цикла permission-хука (шов
// hooks.SendQuestionWithRetry). В контейнере — одна попытка через мост
// (host-провайдер сам ждёт rate-limit); статус-файл ведём как раньше.
func hookSendQuestionWithRetry(cfg *Config, chatID, threadID int64, msg string, buttons [][]telegram.InlineKeyboardButton, maxRetries int, sessionName string, questionIndex int) (int64, error) {
	if !inContainerFn() {
		return telegram.SendQuestionWithRetry(cfg, chatID, threadID, msg, buttons, maxRetries, sessionName, questionIndex)
	}
	telegram.UpdateQuestionStatus(sessionName, questionIndex, "sending", 0, "")
	res, err := callPinViaBridge("out.notify.keyboard", "telegram", map[string]any{
		"text": msg, "buttons": pinButtonsPayload(buttons),
	}, 0)
	if err == nil && !res.OK {
		err = pinBridgeResultErr("out.notify.keyboard", res)
	}
	if err != nil {
		telegram.UpdateQuestionStatus(sessionName, questionIndex, "failed", 0, err.Error())
		return 0, err
	}
	id := pinBridgeMessageID(res)
	telegram.UpdateQuestionStatus(sessionName, questionIndex, "sent", id, "")
	return id, nil
}

// hookSendQuestionMessage — карточка вопроса question-хука (шов
// hooks.SendQuestionMessage).
func hookSendQuestionMessage(cfg *Config, chatID, threadID int64, msg string, buttons [][]telegram.InlineKeyboardButton) error {
	if !inContainerFn() {
		if len(buttons) > 0 {
			_, err := telegram.SendMessageWithKeyboard(cfg, chatID, threadID, msg, buttons)
			return err
		}
		return telegram.SendMessage(cfg, chatID, threadID, msg)
	}
	if len(buttons) > 0 {
		res, err := callPinViaBridge("out.notify.keyboard", "telegram", map[string]any{
			"text": msg, "buttons": pinButtonsPayload(buttons),
		}, 0)
		if err != nil {
			return err
		}
		if !res.OK {
			return pinBridgeResultErr("out.notify.keyboard", res)
		}
		return nil
	}
	return callNotifyBridge("out.notify.text", "outbox", map[string]any{"text": msg}, 0)
}
