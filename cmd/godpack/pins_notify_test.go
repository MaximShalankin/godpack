package main

// pins_notify_test.go — Ф2 срез 1: sendNotify идёт через
// out.notify.text[telegram]; telegram-провайдер адресует топик/чат и
// уважает enabled (S2).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/tgoutbox"
)

// activateNotifyTestBus поднимает in-process шину без audit-файла и
// подменяет живой конфиг провайдера.
func activateNotifyTestBus(t *testing.T, cfg *Config) {
	t.Helper()
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	if err := bus.RegisterProvider("out.notify.text", "telegram", telegramNotifyProvider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.edit", "telegram", telegramEditProvider); err != nil {
		t.Fatalf("register edit provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.media", "telegram", telegramMediaProvider); err != nil {
		t.Fatalf("register media provider: %v", err)
	}

	oldBus, oldActive, oldCfg := pinsBus, pinsBusActive, pinsLiveConfig
	pinsBus = bus
	pinsBusActive = true
	pinsLiveConfig = func() *Config { return cfg }
	t.Cleanup(func() {
		pinsBus, pinsBusActive, pinsLiveConfig = oldBus, oldActive, oldCfg
	})
}

// recordNotifySend подменяет транспорт и возвращает указатель на запись.
func recordNotifySend(t *testing.T) *struct {
	calls        int
	chat, thread int64
	text         string
	err          error
} {
	t.Helper()
	got := &struct {
		calls        int
		chat, thread int64
		text         string
		err          error
	}{}
	old := notifyTelegramSend
	notifyTelegramSend = func(_ *Config, chatID, threadID int64, text string) (int64, error) {
		got.calls++
		got.chat, got.thread, got.text = chatID, threadID, text
		return int64(900 + got.calls), got.err
	}
	t.Cleanup(func() { notifyTelegramSend = old })
	return got
}

func TestSendNotifyRoutesThroughPin(t *testing.T) {
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})
	got := recordNotifySend(t)

	if err := sendNotify(&Config{Enabled: true}, -100, 7, "привет"); err != nil {
		t.Fatalf("sendNotify: %v", err)
	}
	if got.calls != 1 {
		t.Fatalf("transport calls = %d, want 1", got.calls)
	}
	if got.chat != -100 || got.thread != 7 || got.text != "привет" {
		t.Fatalf("sent chat=%d thread=%d text=%q", got.chat, got.thread, got.text)
	}
}

func TestSendNotifyActualConfigGate(t *testing.T) {
	// cfg адаптера включён (иначе гейт старый), но живой конфиг listener'а
	// выключен — провайдер обязан промолчать без ошибки.
	activateNotifyTestBus(t, &Config{Enabled: false, GroupID: -100})
	got := recordNotifySend(t)

	if err := sendNotify(&Config{Enabled: true}, -100, 7, "тихо"); err != nil {
		t.Fatalf("sendNotify: %v", err)
	}
	if got.calls != 0 {
		t.Fatalf("transport calls = %d, want 0 (disabled)", got.calls)
	}
}

func TestSendNotifyAdapterGateSkipsPin(t *testing.T) {
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})
	got := recordNotifySend(t)

	// Старый гейт до вызова пина: выключенный cfg не доходит до шины.
	if err := sendNotify(&Config{Enabled: false}, -100, 7, "тихо"); err != nil {
		t.Fatalf("sendNotify: %v", err)
	}
	if got.calls != 0 {
		t.Fatalf("transport calls = %d, want 0", got.calls)
	}
}

func TestNotifyProviderSessionTopic(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100, Sessions: map[string]*SessionInfo{
		"proj": {TopicID: 42},
	}}
	activateNotifyTestBus(t, cfg)
	got := recordNotifySend(t)

	res, err := pinsBus.Call(context.Background(), pins.Call{
		Pin:     "out.notify.text",
		Target:  "telegram",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner},
		Payload: map[string]any{"text": "сессия", "session": "proj"},
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.OK {
		t.Fatalf("call failed: %s", res.Error)
	}
	if got.chat != -100 || got.thread != 42 {
		t.Fatalf("sent chat=%d thread=%d, want -100/42", got.chat, got.thread)
	}
	//: провайдер возвращает message_id (мосту контейнера и
	// 🔧-сообщениям нужен id для последующей правки).
	if len(res.Results) != 1 || pinInt64(res.Results[0].Detail["message_id"]) != 901 {
		t.Fatalf("results=%+v, want message_id=901", res.Results)
	}
}

