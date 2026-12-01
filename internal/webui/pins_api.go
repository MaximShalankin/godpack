package webui

// pins_api.go — локальный HTTP+SSE API пинов.
//
//	GET /api/pins каталог (?kind=in|out, ?domain=)
//	GET /api/pins/<pin> дескриптор + схемы
//	POST /api/pins/call/<pin> вызов выхода (?v=)
//	POST /api/pins/emit/<pin> эмит события (внешний продюсер)
//	GET /api/pins/stream?pin=... SSE: ready → snapshot/delta или event
//	GET /api/pins/events?pin=... durable-replay из журнала
//	GET /api/pins/operations/<id> статус долгой операции (пока 501)
//
// Авторизация — существующая (X-Godpack-Token, Host/Origin, rate-limit).
// Тот же токен пишется в ~/.godpack/api-token (0600) для CLI и внешних
// клиентов. Headless: сервер поднимается и при ui.enabled=false.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// pinsPrincipalKey — principal, резолвнутый в handlePinsRoute.
type pinsPrincipalKey struct{}

func withPinsPrincipal(r *http.Request, p pins.Principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), pinsPrincipalKey{}, p))
}

func pinsPrincipal(r *http.Request) pins.Principal {
	if p, ok := r.Context().Value(pinsPrincipalKey{}).(pins.Principal); ok {
		return p
	}
	return pins.Principal{Kind: pins.PrincipalOwner, ID: "ui"}
}

// authorizePins — авторизация /api/pins*: owner-токен или внешний токен
// (principal external:<id>). Остальные /api/* остаются owner-only.
func (s *webUIServer) authorizePins(w http.ResponseWriter, r *http.Request) (pins.Principal, bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.allowMutation() {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "too many mutations; retry in a few seconds")
		return pins.Principal{}, false
	}
	if !allowedHost(r.Host) {
		writeAPIError(w, http.StatusForbidden, "forbidden_host", "host is not local")
		return pins.Principal{}, false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !allowedOrigin(origin, s.port) {
		writeAPIError(w, http.StatusForbidden, "forbidden_origin", "origin is not allowed")
		return pins.Principal{}, false
	}
	got := requestToken(r)
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1 {
		return pins.Principal{Kind: pins.PrincipalOwner, ID: "ui"}, true
	}
	//: observer — не pins-principal: его пустой pins-скоуп
	// означал бы «все пины». Только legacy external с явным скоупом.
	if tok, ok := permissions.NewTokenStore(externalTokensDir()).ResolveToken(got); ok && tok.Role != permissions.RoleObserver {
		p := pins.Principal{
			Kind:     pins.PrincipalExternal,
			ID:       tok.ID,
			Projects: append([]string(nil), tok.Scopes.Projects...),
			Pins:     append([]string(nil), tok.Scopes.Pins...),
		}
		return p, true
	}
	writeAPIError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
	return pins.Principal{}, false
}

// externalTokensDir — каталог внешних токенов (~/.godpack/tokens).
func externalTokensDir() string {
	return filepath.Join(paths.Home(), ".godpack", "tokens")
}

const maxPinsBody = 1 << 20 // 1 MiB

// sseTestHoldPoll — test-seam: если установлен, вызывается перед каждым
// Poll подписчика в SSE-цикле. Тесты gap-кадра (TestPinsSSEGapFrame)
// паркут здесь writer, чтобы producer гарантированно переполнил ring
// (buffer=1) — без шва тест зависит от таймингов планировщика и
// инвертируется на быстрых маносах (writer успевает Poll между Emit).
// Доступ — только через sseTestHold (гонка с cleanup теста ловится
// race-детектором).
var (
	sseTestHoldMu   sync.Mutex
	sseTestHoldPoll func()
)

func sseTestHold() {
	sseTestHoldMu.Lock()
	fn := sseTestHoldPoll
	sseTestHoldMu.Unlock()
	if fn != nil {
		fn()
	}
}

