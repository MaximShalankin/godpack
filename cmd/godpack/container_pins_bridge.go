package main

// container_pins_bridge.go — host-сторона моста пинов container-сессий
// (паритет из). Хук внутри контейнера не
// достаёт до /api/pins/emit: он кладёт событие в per-session run-dir
// (pins-spool-*.json), listener публикует его в шину и удаляет файл.
// Событие принимается только для своей сессии (spool принадлежит ей).
//
//: рядом — call-мост (pins-call-*.json → pinsBus.Call →
// <id>.resp): контейнерный хук вызывает выходные пины out.notify.* через
// host-шину с настоящим bot-токеном, а свой filtered config токена не
// содержит. Caller форсится в hook:<сессия каталога>, адресация — в
// топик этой сессии (чужой thread/chat → reject + audit).

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

var (
	pinsBridgeScanEvery  = 300 * time.Millisecond
	pinsBridgeStaleAfter = 2 * time.Minute
	// pinsCallStaleAfter — возраст, после которого брошенные pins-call
	// файлы чистятся. Должен перекрывать самый долгий клиентский таймаут
	// (медиа — notifyMediaTimeout): иначе дропнули бы живой запрос.
	pinsCallStaleAfter = 10 * time.Minute
)

type pinsBridgeEvent struct {
	Pin     string         `json:"pin"`
	Session string         `json:"session"`
	Source  string         `json:"source"`
	Payload map[string]any `json:"payload"`
}

