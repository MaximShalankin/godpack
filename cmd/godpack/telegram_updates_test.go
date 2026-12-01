package main

//: тесты выделенного из listen() обработчика апдейтов.
// Глубокие ветки (колбэки, доставка в топик) требуют Telegram/tmux — они
// покрываются live-приёмкой раскатки; здесь — чистые функции и гейты,
// которые можно проверять без побочных эффектов.

import (
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestStripBotMention(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/ping@botname", "/ping"},                   // упоминание без аргументов
		{"/ping@botname arg", "/ping arg"},           // упоминание + аргумент
		{"/new@bot name /tmp/x", "/new name /tmp/x"}, // упоминание в команде с путём
		{"/cmd@", "/cmd"},                            // пустое упоминание в конце
		{"/cmd arg@host", "/cmd arg@host"},           // @ внутри аргумента — не трогаем
		{"просто текст @bot", "просто текст @bot"},   // не команда — не трогаем
		{"/cmd  ", "/cmd"},                           // трим хвостовых пробелов
	}
	for _, c := range cases {
		if got := stripBotMention(c.in); got != c.want {
			t.Errorf("stripBotMention(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Неавторизованный отправитель игнорируется целиком: handleUpdate не должен
// ничего делать (и тем более ничего не отправлять) до проверки From.ID.
func TestHandleUpdateAuthGate(t *testing.T) {
	// добавил персистентный аудит отказа входящему
	// (auditIncomingDeny → eventlog.Default) — без изоляции тест писал
	// в реальный ~/.godpack-logs.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)

	cfg := &Config{ChatID: 1}

	var msg TelegramMessage
	msg.From.ID = 2 // чужой
	msg.Chat.ID = 1
	msg.Chat.Type = "supergroup"
	msg.MessageThreadID = 42
	msg.Text = "hello"
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: msg}); got != nil {
		t.Errorf("unauthorized message: handleUpdate = %v, want nil", got)
	}

	// Авторизованный, но пустой текст: выход до всякой маршрутизации.
	msg.From.ID = 1
	msg.Text = "   "
	if got := handleUpdate(cfg, TelegramUpdateItem{Message: msg}); got != nil {
		t.Errorf("empty text: handleUpdate = %v, want nil", got)
	}
}

// : аудит отказов входящим throttled — одна запись в окно (1 мин)
// на ключ (chat, from, kind); после окна — снова пишется. Проверяется
// подсчётом событий в _system.jsonl под изолированным HOME.
func TestAuditIncomingDenyThrottled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)

	nowVal := time.Date(2026, 11, 26, 18, 0, 0, 0, time.Local)
	denyAuditTGMu.Lock()
	oldSeen, oldNow := denyAuditTGSeen, denyAuditTGNow
	denyAuditTGSeen = map[string]time.Time{}
	denyAuditTGNow = func() time.Time { return nowVal }
	denyAuditTGMu.Unlock()
	defer func() {
		denyAuditTGMu.Lock()
		denyAuditTGSeen, denyAuditTGNow = oldSeen, oldNow
		denyAuditTGMu.Unlock()
	}()

	countSystem := func() int {
		t.Helper()
		lg, err := eventlog.Default()
		if err != nil {
			t.Fatal(err)
		}
		rr, err := lg.ReadTail(eventlog.SystemSession, 100)
		if err != nil {
			t.Fatal(err)
		}
		return len(rr.Events)
	}

	auditIncomingDeny("message", 100, 200)
	auditIncomingDeny("message", 100, 200) // дубль в окне — подавлен
	auditIncomingDeny("message", 100, 200)
	if got := countSystem(); got != 1 {
		t.Fatalf("дубли в окне обязаны схлопываться в одно событие: %d", got)
	}
	// Другой kind — другой ключ, новое событие.
	auditIncomingDeny("callback", 100, 200)
	// Другой отправитель — тоже новый ключ.
	auditIncomingDeny("message", 100, 201)
	if got := countSystem(); got != 3 {
		t.Fatalf("новый ключ = новое событие: %d", got)
	}
	// Окно истекло — тот же ключ пишется снова.
	nowVal = nowVal.Add(2 * time.Minute)
	auditIncomingDeny("message", 100, 200)
	if got := countSystem(); got != 4 {
		t.Fatalf("после окна событие обязано писаться: %d", got)
	}
}

// : тот же throttle у аудита чата наблюдателя — ключ (chat, from).
func TestAuditObserverTelegramThrottled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)

	nowVal := time.Date(2026, 11, 26, 18, 0, 0, 0, time.Local)
	denyAuditTGMu.Lock()
	oldSeen, oldNow := denyAuditTGSeen, denyAuditTGNow
	denyAuditTGSeen = map[string]time.Time{}
	denyAuditTGNow = func() time.Time { return nowVal }
	denyAuditTGMu.Unlock()
	defer func() {
		denyAuditTGMu.Lock()
		denyAuditTGSeen, denyAuditTGNow = oldSeen, oldNow
		denyAuditTGMu.Unlock()
	}()

	countSystem := func() int {
		t.Helper()
		lg, err := eventlog.Default()
		if err != nil {
			t.Fatal(err)
		}
		rr, err := lg.ReadTail(eventlog.SystemSession, 100)
		if err != nil {
			t.Fatal(err)
		}
		return len(rr.Events)
	}

	auditObserverTelegram(100, 200)
	auditObserverTelegram(100, 200) // подавлен
	if got := countSystem(); got != 1 {
		t.Fatalf("дубль observer-tg в окне: %d", got)
	}
	nowVal = nowVal.Add(2 * time.Minute)
	auditObserverTelegram(100, 200)
	if got := countSystem(); got != 2 {
		t.Fatalf("после окна observer-tg пишется: %d", got)
	}
}
