package main

// pins_notify.go — выходы домена notify:
//
//	sendNotify → out.notify.text[telegram] → telegram.SendMessage
//	хуки (NotifyAsync) → out.notify.text[outbox] → tgoutbox (retry)
//	editMessage / remove kbd → out.notify.edit[telegram] → telegram.EditMessage*
//	sendPhoto/Voice/Video/File→ out.notify.media[telegram]→ telegram.Send*
//
// Провайдеры делят адресацию chat/thread/session-topic и гейт enabled.
// Прямые вызовы транспорта остаются только вне слушателя (тесты, CLI,
// недоступная шина).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/MaximShalankin/godpack/internal/sessions"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/telegram"
	"github.com/MaximShalankin/godpack/internal/tgoutbox"
)

const (
	// notifyCallTimeout — бюджет вызова пина: Telegram-транспорт умеет
	// ждать 429 до 45 с, поэтому дефолтных 10 с шины не хватает.
	notifyCallTimeout = 60 * time.Second
	// notifyEnqueueTimeout — enqueue в outbox: локальная запись файла.
	notifyEnqueueTimeout = 5 * time.Second
	// notifyMediaTimeout — бюджет пина не должен срезать загрузку раньше
	// транспорта: telegram.UploadClient ждёт до 5 мин (50 МБ на медленном
	// канале), поэтому лимит пина равен ему.
	notifyMediaTimeout = 5 * time.Minute
)

// notifyTelegramSend — шов транспорта (тесты подменяют, сеть не нужна).
// Возвращает message_id отправленного сообщения (: мосту и
// 🔧-сообщениям нужен id для правки).
var notifyTelegramSend = func(cfg *Config, chatID, threadID int64, text string) (int64, error) {
	return telegram.SendMessageGetID(cfg, chatID, threadID, text)
}

// Швы правки сообщений (тесты подменяют).
var (
	notifyEditSend           = telegram.EditMessage
	notifyEditRemoveKeyboard = telegram.EditMessageRemoveKeyboard
	notifyEditWithKeyboard   = telegram.EditMessageWithKeyboard
)

// Швы медиа-транспорта (тесты подменяют).
var (
	notifySendPhoto = telegram.SendPhoto
	notifySendVoice = telegram.SendVoice
	notifySendVideo = telegram.SendVideo
	notifySendFile  = telegram.SendFile
)

// notifyTypingSend — шов typing-индикатора для пина (тесты подменяют):
// контекстный вариант с возвращаемой ошибкой.
var notifyTypingSendCtx = telegram.SendTypingActionCtx

// typingCallTimeout — ephemeral-бюджет out.notify.typing:
// best-effort, дольше 5 с индикатор набора ждать незачем.
const typingCallTimeout = 5 * time.Second

// telegramTypingProvider — провайдер out.notify.typing[telegram]
// . Эфемерный: без ретраев, без outbox; гейт enabled —
// тихий skip, как у остальных notify-пинов.: ctx пробрасывается
// в транспорт (5с-бюджет пина исполняется), сбой транспорта/Telegram —
// OK:false + error (pins call показывает сбой).
func telegramTypingProvider(ctx context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	if !cfg.Enabled {
		return pins.ProviderResult{OK: true,
			Detail: map[string]any{"skipped": "telegram disabled"}}, nil
	}
	chatID, threadID, err := resolveNotifyTarget(cfg, c)
	if err != nil {
		return pins.ProviderResult{}, err
	}
	if err := notifyTypingSendCtx(ctx, cfg, chatID, threadID); err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"chat_id": chatID, "thread_id": threadID,
	}}, nil
}