func TestNotifyProviderTransportError(t *testing.T) {
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})
	got := recordNotifySend(t)
	got.err = errors.New("boom")

	if err := sendNotify(&Config{Enabled: true}, -100, 7, "ошибка"); err == nil {
		t.Fatal("sendNotify вернул nil, ожидалась ошибка транспорта")
	}
}

func TestNotifyProviderMissingChat(t *testing.T) {
	activateNotifyTestBus(t, &Config{Enabled: true})
	recordNotifySend(t)

	if err := sendNotify(&Config{Enabled: true}, 0, 0, "некуда"); err == nil {
		t.Fatal("sendNotify вернул nil, ожидалась ошибка адресации")
	}
}

func TestEditMessageRoutesThroughPin(t *testing.T) {
	stubHostContainer(t)
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})

	var got struct {
		chat, message, thread int64
		text                  string
	}
	old := notifyEditSend
	notifyEditSend = func(_ *Config, chatID, messageID, threadID int64, text string) error {
		got.chat, got.message, got.thread, got.text = chatID, messageID, threadID, text
		return nil
	}
	t.Cleanup(func() { notifyEditSend = old })

	if err := editMessage(&Config{Enabled: true}, -100, 55, 7, "правка"); err != nil {
		t.Fatalf("editMessage: %v", err)
	}
	if got.chat != -100 || got.message != 55 || got.thread != 7 || got.text != "правка" {
		t.Fatalf("edit got %+v", got)
	}
}

func TestEditMessageRemoveKeyboardRoutesThroughPin(t *testing.T) {
	stubHostContainer(t)
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})

	var got struct {
		chat, message int64
		text          string
	}
	old := notifyEditRemoveKeyboard
	notifyEditRemoveKeyboard = func(_ *Config, chatID int64, messageID int, text string) {
		got.chat, got.message, got.text = chatID, int64(messageID), text
	}
	t.Cleanup(func() { notifyEditRemoveKeyboard = old })

	editMessageRemoveKeyboard(&Config{Enabled: true}, -100, 55, "⏹ закрыто")
	if got.chat != -100 || got.message != 55 || got.text != "⏹ закрыто" {
		t.Fatalf("edit remove got %+v", got)
	}
}

func TestEditProviderHonorsLiveEnabled(t *testing.T) {
	stubHostContainer(t)
	activateNotifyTestBus(t, &Config{Enabled: false, GroupID: -100})
	var calls int
	old := notifyEditSend
	notifyEditSend = func(*Config, int64, int64, int64, string) error { calls++; return nil }
	t.Cleanup(func() { notifyEditSend = old })

	if err := editMessage(&Config{Enabled: true}, -100, 55, 7, "тихо"); err != nil {
		t.Fatalf("editMessage: %v", err)
	}
	if calls != 0 {
		t.Fatalf("transport calls = %d, want 0", calls)
	}
}

func TestEditProviderMissingMessageID(t *testing.T) {
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})
	old := notifyEditSend
	notifyEditSend = func(*Config, int64, int64, int64, string) error { return nil }
	t.Cleanup(func() { notifyEditSend = old })

	if err := editMessage(&Config{Enabled: true}, -100, 0, 7, "без id"); err == nil {
		t.Fatal("ожидалась ошибка валидации message_id")
	}
}

func TestSendPhotoRoutesThroughPin(t *testing.T) {
	stubHostContainer(t)
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})

	var got struct {
		chat, thread  int64
		path, caption string
	}
	old := notifySendPhoto
	notifySendPhoto = func(_ *Config, chatID, threadID int64, path, caption string) error {
		got.chat, got.thread, got.path, got.caption = chatID, threadID, path, caption
		return nil
	}
	t.Cleanup(func() { notifySendPhoto = old })

	if err := sendPhoto(&Config{Enabled: true}, -100, 7, "/tmp/a.png", "скрин"); err != nil {
		t.Fatalf("sendPhoto: %v", err)
	}
	if got.chat != -100 || got.thread != 7 || got.path != "/tmp/a.png" || got.caption != "скрин" {
		t.Fatalf("media got %+v", got)
	}
}

