package main

// transport_tg.go — TG-адаптер единого dispatcher'а входящих
//. Poll-цикл (getUpdates) остаётся в listen; здесь —
// конвертация TelegramUpdateItem → transport.Message и исполнение
// Decision гейта транспорт-специфичными эффектами (аудит, polite-ответ,
// answerCallbackQuery, пин). Policy-гейт переехал из handleUpdate в
// internal/transport — поведение бит-в-бит с (регресс:
// journeys policy 5/5 + channelref 2/2).

import (
	"strconv"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/transport"
)

// transportDispatcher — единственный dispatcher входящих для всех
// транспортов (TG-эффекты — в handleUpdate, MM — в mattermost.go).
// OperatorAllowed — read-only allowlist оператора.
var transportDispatcher = &transport.Dispatcher{
	OperatorAllowed: operatorCommandAllowed,
}

// tgThreadRef — числовой thread id строкой (0 = без треда).
func tgThreadRef(threadID int64) string {
	if threadID == 0 {
		return ""
	}
	return strconv.FormatInt(threadID, 10)
}

// tgMessageToTransport — нормализация TG-сообщения. Self-признак
// (IsBot/sender_chat) маппится здесь, dispatcher его только читает.
func tgMessageToTransport(msg *TelegramMessage) transport.Message {
	kind := transport.KindText
	text := msg.Text
	if len(msg.Photo) > 0 || msg.Document != nil {
		kind = transport.KindAttachment
		if text == "" {
			text = msg.Caption
		}
	}
	m := transport.Message{
		Transport: "telegram",
		Ref: config.ChannelRef{
			Transport: "telegram",
			Channel:   strconv.FormatInt(msg.Chat.ID, 10),
			Thread:    tgThreadRef(msg.MessageThreadID),
		},
		From:     strconv.FormatInt(msg.From.ID, 10),
		ChatType: msg.Chat.Type,
		Self:     msg.From.IsBot || msg.SenderChat != nil,
		Kind:     kind,
		Text:     text,
	}
	if len(msg.Photo) > 0 {
		p := msg.Photo[len(msg.Photo)-1]
		m.Attachments = append(m.Attachments, transport.Attachment{FileID: p.FileID, MIME: "image/jpeg"})
	}
	if msg.Document != nil {
		m.Attachments = append(m.Attachments, transport.Attachment{
			FileID: msg.Document.FileID, Name: msg.Document.FileName,
		})
	}
	return m
}

// tgCallbackToTransport — нормализация колбэка. Колбэки остаются
// TG-специфичным адаптером (Answers-контракт — P1c), но гейт проходят
// тем же dispatcher'ом.
func tgCallbackToTransport(cb *CallbackQuery) transport.Message {
	chatID := int64(0)
	chatType := ""
	thread := ""
	if cb.Message != nil {
		chatID = cb.Message.Chat.ID
		chatType = cb.Message.Chat.Type
		thread = tgThreadRef(cb.Message.MessageThreadID)
	}
	return transport.Message{
		Transport: "telegram",
		Ref: config.ChannelRef{
			Transport: "telegram",
			Channel:   strconv.FormatInt(chatID, 10),
			Thread:    thread,
		},
		From:     strconv.FormatInt(cb.From.ID, 10),
		ChatType: chatType,
		Self:     cb.From.IsBot,
		Kind:     transport.KindCallback,
		// Text = data кнопки: пин in.telegram.update несёт её содержимое
		// (бит-в-бит с; dispatcher на Text колбэка не смотрит).
		Text:     cb.Data,
		Callback: &transport.Callback{QueryID: cb.ID, Data: cb.Data},
	}
}

// applyDecisionTG — исполнение Decision эффектами Telegram.
// Канонический порядок (как в): аудит → ответ на колбэк →
// polite-ответ. Deliver здесь не исполняется — вызывающий ветвится.
func applyDecisionTG(cfg *Config, dec transport.Decision, m transport.Message, chatID, threadID, fromID int64) {
	if dec.AuditDeny {
		auditIncomingDeny(m.AuditKind(), chatID, fromID)
	}
	if dec.AuditObserve {
		auditObserverTelegram(chatID, fromID)
	}
	if m.Kind == transport.KindCallback && !dec.Deliver {
		// Гасим кнопку: deny/observer/operator-колбэк подтверждается.
		if cb := m.Callback; cb != nil {
			answerCallbackQuery(cfg, cb.QueryID)
		}
	}
	if dec.Polite {
		sendDenyPolite(cfg, chatID, threadID, fromID)
	}
}

// emitIncomingPin — пин шине после гейта (текст не-владельца не
// утекает;). Формат бит-в-бит со старым handleUpdate:
// у сообщения kind=message|attachment + адрес, у колбэка — только
// kind + data.
func emitIncomingPin(m transport.Message, chatID, threadID int64) {
	payload := map[string]any{"kind": m.AuditKind(), "text": pinText(m.Text, 200)}
	if m.Kind != transport.KindCallback {
		payload["chat_id"] = chatID
		payload["thread_id"] = threadID
	}
	emitPin(pins.Event{Pin: "in." + m.Transport + ".update", Source: m.Transport, Payload: payload})
}