// sendTypingViaPin — шов hooks.SendTyping: typing-индикатор
// хука через пин. Не-listener контекст / недоступная шина — прямой вызов;
// ошибка не возвращается и не логируется громко: индикатор эфемерный,
// хук блокироваться не должен.: сбой пина виден в logDebug.
func sendTypingViaPin(cfg *Config, chatID, threadID int64) {
	if cfg == nil || !cfg.Enabled {
		return
	}
	if pinsBus == nil {
		if err := notifyTypingSendCtx(context.Background(), cfg, chatID, threadID); err != nil {
			logDebug("typing direct: %v", err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), typingCallTimeout)
	defer cancel()
	payload := map[string]any{}
	if chatID != 0 {
		payload["chat_id"] = chatID
	}
	if threadID != 0 {
		payload["thread_id"] = threadID
	}
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.notify.typing",
		Target:  "telegram",
		Caller:  pins.Principal{Kind: pins.PrincipalHook},
		Payload: payload,
	})
	if err != nil {
		logDebug("out.notify.typing: %v", err)
		return
	}
	if !res.OK {
		logDebug("out.notify.typing: %s", res.Error)
	}
}

// pinsLiveConfig — шов живого конфига для провайдера (тесты подменяют).
var pinsLiveConfig = currentConfig

// sendNotify — адаптер прежнего API поверх пина out.notify.text.
// Гейт cfg.Enabled сохранён на входе (S2: enabled выключает
// только исходящий Telegram), провайдер проверяет его повторно по
// актуальному конфигу.
// : при настроенном observer_chat_id успешное уведомление
// зеркалится в чат наблюдателя текстом (префикс 👁, без кнопок).
func sendNotify(cfg *Config, chatID int64, threadID int64, text string) error {
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	err := sendNotifyCore(cfg, chatID, threadID, text)
	if err == nil {
		mirrorObserverNotify(cfg, chatID, text)
	}
	return err
}

func sendNotifyCore(cfg *Config, chatID int64, threadID int64, text string) error {
	if !pinsBusActive || pinsBus == nil {
		// Не-listener контекст: шина не поднята, поведение прежнее.
		_, err := notifyTelegramSend(cfg, chatID, threadID, text)
		return err
	}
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
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: payload,
	})
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("out.notify.text: %s", res.Error)
	}
	return nil
}

// mirrorObserverNotify — копия уведомления в чат наблюдателя
// . Только текст, без клавиатур; рекурсии нет — отправка
// идёт напрямую, минуя sendNotify. Сбой зеркала не ломает основное
// уведомление (лог в stdout).
func mirrorObserverNotify(cfg *Config, chatID int64, text string) {
	if cfg.ObserverChatID == 0 || chatID == cfg.ObserverChatID {
		return
	}
	if _, err := notifyTelegramSend(cfg, cfg.ObserverChatID, 0, "👁 "+text); err != nil {
		logDebug("observer mirror: %v", err)
	}
}

// telegramNotifyProvider — провайдер out.notify.text[telegram].
func telegramNotifyProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	text, _ := payload["text"].(string)
	if strings.TrimSpace(text) == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: пустой text", pins.ErrBadRequest)
	}
	if !cfg.Enabled {
		return pins.ProviderResult{OK: true,
			Detail: map[string]any{"skipped": "telegram disabled"}}, nil
	}
	chatID, threadID, err := resolveNotifyTarget(cfg, c)
	if err != nil {
		return pins.ProviderResult{}, err
	}
	messageID, err := notifyTelegramSend(cfg, chatID, threadID, text)
	if err != nil {
		return pins.ProviderResult{}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"message_id": messageID,
		"chat_id":    chatID,
		"thread_id":  threadID,
		"chars":      len([]rune(text)),
	}}, nil
}

// outboxNotifyProvider — провайдер out.notify.text[outbox]: персистентная
// очередь с retry. Используется hook-процессами, которым
// нельзя ждать Telegram; доставку выполняет воркер listener'а.
func outboxNotifyProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	text, _ := payload["text"].(string)
	if strings.TrimSpace(text) == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: пустой text", pins.ErrBadRequest)
	}
	if !cfg.Enabled {
		return pins.ProviderResult{OK: true,
			Detail: map[string]any{"skipped": "telegram disabled"}}, nil
	}
	chatID, threadID, err := resolveNotifyTarget(cfg, c)
	if err != nil {
		return pins.ProviderResult{}, err
	}
	store := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}
	id, err := store.Enqueue(tgoutbox.Entry{
		ChatID:   chatID,
		ThreadID: threadID,
		Text:     text,
		DedupKey: pinString(payload["dedup_key"]),
	})
	if err != nil {
		return pins.ProviderResult{}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"queued":    id,
		"chat_id":   chatID,
		"thread_id": threadID,
	}}, nil
}