// sseKeepalive — период keepalive-комментария SSE в наносекундах
// (atomic: тесты меняют его, пока жив серверный обработчик).
var sseKeepalive atomic.Int64

func sseKeepaliveDur() time.Duration {
	if v := sseKeepalive.Load(); v > 0 {
		return time.Duration(v)
	}
	return 15 * time.Second
}

// pinsEnvelopeKeys — поля конверта, которые не попадают в payload.
var pinsEnvelopeKeys = map[string]bool{
	"payload": true, "v": true, "session": true, "project": true,
	"harness": true, "source": true, "trace_id": true,
	"causation_id": true, "target": true, "timeout_ms": true,
	"idempotency_key": true,
}

func (s *webUIServer) registerPinsRoutes(r webuiRouter) {
	r.Route("/api/pins", s.handlePinsCatalog)
	r.Route("/api/pins/", s.handlePinsRoute)
}

// readAPIToken — существующий токен из ~/.godpack/api-token. Токен
// переживает рестарт listener'а: открытые вкладки и внешние клиенты не
// получают 401 после деплоя (иначе каждая раскатка «ломала» UI до
// ручного обновления). Пусто — файла нет/он битый.
func readAPIToken() string {
	data, err := os.ReadFile(filepath.Join(paths.Home(), ".godpack", "api-token"))
	if err != nil {
		return ""
	}
	tok := strings.TrimSpace(string(data))
	if len(tok) < 32 {
		return ""
	}
	return tok
}

// writeAPIToken сохраняет токен для CLI/внешних процессов (0600).
// Не переписывает файл без изменений: mtime = момент реальной смены
// токена (диагностика «когда пропал доступ»). Ошибка не мешает серверу:
// браузер получает токен из HTML.
func writeAPIToken(token string) error {
	if token == "" {
		return nil
	}
	dir := filepath.Join(paths.Home(), ".godpack")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "api-token")
	if data, err := os.ReadFile(path); err == nil &&
		strings.TrimSpace(string(data)) == token {
		return nil // тот же токен — не трогаем файл
	}
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func pinsBusOr503(w http.ResponseWriter) *pins.Bus {
	if PinsBus == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "pins bus not wired")
		return nil
	}
	bus := PinsBus()
	if bus == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "pins bus not ready")
		return nil
	}
	return bus
}

func (s *webUIServer) handlePinsCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizePins(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	bus := pinsBusOr503(w)
	if bus == nil {
		return
	}
	kind := r.URL.Query().Get("kind")
	domain := r.URL.Query().Get("domain")
	list := bus.Registry().List()
	out := make([]pins.Descriptor, 0, len(list))
	for _, d := range list {
		if kind != "" && string(d.Kind) != kind {
			continue
		}
		if domain != "" && pins.Domain(d.ID) != domain {
			continue
		}
		if d.Kind == pins.KindOut {
			if ids := bus.ProviderIDs(d.ID); len(ids) > 0 {
				d.Providers = ids
			}
		}
		out = append(out, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"pins": out, "count": len(out)})
}

func (s *webUIServer) handlePinsRoute(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.authorizePins(w, r)
	if !ok {
		return
	}
	r = withPinsPrincipal(r, principal)
	rest := strings.TrimPrefix(r.URL.Path, "/api/pins/")
	// Управление проводами — только владелец: внешние токены работают
	// с событиями/вызовами, но не с конфигурацией.
	if (rest == "wires" || strings.HasPrefix(rest, "wires/")) && !principal.IsOwner() {
		writeAPIError(w, http.StatusForbidden, "forbidden", "управление проводами доступно владельцу")
		return
	}
	switch {
	case rest == "stream":
		s.handlePinsStream(w, r)
	case rest == "wires":
		s.handlePinsWires(w, r)
	case rest == "wires/export":
		s.handlePinsWiresExport(w, r)
	case rest == "wires/import":
		s.handlePinsWiresImport(w, r)
	case strings.HasPrefix(rest, "wires/"):
		s.handlePinsWire(w, r, strings.TrimPrefix(rest, "wires/"))
	case rest == "actions":
		s.handlePinsActions(w, r)
	case rest == "events":
		s.handlePinsEvents(w, r)
	case strings.HasPrefix(rest, "operations/"):
		s.handlePinsOperation(w, r)
	case strings.HasPrefix(rest, "call/"):
		s.handlePinsCall(w, r, strings.TrimPrefix(rest, "call/"))
	case strings.HasPrefix(rest, "emit/"):
		s.handlePinsEmit(w, r, strings.TrimPrefix(rest, "emit/"))
	case rest != "" && !strings.Contains(rest, "/"):
		s.handlePinsDescriptor(w, r, rest)
	default:
		http.NotFound(w, r)
	}
}

