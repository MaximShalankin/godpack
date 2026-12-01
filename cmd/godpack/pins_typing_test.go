package main

// pins_typing_test.go P4: пин out.notify.typing и мост
// хук-швов (SendMessageGetID / SendPermissionCard) через шину на хосте.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

// activateTypingTestBus — шина с typing/text/keyboard-провайдерами.
func activateTypingTestBus(t *testing.T, cfg *Config) {
	t.Helper()
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	for _, p := range []struct {
		pin string
		fn  func(context.Context, pins.Call) (pins.ProviderResult, error)
	}{
		{"out.notify.typing", telegramTypingProvider},
		{"out.notify.text", telegramNotifyProvider},
		{"out.notify.keyboard", telegramKeyboardProvider},
	} {
		if err := bus.RegisterProvider(p.pin, "telegram", p.fn); err != nil {
			t.Fatalf("register %s: %v", p.pin, err)
		}
	}
	oldBus, oldActive, oldCfg := pinsBus, pinsBusActive, pinsLiveConfig
	pinsBus = bus
	pinsBusActive = true
	pinsLiveConfig = func() *Config { return cfg }
	t.Cleanup(func() {
		pinsBus, pinsBusActive, pinsLiveConfig = oldBus, oldActive, oldCfg
	})
}

func TestTypingProviderRoutesThroughPin(t *testing.T) {
	activateTypingTestBus(t, &Config{Enabled: true, GroupID: -100})
	var calls int
	var chat, thread int64
	old := notifyTypingSendCtx
	notifyTypingSendCtx = func(_ context.Context, _ *Config, chatID, threadID int64) error {
		calls++
		chat, thread = chatID, threadID
		return nil
	}
	t.Cleanup(func() { notifyTypingSendCtx = old })

	res, err := pinsBus.Call(context.Background(), pins.Call{
		Pin:     "out.notify.typing",
		Target:  "telegram",
		Caller:  pins.Principal{Kind: pins.PrincipalHook},
		Payload: map[string]any{"chat_id": int64(-100), "thread_id": int64(7)},
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.OK {
		t.Fatalf("call failed: %s", res.Error)
	}
	if calls != 1 || chat != -100 || thread != 7 {
		t.Fatalf("typing calls=%d chat=%d thread=%d", calls, chat, thread)
	}
}

func TestTypingProviderDisabledSkips(t *testing.T) {
	activateTypingTestBus(t, &Config{Enabled: false, GroupID: -100})
	var calls int
	old := notifyTypingSendCtx
	notifyTypingSendCtx = func(context.Context, *Config, int64, int64) error {
		calls++
		return nil
	}
	t.Cleanup(func() { notifyTypingSendCtx = old })

	res, err := pinsBus.Call(context.Background(), pins.Call{
		Pin:     "out.notify.typing",
		Target:  "telegram",
		Caller:  pins.Principal{Kind: pins.PrincipalHook},
		Payload: map[string]any{"chat_id": int64(-100)},
	})
	if err != nil || !res.OK {
		t.Fatalf("call err=%v res=%+v, want silent skip", err, res)
	}
	if calls != 0 {
		t.Fatalf("typing calls = %d, want 0 (disabled)", calls)
	}
}

func TestSendTypingViaPinDirectFallback(t *testing.T) {
	// Шина недоступна — прямой вызов seams'а, хук не блокируется.
	oldBus, oldActive := pinsBus, pinsBusActive
	pinsBus, pinsBusActive = nil, false
	t.Cleanup(func() { pinsBus, pinsBusActive = oldBus, oldActive })
	var calls int
	old := notifyTypingSendCtx
	notifyTypingSendCtx = func(context.Context, *Config, int64, int64) error {
		calls++
		return nil
	}
	t.Cleanup(func() { notifyTypingSendCtx = old })

	sendTypingViaPin(&Config{Enabled: true}, -100, 7)
	if calls != 1 {
		t.Fatalf("typing calls = %d, want 1 (direct fallback)", calls)
	}
}

func TestHookSendMessageGetIDRoutesThroughPin(t *testing.T) {
	activateTypingTestBus(t, &Config{Enabled: true, GroupID: -100})
	got := recordNotifySend(t)
	oldContainer := inContainerFn
	inContainerFn = func() bool { return false }
	t.Cleanup(func() { inContainerFn = oldContainer })

	id, err := hookSendMessageGetID(&Config{Enabled: true}, -100, 7, "🔧 msg")
	if err != nil {
		t.Fatalf("hookSendMessageGetID: %v", err)
	}
	if got.calls != 1 {
		t.Fatalf("transport calls = %d, want 1 (через шину)", got.calls)
	}
	if id != 901 {
		t.Fatalf("message_id = %d, want 901 из Detail", id)
	}
}

func TestHookSendPermissionCardRoutesThroughPin(t *testing.T) {
	activateTypingTestBus(t, &Config{Enabled: true, GroupID: -100, Sessions: map[string]*SessionInfo{}})
	var kbCalls int
	var kbThread int64
	oldKb := keyboardSend
	keyboardSend = func(_ *Config, _ int64, threadID int64, _ string, _ [][]telegram.InlineKeyboardButton) (int64, error) {
		kbCalls++
		kbThread = threadID
		return 777, nil
	}
	t.Cleanup(func() { keyboardSend = oldKb })
	oldContainer := inContainerFn
	inContainerFn = func() bool { return false }
	t.Cleanup(func() { inContainerFn = oldContainer })

	id, err := hookSendPermissionCard(&Config{Enabled: true}, -100, 7, "🔐 card",
		[][]telegram.InlineKeyboardButton{{{Text: "✅", CallbackData: "perm:allow:x"}}})
	if err != nil {
		t.Fatalf("hookSendPermissionCard: %v", err)
	}
	if kbCalls != 1 || kbThread != 7 {
		t.Fatalf("keyboard calls=%d thread=%d, want 1/7 через шину", kbCalls, kbThread)
	}
	if id != 777 {
		t.Fatalf("message_id = %d, want 777 из Detail", id)
	}
}

// ---: таймаут пина typing исполняется, сбой виден ---

// TestTypingProviderDeadlineHonored — ctx с дедлайном 50мс + транспорт,
// спящий 5с (но уважающий ctx): провайдер возвращается ≤1с с ошибкой.
func TestTypingProviderDeadlineHonored(t *testing.T) {
	old := notifyTypingSendCtx
	notifyTypingSendCtx = func(ctx context.Context, _ *Config, _, _ int64) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return nil
		}
	}
	t.Cleanup(func() { notifyTypingSendCtx = old })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := telegramTypingProvider(ctx, pins.Call{
		Payload: map[string]any{"chat_id": int64(-100)},
	})
	elapsed := time.Since(start)
	if err == nil || res.OK {
		t.Fatalf("хотели ошибку deadline, получили err=%v res=%+v", err, res)
	}
	if elapsed > time.Second {
		t.Fatalf("провайдер ждал %s, бюджет 50мс", elapsed)
	}
}

// TestTypingProviderTransportFailureVisible — сбой транспорта → OK:false
// с ошибкой (пин показывает сбой, а не молчаливый ok).
func TestTypingProviderTransportFailureVisible(t *testing.T) {
	old := notifyTypingSendCtx
	notifyTypingSendCtx = func(context.Context, *Config, int64, int64) error {
		return errors.New("connection refused")
	}
	t.Cleanup(func() { notifyTypingSendCtx = old })

	res, err := telegramTypingProvider(context.Background(), pins.Call{
		Payload: map[string]any{"chat_id": int64(-100)},
	})
	if err == nil || res.OK {
		t.Fatalf("хотели OK:false+error, получили err=%v res=%+v", err, res)
	}
	if res.Error == "" && err != nil {
		res.Error = err.Error()
	}
	if !strings.Contains(res.Error, "connection refused") {
		t.Fatalf("res.Error = %q, want transport error", res.Error)
	}
}