func TestSendFileAutoAlreadySentRoutesThroughPin(t *testing.T) {
	stubHostContainer(t)
	activateNotifyTestBus(t, &Config{Enabled: true, GroupID: -100})

	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("text"), 0600); err != nil {
		t.Fatal(err)
	}
	var files, videos int
	oldFile, oldVideo := notifySendFile, notifySendVideo
	notifySendFile = func(*Config, int64, int64, string, string) error { files++; return nil }
	notifySendVideo = func(*Config, int64, int64, string, string) error { videos++; return nil }
	t.Cleanup(func() { notifySendFile, notifySendVideo = oldFile, oldVideo })

	if err := sendFile(&Config{Enabled: true}, -100, 7, path, ""); err != nil {
		t.Fatalf("sendFile: %v", err)
	}
	if files != 1 || videos != 0 {
		t.Fatalf("files=%d videos=%d, want 1/0", files, videos)
	}
}

func TestMediaProviderHonorsLiveEnabled(t *testing.T) {
	stubHostContainer(t)
	activateNotifyTestBus(t, &Config{Enabled: false, GroupID: -100})
	var calls int
	old := notifySendPhoto
	notifySendPhoto = func(*Config, int64, int64, string, string) error { calls++; return nil }
	t.Cleanup(func() { notifySendPhoto = old })

	if err := sendPhoto(&Config{Enabled: true}, -100, 7, "/tmp/a.png", ""); err != nil {
		t.Fatalf("sendPhoto: %v", err)
	}
	if calls != 0 {
		t.Fatalf("transport calls = %d, want 0", calls)
	}
}

// activateOutboxTestBus поднимает шину с провайдером outbox.
func activateOutboxTestBus(t *testing.T, cfg *Config, withProvider bool) {
	t.Helper()
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	if withProvider {
		if err := bus.RegisterProvider("out.notify.text", "outbox", outboxNotifyProvider); err != nil {
			t.Fatalf("provider outbox: %v", err)
		}
	}
	oldBus, oldCfg := pinsBus, pinsLiveConfig
	pinsBus = bus
	pinsLiveConfig = func() *Config { return cfg }
	t.Cleanup(func() { pinsBus, pinsLiveConfig = oldBus, oldCfg })
}

func TestNotifyAsyncViaPinQueues(t *testing.T) {
	stubHostContainer(t)
	isolateHome(t)
	cfg := &Config{Enabled: true, GroupID: -100}
	activateOutboxTestBus(t, cfg, true)

	if err := notifyAsyncViaPin(cfg, -100, 7, "контекст хука", "fp-1"); err != nil {
		t.Fatalf("notifyAsyncViaPin: %v", err)
	}
	entries, err := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}.List()
	if err != nil {
		t.Fatalf("outbox list: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.ChatID != -100 || e.ThreadID != 7 || e.Text != "контекст хука" || e.DedupKey != "fp-1" {
		t.Fatalf("entry = %+v", e)
	}
}

// bridgeCallRecord — ловушка callPinViaBridge (контейнерные ветки
// ): запоминает вызовы, отдаёт настроенный результат.
type bridgeCallRecord struct {
	calls   []bridgeCall
	res     pins.Result
	err     error
	noCalls bool // если true — тест ожидает отсутствие вызовов
}

type bridgeCall struct {
	pin, target string
	payload     map[string]any
	timeout     time.Duration
}

func stubPinBridge(t *testing.T) *bridgeCallRecord {
	t.Helper()
	rec := &bridgeCallRecord{res: pins.Result{OK: true, Status: pins.OpSucceeded}}
	old := callPinViaBridge
	callPinViaBridge = func(pin, target string, payload map[string]any, timeout time.Duration) (pins.Result, error) {
		rec.calls = append(rec.calls, bridgeCall{pin, target, payload, timeout})
		return rec.res, rec.err
	}
	t.Cleanup(func() { callPinViaBridge = old })
	return rec
}