func (s *webUIServer) handlePinsDescriptor(w http.ResponseWriter, r *http.Request, pinID string) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	bus := pinsBusOr503(w)
	if bus == nil {
		return
	}
	d, ok := bus.Registry().Lookup(pinID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "not_found", "pin not found")
		return
	}
	if d.Kind == pins.KindOut {
		if ids := bus.ProviderIDs(pinID); len(ids) > 0 {
			d.Providers = ids
		}
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *webUIServer) handlePinsCall(w http.ResponseWriter, r *http.Request, pinID string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	bus := pinsBusOr503(w)
	if bus == nil {
		return
	}
	body, payload, err := decodePinsBody(w, r)
	if err != nil {
		writePinsDecodeError(w, err)
		return
	}
	call := pins.Call{
		Pin:            pinID,
		V:              asInt(body["v"]),
		Caller:         pinsPrincipal(r),
		Session:        asString(body["session"]),
		Project:        asString(body["project"]),
		Target:         asString(body["target"]),
		Payload:        payload,
		IdempotencyKey: asString(body["idempotency_key"]),
		TimeoutMS:      asInt(body["timeout_ms"]),
	}
	//: не-owner principal адресуется только внутри своего
	// скоупа — session/project из тела сверяются с токеном, иначе
	// external-токен скоупа A мог слать в топик проекта B.
	if err := checkPinsCallScope(call.Caller, call.Session, call.Project); err != nil {
		writeAPIError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	if v := r.URL.Query().Get("v"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
			call.V = n
		}
	}
	res, err := bus.Call(r.Context(), call)
	if err != nil {
		writeAPIError(w, pinsHTTPStatus(err), pins.ErrorCode(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// checkPinsCallScope —: session/project вызова обязаны лежать
// в скоупе не-owner principal'а. Owner (внутренние вызовы и owner-токен)
// не ограничивается. Instance-ребёнок (<base>--iNNN) разрешён, если в
// скоупе его mother-проект.
func checkPinsCallScope(caller pins.Principal, session, project string) error {
	if caller.IsOwner() {
		return nil
	}
	if project != "" && !caller.AllowsProject(project) {
		return fmt.Errorf("project %q вне скоупа токена", project)
	}
	if session != "" && !caller.AllowsProject(session) {
		if base := instances.BaseSession(session); base == "" || !caller.AllowsProject(base) {
			return fmt.Errorf("session %q вне скоупа токена", session)
		}
	}
	return nil
}

func (s *webUIServer) handlePinsEmit(w http.ResponseWriter, r *http.Request, pinID string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	bus := pinsBusOr503(w)
	if bus == nil {
		return
	}
	body, payload, err := decodePinsBody(w, r)
	if err != nil {
		writePinsDecodeError(w, err)
		return
	}
	ev := pins.Event{
		ID:          pins.NewEventID(),
		Pin:         pinID,
		V:           asInt(body["v"]),
		TS:          time.Now(),
		Session:     asString(body["session"]),
		Project:     asString(body["project"]),
		Harness:     asString(body["harness"]),
		Source:      asString(body["source"]),
		TraceID:     asString(body["trace_id"]),
		CausationID: asString(body["causation_id"]),
		Payload:     payload,
	}
	// Внешний продюсер: только пины/проекты из скоупа токена.
	if !permissions.AllowsEmit(pinsPrincipal(r), pinID, ev.Project) {
		writeAPIError(w, http.StatusForbidden, "forbidden", "пин/проект вне скоупа токена")
		return
	}
	ev, err = bus.Emit(ev)
	if err != nil {
		writeAPIError(w, pinsHTTPStatus(err), pins.ErrorCode(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "id": ev.ID, "pin": ev.Pin, "v": ev.V,
		"revision": ev.Revision, "ts": ev.TS,
	})
}

func (s *webUIServer) handlePinsStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	bus := pinsBusOr503(w)
	if bus == nil {
		return
	}
	pinID := r.URL.Query().Get("pin")
	if pinID == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "pin обязателен")
		return
	}
	d, ok := bus.Registry().Lookup(pinID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "not_found", "pin not found")
		return
	}
	if d.Kind != pins.KindIn {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "stream только для входных пинов")
		return
	}
	// Внешний подписчик: только пины из скоупа токена.
	if !pinsPrincipal(r).AllowsPin(pinID) {
		writeAPIError(w, http.StatusForbidden, "forbidden", "подписка вне скоупа токена")
		return
	}
	buffer := asIntQuery(r, "buffer")
	sub, err := bus.Subscribe(pinID, buffer)
	if err != nil {
		writeAPIError(w, pinsHTTPStatus(err), pins.ErrorCode(err), err.Error())
		return
	}
	defer sub.Close()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "bad_request", "streaming unsupported")
		return
	}
	// WriteTimeout сервера (60 с) не должен рвать долгоживущий SSE.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if !writeSSE(w, flusher, "ready", "", map[string]any{"pin": pinID, "v": d.V}) {
		return
	}

	first := true
	for {
		waitCtx, cancel := context.WithTimeout(r.Context(), sseKeepaliveDur())
		woke := sub.Wait(waitCtx)
		cancel()
		if r.Context().Err() != nil {
			return
		}
		sseTestHold()
		events, dropped := sub.Poll()
		if dropped > 0 {
			if !writeSSE(w, flusher, "gap", "", map[string]any{"dropped": dropped}) {
				return
			}
		}
		for _, ev := range events {
			typ := "event"
			if d.Mode == pins.ModeState {
				if first {
					typ = "snapshot"
				} else {
					typ = "delta"
				}
			}
			first = false
			if !writeSSE(w, flusher, typ, ev.ID, ev) {
				return
			}
		}
		if !woke {
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// pinsWiresOr503 — набор проводов или 503 (без вайринга).
func pinsWiresOr503(w http.ResponseWriter) *pins.WireSet {
	if PinsWires == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "pins wires not wired")
		return nil
	}
	set := PinsWires()
	if set == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "pins wires not ready")
		return nil
	}
	return set
}