// callNotifyBridge — контейнерная доставка notify-пина через call-мост
// : общая развёртка pins.Result в error. Адресацию payload
// не несёт — host привязывает её к топику сессии (ACL моста).
func callNotifyBridge(pin, target string, payload map[string]any, timeout time.Duration) error {
	res, err := callPinViaBridge(pin, target, payload, timeout)
	if err != nil {
		return err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return fmt.Errorf("%s: %s", pin, msg)
	}
	return nil
}

// editMessage — адаптер прежнего API поверх out.notify.edit.
func editMessage(cfg *Config, chatID, messageID, threadID int64, text string) error {
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	if inContainerFn() {
		return callNotifyBridge("out.notify.edit", "telegram", map[string]any{
			"text": text, "message_id": messageID,
		}, 0)
	}
	if pinsBus == nil {
		return notifyEditSend(cfg, chatID, messageID, threadID, text)
	}
	return callNotifyEdit(cfg, chatID, messageID, threadID, text, false)
}

// editMessageRemoveKeyboard — адаптер правки с удалением клавиатуры.
func editMessageRemoveKeyboard(cfg *Config, chatID int64, messageID int, text string) {
	if cfg == nil || !cfg.Enabled {
		return
	}
	if inContainerFn() {
		if err := callNotifyBridge("out.notify.edit", "telegram", map[string]any{
			"text": text, "message_id": int64(messageID), "remove_keyboard": true,
		}, 0); err != nil {
			logDebug("out.notify.edit bridge: %v", err)
		}
		return
	}
	if pinsBus == nil {
		notifyEditRemoveKeyboard(cfg, chatID, messageID, text)
		return
	}
	if err := callNotifyEdit(cfg, chatID, int64(messageID), 0, text, true); err != nil {
		logDebug("out.notify.edit: %v", err)
	}
}

// callNotifyEdit — общий вызов out.notify.edit[telegram].
func callNotifyEdit(cfg *Config, chatID, messageID, threadID int64, text string, removeKeyboard bool) error {
	payload := map[string]any{
		"text":       text,
		"chat_id":    chatID,
		"message_id": messageID,
		"thread_id":  threadID,
	}
	if removeKeyboard {
		payload["remove_keyboard"] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), notifyCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.notify.edit",
		Target:  "telegram",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: payload,
	})
	if err != nil {
		return err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// telegramEditProvider — провайдер out.notify.edit[telegram].
func telegramEditProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	text := pinString(payload["text"])
	messageID := pinInt64(payload["message_id"])
	if strings.TrimSpace(text) == "" || messageID == 0 {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужны text и message_id", pins.ErrBadRequest)
	}
	if !cfg.Enabled {
		return pins.ProviderResult{OK: true,
			Detail: map[string]any{"skipped": "telegram disabled"}}, nil
	}
	//: не-owner с session привязан к её топику и при явном
	// chat_id (иначе обход через payload.chat_id).
	if err := bindNotifySession(cfg, c); err != nil {
		return pins.ProviderResult{}, err
	}
	chatID := pinInt64(payload["chat_id"])
	threadID := pinInt64(payload["thread_id"])
	if chatID == 0 {
		var err error
		chatID, threadID, err = resolveNotifyTarget(cfg, c)
		if err != nil {
			return pins.ProviderResult{}, err
		}
	}
	if remove, _ := payload["remove_keyboard"].(bool); remove {
		notifyEditRemoveKeyboard(cfg, chatID, int(messageID), text)
	} else if rawBtns, ok := payload["buttons"]; ok {
		//: перевесить клавиатуру (edit без разметки сносит её)
		buttons, berr := parsePinButtons(rawBtns)
		if berr != nil {
			return pins.ProviderResult{}, berr
		}
		kb := map[string]any{"inline_keyboard": buttons}
		kbJSON, _ := json.Marshal(kb)
		notifyEditWithKeyboard(cfg, chatID, int(messageID), text, string(kbJSON))
	} else if err := notifyEditSend(cfg, chatID, messageID, threadID, text); err != nil {
		return pins.ProviderResult{}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
		"thread_id":  threadID,
	}}, nil
}

