package webui

// pins_sse_gap_test.go — SSE-контракт (T1): медленный
// подписчик получает кадр gap со счётчиком пропущенных.

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestPinsSSEGapFrame(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)

	// Паркуем writer SSE перед Poll (seam sseTestHoldPoll): без этого
	// тест тайминг-зависимый — на быстрой машине writer забирает каждое
	// событие между Emit'ами, ring (buffer=1) не переполняется и gap
	// не приходит (вскрыто чистой сборкой на Mac mini, race-гейт).
	inHook := make(chan struct{})
	release := make(chan struct{})
	var hookOnce, relOnce sync.Once
	setHold := func(fn func()) {
		sseTestHoldMu.Lock()
		sseTestHoldPoll = fn
		sseTestHoldMu.Unlock()
	}
	setHold(func() {
		hookOnce.Do(func() { close(inHook) })
		<-release
	})
	dropWriter := func() { relOnce.Do(func() { close(release) }) }
	t.Cleanup(func() { setHold(nil); dropWriter() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/api/pins/stream?pin=in.agent.event&buffer=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", srv.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event: ready") {
			break
		}
	}
	// Первое событие будит writer из Wait: он доходит до Poll-шва и
	// паркуется там. Дальше сыпем поверх переполнения buffer=1.
	if _, err := bus.Emit(pins.Event{Pin: "in.agent.event",
		Payload: map[string]any{"event": "turn_end"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-inHook:
	case <-time.After(2 * time.Second):
		t.Fatal("writer не дошёл до Poll-шва")
	}
	for i := 0; i < 3; i++ {
		if _, err := bus.Emit(pins.Event{Pin: "in.agent.event",
			Payload: map[string]any{"event": "turn_end"}}); err != nil {
			t.Fatal(err)
		}
	}
	dropWriter() // отпускаем writer: Poll увидит dropped → кадр gap
	sawGap := false
	for sc.Scan() {
		line := sc.Text()
		if line == "event: gap" {
			sawGap = true
			continue
		}
		if sawGap && strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, "dropped") {
				t.Fatalf("gap без счётчика: %s", line)
			}
			return
		}
	}
	t.Fatalf("gap не пришёл; err=%v", sc.Err())
}

// TestPinsSSEPing — keepalive-комментарий при тишине (контракт SSE).
func TestPinsSSEPing(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	old := sseKeepalive.Load()
	sseKeepalive.Store(int64(50 * time.Millisecond))
	t.Cleanup(func() { sseKeepalive.Store(old) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/api/pins/stream?pin=in.agent.event", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", srv.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if sc.Text() == ": ping" {
			return
		}
	}
	t.Fatalf("ping не пришёл; err=%v", sc.Err())
}

// TestPinsSSEDelta — после snapshot state-пина следующий кадр — delta.
func TestPinsSSEDelta(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)
	if _, err := bus.Emit(pins.Event{Pin: "in.session.state",
		Payload: map[string]any{"state": "idle"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/api/pins/stream?pin=in.session.state", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", srv.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	seen := map[string]bool{}
	for sc.Scan() {
		line := sc.Text()
		if line == "event: snapshot" {
			seen["snapshot"] = true
			// После snapshot шлём ещё состояние — должен прийти delta.
			if _, err := bus.Emit(pins.Event{Pin: "in.session.state",
				Payload: map[string]any{"state": "working"}}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if line == "event: delta" && seen["snapshot"] {
			return
		}
	}
	t.Fatalf("delta не пришёл; err=%v", sc.Err())
}

// TestPinsSSESubscriptionReleased — после отключения клиента подписка
// снимается (SubscriberCount → 0), утечек нет.
func TestPinsSSESubscriptionReleased(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/api/pins/stream?pin=in.agent.event", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", srv.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event: ready") {
			break
		}
	}
	if got := bus.SubscriberCount("in.agent.event"); got != 1 {
		t.Fatalf("открытая подписка: %d", got)
	}
	cancel()
	_ = resp.Body.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if bus.SubscriberCount("in.agent.event") == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("подписка не снята: %d", bus.SubscriberCount("in.agent.event"))
}