// handlePinsWires — GET список проводов / POST upsert.
// Правки применяются к WireSet и сохраняются в config.pins.wires (§10.2):
// встроенные — только enabled-оверрайд, пользовательские — целиком.
func (s *webUIServer) handlePinsWires(w http.ResponseWriter, r *http.Request) {
	set := pinsWiresOr503(w)
	if set == nil {
		return
	}
	switch r.Method {
	case http.MethodGet:
		list := set.List()
		writeJSON(w, http.StatusOK, map[string]any{"wires": list, "count": len(list)})
	case http.MethodPost:
		var wire pins.Wire
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error())
			return
		}
		if wire.Builtin {
			writeAPIError(w, http.StatusBadRequest, "builtin", "встроенный провод задаётся кодом")
			return
		}
		if cur, ok := set.Get(wire.ID); ok && cur.Builtin {
			writeAPIError(w, http.StatusBadRequest, "builtin",
				"встроенный провод задаётся кодом; доступно только переключение")
			return
		}
		if err := set.Upsert(wire); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_wire", err.Error())
			return
		}
		if err := persistPinsWires(set.List()); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
			return
		}
		logDebug("pins: wire %s upserted (source=ui, enabled=%v)", wire.ID, wire.Enabled)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "wire": wire, "wires": set.List(), "count": len(set.List()),
		})
	default:
		s.methodNotAllowed(w, "GET, POST")
	}
}