// pinsCallRequest — запрос call-моста: клиент в контейнере,
// session не передаётся — host берёт её из каталога run-dir.
type pinsCallRequest struct {
	Pin     string         `json:"pin"`
	Target  string         `json:"target,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}

// startContainerPinsBridge — воркер listener'а.
func startContainerPinsBridge() {
	go func() {
		ticker := time.NewTicker(pinsBridgeScanEvery)
		defer ticker.Stop()
		for range ticker.C {
			now := time.Now()
			processContainerPinsSpool(currentConfig(), now)
			processContainerPinsCalls(currentConfig(), now)
		}
	}()
}

// processContainerPinsSpool — один проход по run-dir'ам container-сессий.
func processContainerPinsSpool(cfg *Config, now time.Time) {
	if cfg == nil || !pinsBusActive {
		return
	}
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		dir := containerRunDirFor(cfg, name)
		if dir == "" || !containerRunDirReal(dir, "pins-bridge") {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			base := e.Name()
			// symlink-файл пропускаем: listener не должен
			// читать/удалять произвольные host-файлы по ссылке.
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !strings.HasPrefix(base, "pins-spool-") {
				continue
			}
			path := filepath.Join(dir, base)
			if !strings.HasSuffix(base, ".json") {
				// .tmp от прерванной записи и прочий мусор чистим по
				// возрасту, чужие файлы не трогаем.
				if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > pinsBridgeStaleAfter {
					os.Remove(path)
				}
				continue
			}
			handleContainerPinSpool(name, path, now)
		}
	}
}

func handleContainerPinSpool(session, path string, now time.Time) {
	if fi, err := os.Stat(path); err == nil && now.Sub(fi.ModTime()) > pinsBridgeStaleAfter {
		os.Remove(path)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var ev pinsBridgeEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		os.Remove(path)
		return
	}
	if ev.Pin == "" || ev.Session != session {
		os.Remove(path)
		return
	}
	emitPin(pins.Event{
		Pin: ev.Pin, Session: session, Source: ev.Source, Payload: ev.Payload,
	})
	os.Remove(path)
}

// containerRunDirFor — run-dir контейнерной сессии без currentConfig()
// (для тестов и воркера).
func containerRunDirFor(cfg *Config, session string) string {
	if cfg == nil {
		return ""
	}
	info := cfg.Sessions[session]
	if info == nil || !info.ContainerEnabled() {
		return ""
	}
	_, gpHome, _ := container.SessionDirs(paths.Home(), session)
	return filepath.Join(gpHome, ".godpack-run")
}

// containerRunDirReal P6: gp-home смонтирован в контейнер
// rw — run-dir мог быть переподставлен симлинком. Без проверки listener
// читал/удалял/писал файлы моста в произвольном host-каталоге. Lstat
// достаточно: родители (gp-home и выше) — host-side.
func containerRunDirReal(dir, label string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		logDebug("%s: skip %s: not a real dir", label, dir)
		return false
	}
	return true
}

// --- call-мост ---

// processContainerPinsCalls — проход по pins-call-*.json: хук в контейнере
// вызывает выходной пин, host исполняет его в шине и кладёт pins.Result в
// <id>.resp. Мост открыт только для out.notify.* (доставка в топик своей
// сессии) — остальные пины контейнеру не нужны и не положены.
func processContainerPinsCalls(cfg *Config, now time.Time) {
	if cfg == nil || !pinsBusActive || pinsBus == nil {
		return
	}
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		dir := containerRunDirFor(cfg, name)
		if dir == "" || !containerRunDirReal(dir, "pins-call") {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			base := e.Name()
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !strings.HasPrefix(base, "pins-call-") {
				continue
			}
			path := filepath.Join(dir, base)
			if strings.HasSuffix(base, ".resp") || strings.HasSuffix(base, ".tmp") {
				if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > pinsCallStaleAfter {
					os.Remove(path)
				}
				continue
			}
			if !strings.HasSuffix(base, ".json") {
				continue
			}
			// Клиент при таймауте удаляет свой запрос; файл старше
			// pinsCallStaleAfter — клиент умер: не исполняем, дубль
			// уведомления хуже потери.
			if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > pinsCallStaleAfter {
				os.Remove(path)
				continue
			}
			// Забираем запрос до исполнения: следующий тик не должен
			// подхватить тот же файл повторно (медиа-вызов идёт минуты).
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if err := os.Remove(path); err != nil {
				continue
			}
			go handleContainerPinCall(cfg, name, info, path, data)
		}
	}
}

// handleContainerPinCall — исполнение одного запроса: ACL → pinsBus.Call
// → атомарная запись <id>.resp с pins.Result.
func handleContainerPinCall(cfg *Config, session string, info *SessionInfo, path string, data []byte) {
	res := pins.Result{Status: pins.OpFailed, Error: "bad request", ErrorCode: "bad_request"}
	var req pinsCallRequest
	if err := json.Unmarshal(data, &req); err == nil && req.Pin != "" {
		res = executeContainerPinCall(cfg, session, info, req)
	}
	out, err := json.Marshal(res)
	if err != nil {
		return
	}
	tmp := path + ".resp.tmp"
	if os.WriteFile(tmp, out, 0600) == nil {
		os.Rename(tmp, path+".resp")
	}
}

// executeContainerPinCall — ACL и вызов шины. Caller форсится в
// hook:<сессия каталога>; для out.notify.* payload привязывается к топику
// этой сессии: session/chat_id/thread_id перезаписываются, а явный чужой
// thread_id/chat_id — отказ с аудитом.
func executeContainerPinCall(cfg *Config, session string, info *SessionInfo, req pinsCallRequest) pins.Result {
	reject := func(reason string) pins.Result {
		auditPinsCallReject(session, req.Pin, reason)
		return pins.Result{
			Status: pins.OpFailed, OK: false,
			Error: "container pins-call: " + reason, ErrorCode: "forbidden",
		}
	}
	if !strings.HasPrefix(req.Pin, "out.notify.") {
		return reject("пин не разрешён через мост")
	}
	payload := make(map[string]any, len(req.Payload)+3)
	for k, v := range req.Payload {
		payload[k] = v
	}
	if tid := pinInt64(payload["thread_id"]); tid != 0 && tid != info.TopicID {
		return reject("чужой thread_id")
	}
	if cid := pinInt64(payload["chat_id"]); cid != 0 && cid != cfg.GroupID {
		return reject("чужой chat_id")
	}
	//: edit адресует существующий объект — форса chat/thread
	// мало (id сообщений сквозные по супергруппе). Разрешаем править
	// только сообщения, отправленные через мост этой же сессией
	// (host-реестр, контейнеру недоступен); чужой/неизвестный id —
	// отказ с аудитом.
	if req.Pin == "out.notify.edit" {
		if mid := pinInt64(payload["message_id"]); !notifyMessageOwnedBy(session, mid) {
			return reject("чужой message_id")
		}
	}
	payload["session"] = session
	payload["chat_id"] = cfg.GroupID
	payload["thread_id"] = info.TopicID
	res, err := pinsBus.Call(context.Background(), pins.Call{
		Pin:     req.Pin,
		Target:  req.Target,
		Session: session,
		Caller:  pins.Principal{Kind: pins.PrincipalHook, ID: session},
		Payload: payload,
	})
	if err != nil {
		// res уже failed (bus.Call возвращает её вместе с ошибкой).
		return res
	}
	//: send-пины (text/media/keyboard) возвращают message_id —
	// фиксируем владение сессии для последующего edit.
	if res.OK {
		recordBridgeMessageIDs(session, cfg.GroupID, info.TopicID, res)
	}
	return res
}

// recordBridgeMessageIDs — все message_id из результата вызова
// записываются за сессией: если бот отправил сообщение по её вызову,
// она и владеет им для edit.
func recordBridgeMessageIDs(session string, chatID, threadID int64, res pins.Result) {
	for _, pr := range res.Results {
		if mid := pinInt64(pr.Detail["message_id"]); mid != 0 {
			recordNotifyMessage(session, chatID, threadID, mid)
		}
	}
}

// auditPinsCallReject — отказ ACL моста в pins.jsonl: попытка слать в
// чужой топик должна быть видна, даже не дойдя до шины.
func auditPinsCallReject(session, pin, reason string) {
	if pinsBridgeAudit == nil {
		return
	}
	pinsBridgeAudit.Write(pins.AuditRecord{
		Kind: "call", Pin: pin, V: 1,
		Caller: "hook:" + session, Session: session,
		OK: false, ErrorCode: "forbidden: " + reason,
	})
}