// sendPhoto/sendVoice/sendVideo/sendFile — адаптеры прежних API поверх
// out.notify.media[telegram].
func sendPhoto(cfg *Config, chatID, threadID int64, path, caption string) error {
	return sendMediaPin(cfg, chatID, threadID, "photo", path, caption)
}

func sendVoice(cfg *Config, chatID, threadID int64, path, caption string) error {
	return sendMediaPin(cfg, chatID, threadID, "voice", path, caption)
}

func sendVideo(cfg *Config, chatID, threadID int64, path, caption string) error {
	return sendMediaPin(cfg, chatID, threadID, "video", path, caption)
}

func sendFile(cfg *Config, chatID, threadID int64, path, caption string) error {
	return sendMediaPin(cfg, chatID, threadID, "file", path, caption)
}

// sendMediaPin — общий вызов out.notify.media[telegram].
func sendMediaPin(cfg *Config, chatID, threadID int64, kind, path, caption string) error {
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	if inContainerFn() {
		// Файл telegram_out/ смонтирован в контейнер по тому же
		// абсолютному пути — host-провайдер читает его напрямую.
		return callNotifyBridge("out.notify.media", "telegram", map[string]any{
			"kind": kind, "path": path, "caption": caption,
		}, notifyMediaTimeout)
	}
	if pinsBus == nil {
		return sendMediaDirect(cfg, chatID, threadID, kind, path, caption)
	}
	ctx, cancel := context.WithTimeout(context.Background(), notifyMediaTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:    "out.notify.media",
		Target: "telegram",
		Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{
			"kind": kind, "path": path, "caption": caption,
			"chat_id": chatID, "thread_id": threadID,
		},
	})
	if err != nil {
		return err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// notifyMediaViaPin — шов hooks.NotifyMedia (вложения telegram_out/).
// /078: событие — только ПОСЛЕ успешной отправки (раньше писалось
// до: фантомные 📤 при неудачной отправке забивали таймлайн — 2297
// attachment против 73 user_message в). Путь в событии — исходный;
// к моменту чтения файл переименован вызывающим (.sent/.sent-fail) —
// отдачу закрывает fallback в handleSessionFile (internal/webui/files.go).
func notifyMediaViaPin(cfg *Config, chatID, threadID int64, kind, path, caption string) error {
	if err := sendMediaPin(cfg, chatID, threadID, kind, path, caption); err != nil {
		return err
	}
	logOutgoingMediaEvent(cfg, threadID, kind, path)
	return nil
}

// logOutgoingMediaEvent — событие исходящего вложения агента:
// файл из telegram_out/, ушедший в чат, появляется в таймлайне web UI как
// вложение (source: agent). Сессия не резолвится (личка/чужой топик) —
// тихо пропускаем: медиа-канал важнее журнала.
func logOutgoingMediaEvent(cfg *Config, threadID int64, kind, path string) {
	if cfg == nil || threadID == 0 || path == "" {
		return
	}
	name := getSessionByTopic(cfg, threadID)
	if name == "" {
		return
	}
	projectPath, err := getProjectPathForSession(cfg, name)
	if err != nil {
		return
	}
	rel, err := filepath.Rel(projectPath, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = filepath.Base(path)
	}
	attachKind := "document"
	if kind == "photo" || kind == "video" {
		attachKind = "image"
	}
	size := int64(0)
	if st, err := os.Stat(path); err == nil {
		size = st.Size()
	}
	appendSessionEvent(name, eventlog.Event{
		Source: eventlog.SourceSystem,
		Type:   eventlog.TypeAttachment,
		Text:   fmt.Sprintf("📤 %s", filepath.Base(path)),
		Meta: map[string]any{
			"path": rel, "name": filepath.Base(path), "kind": attachKind,
			"size": size, "source": "agent",
		},
	})
}

// sendMediaDirect — прямой транспорт для невежественных контекстов.
func sendMediaDirect(cfg *Config, chatID, threadID int64, kind, path, caption string) error {
	switch kind {
	case "photo":
		return notifySendPhoto(cfg, chatID, threadID, path, caption)
	case "voice":
		return notifySendVoice(cfg, chatID, threadID, path, caption)
	case "video":
		return notifySendVideo(cfg, chatID, threadID, path, caption)
	case "file", "document", "auto":
		if telegram.IsValidVideo(path) == nil {
			return notifySendVideo(cfg, chatID, threadID, path, caption)
		}
		return notifySendFile(cfg, chatID, threadID, path, caption)
	}
	return fmt.Errorf("%w: неизвестный вид вложения %q", pins.ErrBadRequest, kind)
}

// telegramMediaProvider — провайдер out.notify.media[telegram].
func telegramMediaProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	kind, _ := payload["kind"].(string)
	path, _ := payload["path"].(string)
	if strings.TrimSpace(path) == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: пустой path", pins.ErrBadRequest)
	}
	// Аудит beta r2 (CWE-59): медиа-путь от контейнерной сессии обязан
	// быть regular-файлом внутри корней сессии — иначе симлинк в
	// telegram_out читал бы произвольный host-файл и уносил в Telegram.
	if err := validateHostMediaPath(cfg, c.Session, path); err != nil {
		return pins.ProviderResult{}, fmt.Errorf("%w: %v", pins.ErrForbidden, err)
	}
	if !cfg.Enabled {
		return pins.ProviderResult{OK: true,
			Detail: map[string]any{"skipped": "telegram disabled"}}, nil
	}
	chatID, threadID, err := resolveNotifyTarget(cfg, c)
	if err != nil {
		return pins.ProviderResult{}, err
	}
	caption := pinString(payload["caption"])
	if err := sendMediaDirect(cfg, chatID, threadID, kind, path, caption); err != nil {
		return pins.ProviderResult{}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"chat_id": chatID, "thread_id": threadID, "kind": kind, "path": path,
	}}, nil
}

