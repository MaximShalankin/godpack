package main

// container_pins_bridge_test.go — паритет пинов в контейнере (
// Ф1): хук кладёт событие в spool, host-воркер публикует его в шину.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/container"
	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestEmitHookPinContainerSpools(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")

	emitHookPin(&Config{}, hooks.PinEvent{
		Pin: "in.agent.event", Session: "cont", Source: "hook",
		Payload: map[string]any{"event": "turn_end"},
	})

	dir := filepath.Join(home, ".godpack-run")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			found = filepath.Join(dir, e.Name())
		}
	}
	if found == "" {
		t.Fatalf("spool-файл не создан в %s", dir)
	}
	data, err := os.ReadFile(found)
	if err != nil {
		t.Fatal(err)
	}
	if !containsAll(string(data), `"pin":"in.agent.event"`, `"session":"cont"`, `"turn_end"`) {
		t.Fatalf("spool=%s", data)
	}
}

func TestProcessContainerPinsSpool(t *testing.T) {
	home := isolateHome(t)
	oldActive := pinsBusActive
	pinsBusActive = true
	t.Cleanup(func() { pinsBusActive = oldActive })

	sub, err := pinsBus.Subscribe("in.agent.event", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	cfg := &Config{Sessions: map[string]*SessionInfo{
		"cont": {Container: newContainerRef()},
	}}
	_, gpHome, _ := container.SessionDirs(home, "cont")
	dir := filepath.Join(gpHome, ".godpack-run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "pins-spool-1-1.json")
	body := `{"pin":"in.agent.event","session":"cont","source":"hook","payload":{"event":"turn_end"}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	processContainerPinsSpool(cfg, time.Now())
	events, _ := sub.Poll()
	if len(events) != 1 {
		t.Fatalf("events=%d", len(events))
	}
	if events[0].Pin != "in.agent.event" || events[0].Session != "cont" ||
		events[0].PayloadMap()["event"] != "turn_end" {
		t.Fatalf("event=%+v", events[0])
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("spool-файл не удалён: %v", err)
	}

	// Чужой session в файле — событие не публикуется, файл убирается.
	path2 := filepath.Join(dir, "pins-spool-2-2.json")
	if err := os.WriteFile(path2, []byte(`{"pin":"in.agent.event","session":"other","payload":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	processContainerPinsSpool(cfg, time.Now())
	if events, _ := sub.Poll(); len(events) != 0 {
		t.Fatalf("чужое событие опубликовано: %d", len(events))
	}
	if _, err := os.Stat(path2); !os.IsNotExist(err) {
		t.Fatalf("чужой spool-файл не удалён: %v", err)
	}
}

// --- call-мост ---

// captureProvider — провайдер-ловушка для out.notify.text (target
// "bridgecapture"): запоминает последний вызов шины.
type captureProvider struct{ last chan pins.Call }

func (p captureProvider) fn(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	select {
	case p.last <- c:
	default:
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{"message_id": int64(555)}}, nil
}

var bridgeCapture = captureProvider{last: make(chan pins.Call, 4)}

// registerBridgeCapture — bridgecapture-провайдеры на ТЕКУЩЕЙ шине.
// Вызывается из pinsCallTestEnv ПОСЛЕ isolateHome: та пересоздаёт шину
// (D-1), и init-регистрация на старой шине протухала.
func registerBridgeCapture(t *testing.T) {
	t.Helper()
	if err := pinsBus.RegisterProvider("out.notify.text", "bridgecapture", bridgeCapture.fn); err != nil {
		t.Fatal(err)
	}
	if err := pinsBus.RegisterProvider("out.notify.edit", "bridgecapture", bridgeCapture.fn); err != nil {
		t.Fatal(err)
	}
}

// pinsCallTestEnv — cfg + run-dir контейнерной сессии (GroupID 123,
// TopicID 77), шина активна, аудит — в tmp (путь возвращается).
func pinsCallTestEnv(t *testing.T) (*Config, *SessionInfo, string, string) {
	t.Helper()
	home := isolateHome(t)
	registerBridgeCapture(t)
	resetNotifyMsgRegistry()
	oldActive := pinsBusActive
	pinsBusActive = true
	t.Cleanup(func() { pinsBusActive = oldActive })
	oldAudit := pinsBridgeAudit
	auditPath := filepath.Join(home, "pins.jsonl")
	audit, err := pins.NewAudit(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	pinsBridgeAudit = audit
	t.Cleanup(func() { pinsBridgeAudit = oldAudit })
	// Ловушка общая между тестами: вычищаем хвост предыдущих вызовов.
	for {
		select {
		case <-bridgeCapture.last:
		default:
			goto drained
		}
	}
drained:

	cfg := &Config{GroupID: 123, Sessions: map[string]*SessionInfo{
		"cont": {Container: newContainerRef(), TopicID: 77},
	}}
	info := cfg.Sessions["cont"]
	_, gpHome, _ := container.SessionDirs(home, "cont")
	dir := filepath.Join(gpHome, ".godpack-run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return cfg, info, dir, auditPath
}

func writePinsCall(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "pins-call-1-1.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readPinsResp(t *testing.T, path string) pins.Result {
	t.Helper()
	data, err := os.ReadFile(path + ".resp")
	if err != nil {
		t.Fatal(err)
	}
	var res pins.Result
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestHandleContainerPinCallOK(t *testing.T) {
	cfg, info, _, _ := pinsCallTestEnv(t)
	body := `{"pin":"out.notify.text","target":"bridgecapture","payload":{"text":"привет"}}`
	handleContainerPinCall(cfg, "cont", info, filepath.Join(t.TempDir(), "pins-call-1-1.json"), []byte(body))

	select {
	case c := <-bridgeCapture.last:
		if c.Caller.Kind != pins.PrincipalHook || c.Caller.ID != "cont" {
			t.Fatalf("caller=%+v", c.Caller)
		}
		if c.Session != "cont" {
			t.Fatalf("session=%q", c.Session)
		}
		p := c.PayloadMap()
		if p["session"] != "cont" || pinInt64(p["chat_id"]) != 123 || pinInt64(p["thread_id"]) != 77 {
			t.Fatalf("payload=%v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("провайдер не вызван")
	}
}

func TestHandleContainerPinCallRespWritten(t *testing.T) {
	cfg, info, dir, _ := pinsCallTestEnv(t)
	path := writePinsCall(t, dir, `{"pin":"out.notify.text","target":"bridgecapture","payload":{"text":"x"}}`)
	handleContainerPinCall(cfg, "cont", info, path, []byte(`{"pin":"out.notify.text","target":"bridgecapture","payload":{"text":"x"}}`))
	res := readPinsResp(t, path)
	if !res.OK || res.Status != pins.OpSucceeded {
		t.Fatalf("res=%+v", res)
	}
	if len(res.Results) != 1 || pinInt64(res.Results[0].Detail["message_id"]) != 555 {
		t.Fatalf("results=%+v", res.Results)
	}
}

func TestHandleContainerPinCallRejectsForeignThread(t *testing.T) {
	cfg, info, dir, auditPath := pinsCallTestEnv(t)
	body := `{"pin":"out.notify.text","target":"bridgecapture","payload":{"text":"x","thread_id":999}}`
	path := writePinsCall(t, dir, body)
	handleContainerPinCall(cfg, "cont", info, path, []byte(body))

	res := readPinsResp(t, path)
	if res.OK || res.ErrorCode != "forbidden" {
		t.Fatalf("res=%+v", res)
	}
	select {
	case c := <-bridgeCapture.last:
		t.Fatalf("провайдер вызван при чужом thread: %+v", c)
	case <-time.After(200 * time.Millisecond):
	}
	// Отказ попал в аудит.
	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !containsAll(string(data), `"ok":false`, "forbidden", "hook:cont") {
		t.Fatalf("audit=%s", data)
	}
}

func TestHandleContainerPinCallRejectsForeignChat(t *testing.T) {
	cfg, info, dir, _ := pinsCallTestEnv(t)
	body := `{"pin":"out.notify.edit","target":"telegram","payload":{"text":"x","message_id":1,"chat_id":4242}}`
	path := writePinsCall(t, dir, body)
	handleContainerPinCall(cfg, "cont", info, path, []byte(body))
	if res := readPinsResp(t, path); res.OK || res.ErrorCode != "forbidden" {
		t.Fatalf("res=%+v", res)
	}
}

func TestHandleContainerPinCallRejectsNonNotifyPin(t *testing.T) {
	cfg, info, dir, _ := pinsCallTestEnv(t)
	body := `{"pin":"out.session.stop","payload":{"session":"cont"}}`
	path := writePinsCall(t, dir, body)
	handleContainerPinCall(cfg, "cont", info, path, []byte(body))
	if res := readPinsResp(t, path); res.OK || res.ErrorCode != "forbidden" {
		t.Fatalf("res=%+v", res)
	}
}

// ---: ownership message_id для out.notify.edit ---

func TestHandleContainerPinCallEditOwnMessage(t *testing.T) {
	cfg, info, dir, _ := pinsCallTestEnv(t)

	// Send через мост фиксирует message_id 555 за сессией.
	sendBody := `{"pin":"out.notify.text","target":"bridgecapture","payload":{"text":"x"}}`
	sendPath := writePinsCall(t, dir, sendBody)
	handleContainerPinCall(cfg, "cont", info, sendPath, []byte(sendBody))
	if res := readPinsResp(t, sendPath); !res.OK {
		t.Fatalf("send res=%+v", res)
	}
	if !notifyMessageOwnedBy("cont", 555) {
		t.Fatal("send через мост не записал владение message_id")
	}
	// Ловушка держит вызов send'а — вычищаем перед edit.
	for {
		select {
		case <-bridgeCapture.last:
		default:
			goto drainedSend
		}
	}
drainedSend:

	// Edit своего id — разрешён, провайдер вызван.
	editBody := `{"pin":"out.notify.edit","target":"bridgecapture","payload":{"text":"upd","message_id":555}}`
	editPath := filepath.Join(dir, "pins-call-2-2.json")
	if err := os.WriteFile(editPath, []byte(editBody), 0o600); err != nil {
		t.Fatal(err)
	}
	handleContainerPinCall(cfg, "cont", info, editPath, []byte(editBody))
	if res := readPinsResp(t, editPath); !res.OK {
		t.Fatalf("edit own res=%+v", res)
	}
	select {
	case c := <-bridgeCapture.last:
		if c.Pin != "out.notify.edit" {
			t.Fatalf("pin=%q", c.Pin)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("edit-провайдер не вызван")
	}
}

func TestHandleContainerPinCallRejectsForeignMessageID(t *testing.T) {
	cfg, info, dir, auditPath := pinsCallTestEnv(t)

	// Чужой id: записан за другой сессией.
	recordNotifyMessage("other", 123, 88, 900)
	for _, mid := range []int64{900, 424242} {
		body := `{"pin":"out.notify.edit","target":"bridgecapture","payload":{"text":"x","message_id":` +
			strconv.FormatInt(mid, 10) + `}}`
		path := filepath.Join(dir, "pins-call-f-"+strconv.FormatInt(mid, 10)+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		handleContainerPinCall(cfg, "cont", info, path, []byte(body))
		res := readPinsResp(t, path)
		if res.OK || res.ErrorCode != "forbidden" {
			t.Fatalf("mid=%d res=%+v", mid, res)
		}
		if !strings.Contains(res.Error, "message_id") {
			t.Fatalf("mid=%d error=%q", mid, res.Error)
		}
	}
	select {
	case c := <-bridgeCapture.last:
		t.Fatalf("провайдер вызван при чужом message_id: %+v", c)
	case <-time.After(200 * time.Millisecond):
	}
	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "message_id") {
		t.Fatalf("отказы message_id не в аудите: %s", data)
	}
}

func TestProcessContainerPinsCallsPickupAndStale(t *testing.T) {
	cfg, _, dir, _ := pinsCallTestEnv(t)

	// Свежий запрос подхватывается: файл забирается, отвечает goroutine —
	// ждём .resp.
	fresh := writePinsCall(t, dir, `{"pin":"out.notify.text","target":"bridgecapture","payload":{"text":"x"}}`)
	// Старый запрос (клиент умер) дропается без исполнения.
	stale := filepath.Join(dir, "pins-call-9-9.json")
	if err := os.WriteFile(stale, []byte(`{"pin":"out.notify.text","payload":{"text":"stale"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-pinsCallStaleAfter - time.Minute)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	// Старый .resp мусор тоже чистится.
	staleResp := filepath.Join(dir, "pins-call-8-8.json.resp")
	if err := os.WriteFile(staleResp, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(staleResp, old, old); err != nil {
		t.Fatal(err)
	}

	processContainerPinsCalls(cfg, time.Now())

	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Fatalf("запрос не забран: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale-запрос не удалён: %v", err)
	}
	if _, err := os.Stat(staleResp); !os.IsNotExist(err) {
		t.Fatalf("stale-resp не удалён: %v", err)
	}
	// Ответ от goroutine приходит асинхронно.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(fresh + ".resp"); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(".resp не появился")
}

func TestProcessContainerPinsCallsSkipsSymlinkDir(t *testing.T) {
	cfg, _, dir, _ := pinsCallTestEnv(t)
	// Переподставленный run-dir: проход молча пропускает.
	target := t.TempDir()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
	writePinsCall(t, target, `{"pin":"out.notify.text","payload":{"text":"x"}}`)
	processContainerPinsCalls(cfg, time.Now())
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("listener тронул чужой каталог: %d файлов", len(entries))
	}
}

func TestCallPinViaBridge(t *testing.T) {
	home := isolateHome(t)
	dir := filepath.Join(home, ".godpack-run")

	// Фейковый host: забирает запрос и кладёт .resp.
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			entries, err := os.ReadDir(dir)
			if err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			for _, e := range entries {
				if !strings.HasPrefix(e.Name(), "pins-call-") || !strings.HasSuffix(e.Name(), ".json") {
					continue
				}
				p := filepath.Join(dir, e.Name())
				data, err := os.ReadFile(p)
				if err != nil {
					continue
				}
				if !strings.Contains(string(data), `"out.notify.text"`) {
					continue
				}
				os.Remove(p)
				resp, _ := json.Marshal(pins.Result{OK: true, Status: pins.OpSucceeded})
				os.WriteFile(p+".resp", resp, 0o600)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	res, err := callPinViaBridge("out.notify.text", "telegram", map[string]any{"text": "x"}, 2*time.Second)
	<-done
	if err != nil || !res.OK {
		t.Fatalf("res=%+v err=%v", res, err)
	}

	// Без ответчика — таймаут.
	if _, err := callPinViaBridge("out.notify.text", "", map[string]any{"text": "x"}, 200*time.Millisecond); err == nil {
		t.Fatal("ожидался таймаут")
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