func TestNotifyAsyncContainerBridge(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)
	oldSend := notifyTelegramSend
	notifyTelegramSend = func(_ *Config, chat, thread int64, text string) (int64, error) {
		t.Fatal("прямой транспорт из контейнера (bot-токена нет)")
		return 0, nil
	}
	t.Cleanup(func() { notifyTelegramSend = oldSend })

	cfg := &Config{Enabled: true, GroupID: -100}
	if err := notifyAsyncViaPin(cfg, -100, 7, "через мост", "fp1"); err != nil {
		t.Fatalf("notifyAsyncViaPin: %v", err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("bridge calls = %d", len(rec.calls))
	}
	c := rec.calls[0]
	if c.pin != "out.notify.text" || c.target != "outbox" {
		t.Fatalf("call = %+v", c)
	}
	if c.payload["text"] != "через мост" || c.payload["dedup_key"] != "fp1" {
		t.Fatalf("payload = %v", c.payload)
	}
	// Адресацию контейнер не передаёт — её форсит host-ACL.
	if _, ok := c.payload["chat_id"]; ok {
		t.Fatalf("payload с chat_id: %v", c.payload)
	}
	entries, _ := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}.List()
	if len(entries) != 0 {
		t.Fatalf("container notify queued to local outbox: %+v", entries)
	}
}

func TestEditMessageContainerBridge(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)

	cfg := &Config{Enabled: true, GroupID: -100}
	if err := editMessage(cfg, -100, 55, 7, "правка"); err != nil {
		t.Fatalf("editMessage: %v", err)
	}
	editMessageRemoveKeyboard(cfg, -100, 56, "снять кнопки")
	if len(rec.calls) != 2 {
		t.Fatalf("bridge calls = %d", len(rec.calls))
	}
	if rec.calls[0].pin != "out.notify.edit" || pinInt64(rec.calls[0].payload["message_id"]) != 55 {
		t.Fatalf("call0 = %+v", rec.calls[0])
	}
	if rec.calls[1].payload["remove_keyboard"] != true || pinInt64(rec.calls[1].payload["message_id"]) != 56 {
		t.Fatalf("call1 = %+v", rec.calls[1])
	}
}

func TestSendMediaPinContainerBridge(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)

	cfg := &Config{Enabled: true, GroupID: -100}
	if err := sendMediaPin(cfg, -100, 7, "photo", "/tmp/pic.png", "подпись"); err != nil {
		t.Fatalf("sendMediaPin: %v", err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("bridge calls = %d", len(rec.calls))
	}
	c := rec.calls[0]
	if c.pin != "out.notify.media" || c.target != "telegram" {
		t.Fatalf("call = %+v", c)
	}
	if c.payload["kind"] != "photo" || c.payload["path"] != "/tmp/pic.png" || c.payload["caption"] != "подпись" {
		t.Fatalf("payload = %v", c.payload)
	}
	// Медиа ждёт дольше дефолта: загрузка на host'е до 5 минут.
	if c.timeout != notifyMediaTimeout {
		t.Fatalf("timeout = %v, want %v", c.timeout, notifyMediaTimeout)
	}
}

func TestNotifyAsyncViaPinHonorsLiveEnabled(t *testing.T) {
	stubHostContainer(t)
	isolateHome(t)
	cfg := &Config{Enabled: false, GroupID: -100}
	activateOutboxTestBus(t, cfg, true)

	if err := notifyAsyncViaPin(&Config{Enabled: true}, -100, 7, "тихо", ""); err != nil {
		t.Fatalf("notifyAsyncViaPin: %v", err)
	}
	entries, _ := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}.List()
	if len(entries) != 0 {
		t.Fatalf("entries = %d, want 0 (disabled)", len(entries))
	}
}