// handlePinsWiresExport — GET: полный набор проводов для экспорта
// (визуальный редактор/импорт-экспорт).
func (s *webUIServer) handlePinsWiresExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	set := pinsWiresOr503(w)
	if set == nil {
		return
	}
	list := set.List()
	writeJSON(w, http.StatusOK, map[string]any{
		"version": 1, "wires": list, "count": len(list),
	})
}

// handlePinsWiresImport — POST: пакетный импорт пользовательских проводов
// (builtin запрещены). Семантика — merge/upsert: присланные провода
// добавляются или заменяются, остальные остаются. Валидация всех
// проводов до применения — частичного импорта нет.
func (s *webUIServer) handlePinsWiresImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	set := pinsWiresOr503(w)
	if set == nil {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	var payload struct {
		Wires []pins.Wire `json:"wires"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		// Допускаем и «голый» массив.
		var arr []pins.Wire
		if err2 := json.Unmarshal(body, &arr); err2 != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error())
			return
		}
		payload.Wires = arr
	}
	var reg *pins.Registry
	if PinsBus != nil {
		if bus := PinsBus(); bus != nil {
			reg = bus.Registry()
		}
	}
	seen := map[string]bool{}
	for _, wire := range payload.Wires {
		if wire.Builtin {
			writeAPIError(w, http.StatusBadRequest, "builtin",
				"встроенные провода не импортируются: "+wire.ID)
			return
		}
		if seen[wire.ID] {
			writeAPIError(w, http.StatusBadRequest, "duplicate", "дубликат id: "+wire.ID)
			return
		}
		seen[wire.ID] = true
		if err := pins.ValidateWire(wire, reg); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_wire", err.Error())
			return
		}
	}
	for _, wire := range payload.Wires {
		if err := set.Upsert(wire); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_wire", err.Error())
			return
		}
	}
	if err := persistPinsWires(set.List()); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
		return
	}
	logDebug("pins: imported %d wires (source=ui)", len(payload.Wires))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "imported": len(payload.Wires),
		"wires": set.List(), "count": len(set.List()),
	})
}

// handlePinsWire — POST {"enabled":bool} или DELETE одного провода.
func (s *webUIServer) handlePinsWire(w http.ResponseWriter, r *http.Request, id string) {
	set := pinsWiresOr503(w)
	if set == nil {
		return
	}
	if id == "" || strings.Contains(id, "/") {
		writeAPIError(w, http.StatusNotFound, "not_found", "wire not found: "+id)
		return
	}
	cur, exists := set.Get(id)
	switch r.Method {
	case http.MethodPost:
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if !readJSONBody(w, r, &body) {
			return
		}
		if !exists {
			writeAPIError(w, http.StatusNotFound, "not_found", "wire not found: "+id)
			return
		}
		if body.Enabled != nil {
			cur.Enabled = *body.Enabled
		}
		if err := set.Upsert(cur); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_wire", err.Error())
			return
		}
		if err := persistPinsWires(set.List()); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
			return
		}
		logDebug("pins: wire %s enabled=%v (source=ui)", id, cur.Enabled)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "wire": cur, "wires": set.List(), "count": len(set.List())})
	case http.MethodDelete:
		if !exists {
			writeAPIError(w, http.StatusNotFound, "not_found", "wire not found: "+id)
			return
		}
		if cur.Builtin {
			writeAPIError(w, http.StatusBadRequest, "builtin",
				"встроенный провод задаётся кодом; его можно только выключить")
			return
		}
		set.Remove(id)
		if err := persistPinsWires(set.List()); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
			return
		}
		logDebug("pins: wire %s removed (source=ui)", id)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "wires": set.List(), "count": len(set.List())})
	default:
		s.methodNotAllowed(w, "POST, DELETE")
	}
}

// persistPinsWires — сохранение проводов в config.pins.wires: встроенные
// только enabled-оверрайдом, пользовательские целиком.
func persistPinsWires(wires []pins.Wire) error {
	out := make([]tconfig.WireConfig, 0, len(wires))
	for _, w := range wires {
		enabled := w.Enabled
		if w.Builtin {
			out = append(out, tconfig.WireConfig{ID: w.ID, Builtin: true, Enabled: &enabled})
			continue
		}
		out = append(out, tconfig.WireConfig{
			ID: w.ID, Title: w.Title, Enabled: &enabled, From: w.From,
			Match: w.Match, To: w.To, Target: w.Target, Payload: w.Payload,
			AllowOnReplay: w.AllowOnReplay, MaxPerMinute: w.MaxPerMinute,
		})
	}
	return updateConfig(func(cfg *tconfig.Config) error {
		cfg.Pins.Wires = out
		return nil
	})
}

// handlePinsActions — типизированный каталог действий:
// имя, описание, input/output-схемы, capabilities.
func (s *webUIServer) handlePinsActions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	if PinsActions == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable",
			"каталог действий не подключён")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": PinsActions()})
}

func (s *webUIServer) handlePinsEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	bus := pinsBusOr503(w)
	if bus == nil {
		return
	}
	if !bus.DurableReplay() {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable",
			"durable replay не включён")
		return
	}
	pinID := r.URL.Query().Get("pin")
	if pinID == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "pin обязателен")
		return
	}
	d, ok := bus.Registry().Lookup(pinID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "not_found", "pin not found")
		return
	}
	if d.Kind != pins.KindIn || d.Mode != pins.ModeEvent {
		writeAPIError(w, http.StatusBadRequest, "bad_request",
			"events только для входных event-пинов (state — через stream/snapshot)")
		return
	}
	if !pinsPrincipal(r).AllowsPin(pinID) {
		writeAPIError(w, http.StatusForbidden, "forbidden", "чтение вне скоупа токена")
		return
	}
	events := bus.Replay(pinID, r.URL.Query().Get("since"), asIntQuery(r, "limit"))
	writeJSON(w, http.StatusOK, map[string]any{
		"pin": pinID, "events": events, "count": len(events),
	})
}

func (s *webUIServer) handlePinsOperation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	writeAPIError(w, http.StatusNotImplemented, "not_implemented",
		"долгие операции появятся вместе с провайдерами Ф2")
}

func writeSSE(w http.ResponseWriter, f http.Flusher, event, id string, v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		return false
	}
	if id != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", id); err != nil {
			return false
		}
	}
	if event != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", event); err != nil {
			return false
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return false
	}
	f.Flush()
	return true
}

// decodePinsBody читает тело и отделяет конверт от payload. Поддерживает
// оба вида: {"payload":{...}, ...} и плоский {text:...} (как в §2.4).
func decodePinsBody(w http.ResponseWriter, r *http.Request) (map[string]any, any, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPinsBody)
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			body = map[string]any{}
		} else {
			return nil, nil, err
		}
	}
	if body == nil {
		body = map[string]any{}
	}
	if payload, ok := body["payload"]; ok {
		return body, payload, nil
	}
	flat := make(map[string]any, len(body))
	for k, v := range body {
		if !pinsEnvelopeKeys[k] {
			flat[k] = v
		}
	}
	return body, flat, nil
}

func writePinsDecodeError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "тело больше 1 MiB")
		return
	}
	writeAPIError(w, http.StatusBadRequest, "bad_request", err.Error())
}

func pinsHTTPStatus(err error) int {
	switch pins.ErrorCode(err) {
	case "not_found":
		return http.StatusNotFound
	case "forbidden":
		return http.StatusForbidden
	case "conflict":
		return http.StatusConflict
	case "payload_too_large":
		return http.StatusRequestEntityTooLarge
	case "limited":
		return http.StatusTooManyRequests
	case "no_provider":
		return http.StatusServiceUnavailable
	case "unsupported_pin_version", "bad_request":
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

func asIntQuery(r *http.Request, key string) int {
	n, _ := strconv.Atoi(r.URL.Query().Get(key))
	return n
}
