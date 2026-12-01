package main

// policy_gate_test.go P0: тесты единого policy-гейта
// handleUpdate: self-filter, deny (без пина и текста), polite-троттл,
// observer, operator-фильтр, owner-контур.

import (
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// activateGateTestBus — шина с зарегистрированным in.telegram.update;
// возвращает функцию слива событий подписки.
func activateGateTestBus(t *testing.T) func() []pins.Event {
	t.Helper()
	isolateConfigStore(t)
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	oldBus, oldActive := pinsBus, pinsBusActive
	pinsBus, pinsBusActive = bus, true
	t.Cleanup(func() { pinsBus, pinsBusActive = oldBus, oldActive })
	sub, err := bus.SubscribeInternal("in.telegram.update", 16)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	return func() []pins.Event {
		evs, _ := sub.Poll()
		if len(evs) > 16 {
			t.Fatalf("слишком много событий: %d", len(evs))
		}
		return evs
	}
}

// captureSends — подмена sendMessage/answerCallbackQuery: собирает тексты.
func captureSends(t *testing.T) *[]string {
	t.Helper()
	sent := &[]string{}
	oldSend, oldAnswer := sendMessage, answerCallbackQuery
	sendMessage = func(_ *Config, _, _ int64, text string) error {
		*sent = append(*sent, text)
		return nil
	}
	answerCallbackQuery = func(_ *config.Config, _ string, _ ...string) {}
	t.Cleanup(func() { sendMessage, answerCallbackQuery = oldSend, oldAnswer })
	return sent
}

// isolateConfigStore — пустой store: maybeRefreshConfig внутри обработчиков
// не должен видеть (и тем более менять) реальный ~/.godpack.json.
func isolateConfigStore(t *testing.T) {
	t.Helper()
	old := configStore
	configStore = config.NewStore(nil)
	t.Cleanup(func() { configStore = old })
}

func resetDenyThrottle(t *testing.T) {
	t.Helper()
	denyAuditTGMu.Lock()
	oldSeen := denyAuditTGSeen
	denyAuditTGSeen = map[string]time.Time{}
	denyAuditTGMu.Unlock()
	t.Cleanup(func() {
		denyAuditTGMu.Lock()
		denyAuditTGSeen = oldSeen
		denyAuditTGMu.Unlock()
	})
}

func gateMsg(from int64, chatType string) TelegramMessage {
	var msg TelegramMessage
	msg.From.ID = from
	msg.Chat.ID = -100
	msg.Chat.Type = chatType
	msg.MessageThreadID = 42
	msg.Text = "секретный текст"
	return msg
}

// Deny-принципал: пин не публикуется (текст не утекает в шину), один
// polite-ответ в окне, аудит без текста.
func TestGateDenyNoPinPoliteThrottled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	drain := activateGateTestBus(t)
	sent := captureSends(t)
	resetDenyThrottle(t)

	cfg := &Config{ChatID: 1}
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: gateMsg(2, "supergroup")}); got != nil {
		t.Fatalf("deny: handleUpdate = %v, want nil", got)
	}
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: gateMsg(2, "supergroup")}); got != nil {
		t.Fatalf("deny (2): handleUpdate = %v, want nil", got)
	}
	if evs := drain(); len(evs) != 0 {
		t.Fatalf("пин для deny-принципала опубликован: %d событий", len(evs))
	}
	if len(*sent) != 1 {
		t.Fatalf("polite-ответов %d, want 1 (throttled)", len(*sent))
	}
	if (*sent)[0] != denyPoliteText {
		t.Fatalf("polite-ответ = %q, без цитирования входящего", (*sent)[0])
	}
	// Аудит без текста входящего.
	lg, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	rr, err := lg.ReadTail(eventlog.SystemSession, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 1 {
		t.Fatalf("аудит: %d событий, want 1", len(rr.Events))
	}
	for _, ev := range rr.Events {
		if containsSecret(ev) {
			t.Fatalf("аудит содержит текст входящего: %+v", ev)
		}
	}
}

