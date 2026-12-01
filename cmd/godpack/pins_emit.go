package main

// pins_emit.go — эмиттеры пинов.
//
// Два пути:
// - in-process (`emitPin`) — для слушателя и фоновых воркеров;
// - hook-процессы (`emitHookPin`) — best-effort HTTP POST в локальный
// API пинов (300 мс, fail-open); если токена нет или listener не
// отвечает, хук продолжает работу как раньше.
//
// `pinsBusActive` включается в listen(): тесты и CLI не должны писать в
// audit/шину случайными событиями.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

var (
	pinsBusActive bool
	pinsRuntime   *pins.WireRuntime
)

// startPinsBus включает in-process эмиттеры и рантайм проводов
// (вызывается из listen). Kill-switch pins.enabled выключает внешний
// API/hook-ingress, но не внутреннюю шину: иначе отключение пинов
// ломало бы доставку уведомлений проводами.
func startPinsBus(cfg *Config) {
	pinsBusActive = true
	if pinsRuntime != nil {
		return
	}
	// Провода из конфига поверх встроенных.
	applyConfigWires(pinsWires, cfg)
	pinsRuntime = pins.NewWireRuntime(pinsBus, pinsWires, logDebug)
	if err := pinsRuntime.Start(); err != nil {
		logDebug("pins: wire runtime: %v", err)
	}
}

// pinText обрезает текст до n рун (payload не должен раздуваться).
func pinText(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// emitPin — best-effort публикация в шину. Ошибки только в debug-лог.
func emitPin(ev pins.Event) {
	if !pinsBusActive || pinsBus == nil {
		return
	}
	if _, err := pinsBus.Emit(ev); err != nil {
		logDebug("pins emit %s: %v", ev.Pin, err)
	}
}

// emitHookPin — HTTP-эмиттер для одноразовых хук-процессов. В контейнере
// listener недоступен (127.0.0.1 — сам контейнер), поэтому событие
// кладётся в per-session spool, а host-воркер публикует его в шину
// (паритет пинов).
func emitHookPin(cfg *Config, ev hooks.PinEvent) {
	if cfg == nil || !cfg.PinsEnabled() {
		return
	}
	pin := ev.Pin
	if pin == "" {
		pin = "in.agent.event"
	}
	if inContainerFn() {
		spoolPinEvent(ev.Session, pin, ev.Source, ev.Payload)
		return
	}
	token, err := os.ReadFile(filepath.Join(paths.Home(), ".godpack", "api-token"))
	if err != nil {
		return
	}
	body, err := json.Marshal(map[string]any{
		"session": ev.Session,
		"source":  ev.Source,
		"payload": ev.Payload,
	})
	if err != nil {
		return
	}
	port := uiPort(cfg)
	if port == 0 {
		return //: изоляция без discovery — чужой 8787 не трогаем
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/api/pins/emit/%s", port, pin)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("X-Godpack-Token", strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 300 * time.Millisecond}
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

// spoolPinEvent — контейнерный путь: атомарный файл в per-session run-dir
// (внутри контейнера GODPACK_HOME уже per-session; на хосте тот же путь
// виден через монтирование). Host-воркер удаляет файл после публикации.
func spoolPinEvent(session, pin, source string, payload map[string]any) {
	if session == "" || pin == "" {
		return
	}
	dir := paths.RunDirFor(session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	body, err := json.Marshal(map[string]any{
		"pin": pin, "session": session, "source": source, "payload": payload,
	})
	if err != nil {
		return
	}
	name := fmt.Sprintf("pins-spool-%d-%d.json", time.Now().UnixNano(), os.Getpid())
	tmp := filepath.Join(dir, name+".tmp")
	if os.WriteFile(tmp, body, 0o600) != nil {
		return
	}
	_ = os.Rename(tmp, filepath.Join(dir, name))
}

// pinsCallBridgeTimeout — дефолтный бюджет ожидания ответа call-моста
// (текст/правки/карточки — host-провайдеры отвечают быстро; для медиа
// вызывающий передаёт notifyMediaTimeout).
var pinsCallBridgeTimeout = 10 * time.Second

// callPinViaBridge — клиент pins call-моста: контейнерный
// хук кладёт pins-call-*.json в per-session run-dir и ждёт <id>.resp от
// host-воркера (container_pins_bridge.go). На хосте не используется:
// там прямой pinsBus.Call. Шов (var) — тесты подменяют.
var callPinViaBridge = func(pin, target string, payload map[string]any, timeout time.Duration) (pins.Result, error) {
	if timeout <= 0 {
		timeout = pinsCallBridgeTimeout
	}
	dir := paths.RunDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return pins.Result{}, err
	}
	name := fmt.Sprintf("pins-call-%d-%d.json", time.Now().UnixNano(), os.Getpid())
	reqPath := filepath.Join(dir, name)
	respPath := reqPath + ".resp"
	body, err := json.Marshal(pinsCallRequest{Pin: pin, Target: target, Payload: payload})
	if err != nil {
		return pins.Result{}, err
	}
	tmp := reqPath + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return pins.Result{}, err
	}
	if err := os.Rename(tmp, reqPath); err != nil {
		return pins.Result{}, err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(respPath); err == nil {
			os.Remove(respPath)
			var res pins.Result
			if json.Unmarshal(data, &res) != nil {
				return pins.Result{}, fmt.Errorf("pins-call: bad response")
			}
			return res, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Host забирает запрос до исполнения, так что файла может уже не
	// быть — удаление best-effort.
	os.Remove(reqPath)
	return pins.Result{}, fmt.Errorf("pins-call: timeout %s (pin=%s)", timeout, pin)
}