func TestNotifyAsyncViaPinFallsBackWhenNoProvider(t *testing.T) {
	stubHostContainer(t)
	isolateHome(t)
	cfg := &Config{Enabled: true, GroupID: -100}
	activateOutboxTestBus(t, cfg, false)

	if err := notifyAsyncViaPin(cfg, -100, 7, "через fallback", ""); err != nil {
		t.Fatalf("notifyAsyncViaPin: %v", err)
	}
	entries, _ := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}.List()
	if len(entries) != 1 || entries[0].Text != "через fallback" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestBindNotifySession(t *testing.T) {
	cfg := &Config{
		GroupID: -100,
		Sessions: map[string]*SessionInfo{
			"alpha":   {TopicID: 111},
			"beta":    {TopicID: 222},
			"notopic": {},
		},
	}
	external := pins.Principal{Kind: pins.PrincipalExternal, ID: "tok", Projects: []string{"alpha"}}
	hook := pins.Principal{Kind: pins.PrincipalHook, ID: "alpha"}
	owner := pins.Principal{Kind: pins.PrincipalOwner, ID: "core"}

	mkCall := func(caller pins.Principal, session string, payload map[string]any) pins.Call {
		return pins.Call{Pin: "out.notify.text", Caller: caller, Session: session, Payload: payload}
	}

	// external + чужой thread → forbidden.
	c := mkCall(external, "alpha", map[string]any{"thread_id": 222})
	if err := bindNotifySession(cfg, c); !errors.Is(err, pins.ErrForbidden) {
		t.Fatalf("foreign thread: %v", err)
	}
	// external + свой thread → ok, адресация форснута.
	c = mkCall(external, "alpha", map[string]any{"thread_id": 111})
	if err := bindNotifySession(cfg, c); err != nil {
		t.Fatalf("own thread: %v", err)
	}
	p := c.PayloadMap()
	if pinInt64(p["thread_id"]) != 111 || pinInt64(p["chat_id"]) != -100 || p["session"] != "alpha" {
		t.Fatalf("forced addressing: %v", p)
	}
	// external без thread → форс в топик сессии.
	c = mkCall(external, "alpha", map[string]any{})
	if err := bindNotifySession(cfg, c); err != nil {
		t.Fatalf("no thread: %v", err)
	}
	if pinInt64(c.PayloadMap()["thread_id"]) != 111 {
		t.Fatalf("thread not forced: %v", c.PayloadMap())
	}
	// external + чужой chat → forbidden.
	c = mkCall(external, "alpha", map[string]any{"chat_id": -999})
	if err := bindNotifySession(cfg, c); !errors.Is(err, pins.ErrForbidden) {
		t.Fatalf("foreign chat: %v", err)
	}
	// hook (call-мост) с уже форснутыми значениями → ok.
	c = mkCall(hook, "alpha", map[string]any{"thread_id": 111, "chat_id": -100})
	if err := bindNotifySession(cfg, c); err != nil {
		t.Fatalf("bridge caller: %v", err)
	}
	// hook + чужой thread → тоже forbidden (вторая линия защиты).
	c = mkCall(hook, "alpha", map[string]any{"thread_id": 222})
	if err := bindNotifySession(cfg, c); !errors.Is(err, pins.ErrForbidden) {
		t.Fatalf("hook foreign thread: %v", err)
	}
	// owner + явный чужой thread → без изменений (run.notify=own).
	c = mkCall(owner, "alpha", map[string]any{"thread_id": 222})
	if err := bindNotifySession(cfg, c); err != nil {
		t.Fatalf("owner must be untouched: %v", err)
	}
	if pinInt64(c.PayloadMap()["thread_id"]) != 222 {
		t.Fatalf("owner thread rewritten: %v", c.PayloadMap())
	}
	// session без топика → bad request.
	c = mkCall(external, "notopic", map[string]any{})
	if err := bindNotifySession(cfg, c); !errors.Is(err, pins.ErrBadRequest) {
		t.Fatalf("session without topic: %v", err)
	}
	// без session — не привязываем (старое поведение).
	c = mkCall(external, "", map[string]any{"thread_id": 222})
	if err := bindNotifySession(cfg, c); err != nil {
		t.Fatalf("no session must pass: %v", err)
	}
}