func containsSecret(ev eventlog.Event) bool {
	return stringContains(ev.Text, "секретный") || stringContains(actionOf(ev), "секретный")
}

// маленькие хелперы, чтобы не тянуть strings ради двух вызовов.
func stringContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func actionOf(ev eventlog.Event) string {
	if ev.Meta == nil {
		return ""
	}
	if a, ok := ev.Meta["action"].(string); ok {
		return a
	}
	return ""
}

// Личка от неизвестного — deny-silent: ни пина, ни ответа, ни отправки.
func TestGateDenySilentPrivate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	drain := activateGateTestBus(t)
	sent := captureSends(t)
	resetDenyThrottle(t)

	cfg := &Config{ChatID: 1}
	var msg TelegramMessage
	msg.From.ID = 2
	msg.Chat.ID = 2
	msg.Chat.Type = "private"
	msg.Text = "hello"
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: msg}); got != nil {
		t.Fatalf("silent deny: %v", got)
	}
	if evs := drain(); len(evs) != 0 {
		t.Fatalf("пин опубликован: %d", len(evs))
	}
	if len(*sent) != 0 {
		t.Fatalf("silent deny отправил сообщение: %q", *sent)
	}
}

// Self-filter: боты и канальные посты отсекаются до пина, аудита и ответа.
func TestGateSelfFilter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	drain := activateGateTestBus(t)
	sent := captureSends(t)
	resetDenyThrottle(t)

	cfg := &Config{ChatID: 1}
	botMsg := gateMsg(3, "supergroup")
	botMsg.From.IsBot = true
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: botMsg}); got != nil {
		t.Fatalf("bot: %v", got)
	}
	chanMsg := gateMsg(3, "supergroup")
	chanMsg.SenderChat = senderChatFixture(-100)
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: chanMsg}); got != nil {
		t.Fatalf("sender_chat: %v", got)
	}
	if evs := drain(); len(evs) != 0 {
		t.Fatalf("пин для self-источника: %d", len(evs))
	}
	if len(*sent) != 0 {
		t.Fatalf("ответ self-источнику: %q", *sent)
	}
	// И аудита нет (self-deny шум исчез).
	lg, _ := eventlog.Default()
	if lg != nil {
		rr, err := lg.ReadTail(eventlog.SystemSession, 10)
		if err == nil && len(rr.Events) != 0 {
			t.Fatalf("аудит для self-источника: %d", len(rr.Events))
		}
	}
}

// Observer-чат: входящее игнорируется, пина и ответа нет.
func TestGateObserver(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	drain := activateGateTestBus(t)
	sent := captureSends(t)
	resetDenyThrottle(t)

	cfg := &Config{ChatID: 1, ObserverChatID: 777}
	var msg TelegramMessage
	msg.From.ID = 9
	msg.Chat.ID = 777
	msg.Chat.Type = "group"
	msg.Text = "hi"
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: msg}); got != nil {
		t.Fatalf("observer: %v", got)
	}
	if evs := drain(); len(evs) != 0 {
		t.Fatalf("пин в observer-чате: %d", len(evs))
	}
	if len(*sent) != 0 {
		t.Fatalf("ответ наблюдателю: %q", *sent)
	}
}