// resolveNotifyTarget — адресация уведомления: payload chat/thread →
// топик сессии → общий чат конфига. Не-owner вызов с session привязан к
// топику этой сессии: явный чужой thread_id/chat_id —
// отказ, иначе адресация форсится. Owner-вызовы (run.notify=own с явным
// thread) не меняются.
//
// : адресация сессии резолвится через ChannelRef
// (sessions.RefFor), аддитивные строковые payload-поля channel /
// thread_ref задают адрес транспорто-нейтрально; для telegram-провайдера
// они обязаны быть числовыми (иначе ErrUnsupported — не имитируем).
func resolveNotifyTarget(cfg *Config, c pins.Call) (int64, int64, error) {
	if err := bindNotifySession(cfg, c); err != nil {
		return 0, 0, err
	}
	payload := c.PayloadMap()
	chatID := pinInt64(payload["chat_id"])
	threadID := pinInt64(payload["thread_id"])
	channelRef := pinString(payload["channel"])
	threadRef := pinString(payload["thread_ref"])
	if session, _ := payload["session"].(string); session != "" {
		if info := cfg.Sessions[session]; info != nil {
			if ref, ok := sessions.RefFor(cfg, info, "telegram"); ok {
				// Зеркало LoadTo-синтеза: для TG ref.Thread == TopicID,
				// ref.Channel == GroupID — числовой путь не меняется.
				if threadID == 0 && threadRef == "" {
					threadRef = ref.Thread
				}
				if chatID == 0 && channelRef == "" {
					channelRef = ref.Channel
				}
			} else if threadID == 0 && threadRef == "" {
				threadID = info.TopicID
			}
			if chatID == 0 && channelRef == "" {
				channelRef = strconv.FormatInt(cfg.GroupID, 10)
			}
		}
	}
	if channelRef != "" {
		v, err := strconv.ParseInt(channelRef, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("%w: channel %q не является telegram chat id", pins.ErrUnsupported, channelRef)
		}
		if chatID == 0 {
			chatID = v
		}
	}
	if threadRef != "" {
		v, err := strconv.ParseInt(threadRef, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("%w: thread_ref %q не является telegram topic id", pins.ErrUnsupported, threadRef)
		}
		if threadID == 0 {
			threadID = v
		}
	}
	if chatID == 0 {
		chatID = cfg.GroupID
	}
	if chatID == 0 {
		return 0, 0, fmt.Errorf("%w: chat_id не определён", pins.ErrBadRequest)
	}
	return chatID, threadID, nil
}

// bindNotifySession —: не-owner вызов с session адресуется
// строго в топик этой сессии: явный чужой thread_id/chat_id — отказ
// (failed call попадает в pins.jsonl аудит шины), иначе адресация
// форсится. Контейнерный call-мост (caller hook) проходит:
// он уже форсит те же значения — это вторая линия защиты.
func bindNotifySession(cfg *Config, c pins.Call) error {
	if c.Session == "" || c.Caller.IsOwner() {
		return nil
	}
	payload := c.PayloadMap()
	info := cfg.Sessions[c.Session]
	if info == nil || info.TopicID == 0 {
		return fmt.Errorf("%w: session %q без топика", pins.ErrBadRequest, c.Session)
	}
	if tid := pinInt64(payload["thread_id"]); tid != 0 && tid != info.TopicID {
		return fmt.Errorf("%w: thread_id вне топика сессии %q", pins.ErrForbidden, c.Session)
	}
	if cid := pinInt64(payload["chat_id"]); cid != 0 && cid != cfg.GroupID {
		return fmt.Errorf("%w: chat_id вне группы", pins.ErrForbidden)
	}
	payload["thread_id"] = info.TopicID
	payload["chat_id"] = cfg.GroupID
	payload["session"] = c.Session
	return nil
}

// notifyAsyncViaPin — шов hooks.NotifyAsync: уведомление хук-процесса
// через пин в персистентную очередь. При любой проблеме шины — прямая
// очередь (тот же durable-путь, без потери уведомления).
func notifyAsyncViaPin(cfg *Config, chatID, threadID int64, text, dedupKey string) error {
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	//: в контейнере нет ни listener'а/outbox-воркера, ни
	// bot-токена — уведомление уходит на host через pins call-мост в
	// персистентную очередь (тот же durable-путь, что и у host-хуков).
	if inContainerFn() {
		payload := map[string]any{"text": text}
		if dedupKey != "" {
			payload["dedup_key"] = dedupKey
		}
		return callNotifyBridge("out.notify.text", "outbox", payload, 0)
	}
	if pinsBus == nil {
		return telegram.SendMessageAsync(cfg, chatID, threadID, text, dedupKey)
	}
	payload := map[string]any{"text": text, "chat_id": chatID, "thread_id": threadID}
	if dedupKey != "" {
		payload["dedup_key"] = dedupKey
	}
	ctx, cancel := context.WithTimeout(context.Background(), notifyEnqueueTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.notify.text",
		Target:  "outbox",
		Caller:  pins.Principal{Kind: pins.PrincipalHook},
		Payload: payload,
	})
	if err != nil || !res.OK {
		return telegram.SendMessageAsync(cfg, chatID, threadID, text, dedupKey)
	}
	return nil
}

// pinInt64 приводит значение payload (JSON-число/строка/float64) к int64.
func pinInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	case string:
		var i int64
		if _, err := fmt.Sscanf(strings.TrimSpace(n), "%d", &i); err == nil {
			return i
		}
	}
	return 0
}

// editMessageKeepKeyboard — правка текста с ПЕРЕВЕШИВАНИЕМ кнопок
// (per-пунктные вердикты: edit без reply_markup сносит разметку —
// пересобираем itemized-клавиатуру и прикладываем заново).
func editMessageKeepKeyboard(cfg *Config, chatID int64, messageID int, text string, buttons []any) {
	if cfg == nil || !cfg.Enabled {
		return
	}
	if pinsBus == nil {
		notifyEditRemoveKeyboard(cfg, chatID, messageID, text)
		return
	}
	payload := map[string]any{
		"text": text, "chat_id": chatID, "message_id": int64(messageID),
	}
	if buttons != nil {
		payload["buttons"] = buttons
	}
	ctx, cancel := context.WithTimeout(context.Background(), notifyCallTimeout)
	defer cancel()
	call := pins.Call{Pin: "out.notify.edit", Target: "telegram", Payload: payload}
	if _, err := pinsBus.Call(ctx, call); err != nil {
		logDebug("out.notify.edit keep-kb: %v", err)
	}
}