// Owner-контур не изменился: сообщение проходит гейт, пин публикуется.
func TestGateOwnerPasses(t *testing.T) {
	drain := activateGateTestBus(t)
	sent := captureSends(t)
	resetDenyThrottle(t)

	cfg := &Config{ChatID: 1}
	// Владелец с текстом в топике: гейт пропускает (возврат может быть
	// non-nil — снапшот конфига для цикла), пин публикуется.
	handleUpdate(cfg, TelegramUpdateItem{Message: gateMsg(1, "supergroup")})
	evs := drain()
	if len(evs) != 1 {
		t.Fatalf("пин владельца: %d событий, want 1", len(evs))
	}
	// Пустой текст после trim — прежний выход до маршрутизации, пин был.
	empty := gateMsg(1, "supergroup")
	empty.Text = "   "
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: empty}); got != nil {
		t.Fatalf("owner empty: %v", got)
	}
	if evs := drain(); len(evs) != 1 {
		t.Fatalf("пин пустого текста владельца: %d, want 1", len(evs))
	}
	// Единственная отправка — прежний ответ «No session linked»
	// (топика 42 в пустом конфиге нет): owner-контур не изменился.
	if len(*sent) != 1 || (*sent)[0] != "⚠️ No session linked to this topic. Use /new <name> to create one." {
		t.Fatalf("отправки владельца: %q", *sent)
	}
}

// Operator: read-only команда проходит фильтр, остальное — polite-deny
// без пина.
func TestGateOperatorReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	drain := activateGateTestBus(t)
	captureSends(t)
	resetDenyThrottle(t)

	cfg := &Config{ChatID: 1}
	cfg.Policy.Principals = append(cfg.Policy.Principals,
		tgcPrincipal{Transport: "telegram", User: "5", Role: "operator"}.p())

	op := gateMsg(5, "supergroup")
	op.Text = "/stats"
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: op}); got != nil {
		// /stats без сессии в личке… в группе dispatch может вернуть конфиг;
		// главное — гейт пропустил (не nil из-за deny).
		_ = got
	}
	if evs := drain(); len(evs) != 1 {
		t.Fatalf("пин команды оператора: %d, want 1", len(evs))
	}

	// Не-команда (доставка в сессию) — привилегия owner.
	op2 := gateMsg(5, "supergroup")
	op2.Text = "запиши в сессию"
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: op2}); got != nil {
		t.Fatalf("operator text: %v", got)
	}
	if evs := drain(); len(evs) != 0 {
		t.Fatalf("пин доставки оператора: %d, want 0", len(evs))
	}
}

// tgcPrincipal — компактная сборка Principal для тестов.
type tgcPrincipal struct {
	Transport, Channel, User, Role string
}

func (p tgcPrincipal) p() config.Principal {
	return config.Principal{Transport: p.Transport, Channel: p.Channel, User: p.User, Role: p.Role}
}

// senderChatFixture — значение для TelegramMessage.SenderChat (анонимный
// структурный тип с json-тегом).
func senderChatFixture(id int64) *struct {
	ID int64 `json:"id"`
} {
	return &struct {
		ID int64 `json:"id"`
	}{ID: id}
}

func TestOperatorCommandAllowed(t *testing.T) {
	if !operatorCommandAllowed("/stats") || !operatorCommandAllowed("/last name") {
		t.Fatalf("read-only команды обязаны проходить")
	}
	if operatorCommandAllowed("просто текст") || operatorCommandAllowed("/new x /tmp") || operatorCommandAllowed("/stop name") {
		t.Fatalf("не-read-only не должно проходить")
	}
}

// Явная deny-запись для известного человека в личке — polite.
func TestGateExplicitDenyPolite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	sent := captureSends(t)
	resetDenyThrottle(t)
	drain := activateGateTestBus(t)

	cfg := &Config{ChatID: 1}
	cfg.Policy.Principals = append(cfg.Policy.Principals,
		tgcPrincipal{Transport: "telegram", User: "7", Role: "deny"}.p())
	var msg TelegramMessage
	msg.From.ID = 7
	msg.Chat.ID = 7
	msg.Chat.Type = "private"
	msg.Text = "привет"
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: msg}); got != nil {
		t.Fatalf("explicit deny: %v", got)
	}
	if len(*sent) != 1 || (*sent)[0] != denyPoliteText {
		t.Fatalf("explicit deny polite: %q", *sent)
	}
	if evs := drain(); len(evs) != 0 {
		t.Fatalf("пин для explicit deny: %d", len(evs))
	}
}
