package main

// pins_wiring.go — ядро каталога пинов и минимальные провайдеры Ф0
//. Каталог расширяется по мере перевода подсистем в Ф1–Ф2;
// здесь только дескрипторы контракта и console-провайдер notify.

import (
	"context"
	"fmt"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// pinsBus — шина listener'а. Создаётся один раз; webui получает её через
// шов webui.PinsBus, CLI ходит по HTTP. Инициализация в init(): провайдеры
// ссылаются на функции ядра, которые сами зовут пины — при инициализации
// переменной это дало бы цикл зависимостей.
var (
	pinsBus   *pins.Bus
	pinsWires *pins.WireSet
	// pinsBridgeAudit — аудит отказов container pins call-моста
	//: тот же pins.jsonl, что у шины; тесты подменяют.
	pinsBridgeAudit *pins.Audit
)

func init() {
	pinsBus = newPinsBus()
	pinsWires = newPinsWires(pinsBus)
}

// dangerousPins — опасные выходы: зарегистрированы в каталоге, но без
// провайдеров (выключены) и запрещены всем, кроме владельца
// (добавит политику gated).
var dangerousPins = map[string]bool{
	"out.http.request":     true,
	"out.shell.exec":       true,
	"out.fs.write":         true,
	"out.egress.set-level": true, //: owner-only
}

// permissionsAuthorizer — политика: секция permissions
// читается из текущего конфига на каждый вызов (конфиг может меняться
// без рестарта). Owner/hook — доверенные; addon/external — скоупы
// субъекта + политика проект → сессия; опасные — только по гранту.
type permissionsAuthorizer struct {
	dangerous map[string]bool
}

func (a permissionsAuthorizer) Authorize(req pins.AuthRequest) error {
	return permissions.Allow(permissions.FromConfig(currentConfig()), a.dangerous, req)
}

func newPinsBus() *pins.Bus {
	reg := pins.NewRegistry()
	registerCorePins(reg)
	//: пины аддонов (домен = id аддона) — из init() пакетов;
	// их out-пины получают провайдеров там же (контракт каталога).
	addons.RegisterAllPins(reg)
	audit, err := pins.NewAudit(paths.LogsJoin("pins.jsonl"))
	if err != nil {
		logDebug("pins: audit: %v", err)
	}
	pinsBridgeAudit = audit
	bus := pins.NewBus(reg, permissionsAuthorizer{dangerous: dangerousPins}, audit)
	// Провайдеры аддонов — после создания шины (нужен bus.RegisterProvider).
	addons.RegisterOutProviders(bus)
	// Durable replay: журнал входных событий с ротацией.
	if j, jerr := pins.NewJournal(paths.LogsJoin("pins-events.jsonl"), 0); jerr != nil {
		logDebug("pins: journal: %v", jerr)
	} else {
		bus.SetJournal(j)
	}
	// telegram — основной провайдер уведомлений (Ф2); console — для
	// headless/отладки и явного target=console.
	if err := bus.RegisterProvider("out.notify.text", "telegram", telegramNotifyProvider); err != nil {
		logDebug("pins: telegram provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.text", "outbox", outboxNotifyProvider); err != nil {
		logDebug("pins: outbox provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.edit", "telegram", telegramEditProvider); err != nil {
		logDebug("pins: telegram edit provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.media", "telegram", telegramMediaProvider); err != nil {
		logDebug("pins: telegram media provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.topic", "telegram", telegramTopicProvider); err != nil {
		logDebug("pins: telegram topic provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.text", "console", consoleNotifyProvider); err != nil {
		logDebug("pins: console provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.typing", "telegram", telegramTypingProvider); err != nil {
		logDebug("pins: telegram typing provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.keyboard", "telegram", telegramKeyboardProvider); err != nil {
		logDebug("pins: telegram keyboard provider: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.keyboard", "console", consoleKeyboardProvider); err != nil {
		logDebug("pins: console keyboard provider: %v", err)
	}
	if err := bus.RegisterProvider("out.session.send", "harness", sessionSendProvider); err != nil {
		logDebug("pins: session send provider: %v", err)
	}
	if err := bus.RegisterProvider("out.session.stop", "harness", sessionStopProvider); err != nil {
		logDebug("pins: session stop provider: %v", err)
	}
	if err := bus.RegisterProvider("out.session.spawn", "harness", sessionSpawnProvider); err != nil {
		logDebug("pins: session spawn provider: %v", err)
	}
	if err := bus.RegisterProvider("out.session.answer", "harness", sessionAnswerProvider); err != nil {
		logDebug("pins: session answer provider: %v", err)
	}
	if err := bus.RegisterProvider("out.session.attach", "harness", sessionAttachProvider); err != nil {
		logDebug("pins: session attach provider: %v", err)
	}
	if err := bus.RegisterProvider("out.event.append", "eventlog", eventlogAppendProvider); err != nil {
		logDebug("pins: eventlog provider: %v", err)
	}
	if err := bus.RegisterProvider("out.automation.run", "automation", automationRunProvider); err != nil {
		logDebug("pins: automation run provider: %v", err)
	}
	//: egress set_level — Dangerous (owner-only), провайдер
	// есть: владелец управляет уровнями, прочие субъекты отклоняются
	// авторизатором (deny попадает в аудит шины).
	if err := bus.RegisterProvider("out.egress.set-level", "egress", egressSetLevelProvider); err != nil {
		logDebug("pins: egress set_level provider: %v", err)
	}
	if err := bus.RegisterProvider("out.instance.request", "instances", instanceRequestProvider); err != nil {
		logDebug("pins: instance request provider: %v", err)
	}
	if err := bus.RegisterProvider("out.instance.finish", "instances", instanceFinishProvider); err != nil {
		logDebug("pins: instance finish provider: %v", err)
	}
	if err := bus.RegisterProvider("out.session.action", "actions", sessionActionProvider); err != nil {
		logDebug("pins: actions provider: %v", err)
	}
	for _, op := range typedSessionActions {
		if err := bus.RegisterProvider("out.session."+op.Name, "actions", typedActionProvider(op.Name)); err != nil {
			logDebug("pins: action %s provider: %v", op.Name, err)
		}
	}
	return bus
}

// newPinsWires — встроенные провода. Пока один реальный
// провод — приёмка движка: ответ opencode-сессии уходит в её топик через
// out.notify.text. Провода — данные: id/match/payload редактируемы без
// кода (UI и конфиг — Ф3).
func newPinsWires(bus *pins.Bus) *pins.WireSet {
	set := pins.NewWireSet(bus.Registry())
	add := func(w pins.Wire) {
		if err := set.Add(w); err != nil {
			logDebug("pins: wire %s: %v", w.ID, err)
		}
	}
	add(pins.Wire{
		ID:      "opencode-answer-notify",
		Title:   "opencode answer → топик сессии",
		Enabled: true,
		Builtin: true,
		From:    "in.agent.event",
		Match: map[string]any{
			"harness":       "opencode",
			"payload.event": "answer",
		},
		To:     "out.notify.text",
		Target: "telegram",
		Payload: map[string]any{
			"text":    "{{payload.text}}",
			"session": "{{session}}",
		},
	})
	// slice 3: child turn_end → finish policy через пин.
	// Провайдер no-op для не-automation сессий, поэтому провод может
	// матчить все turn_end без фильтра по имени.
	add(pins.Wire{
		ID:      "child-turn-end-finish",
		Title:   "automation child turn_end → finish policy",
		Enabled: true,
		Builtin: true,
		From:    "in.agent.event",
		Match: map[string]any{
			"payload.event": "turn_end",
		},
		To: "out.instance.finish",
		Payload: map[string]any{
			"session": "{{session}}",
		},
	})
	add(pins.Wire{
		ID:      "child-transcript-error-finish",
		Title:   "automation child API error → failed finish",
		Enabled: true,
		Builtin: true,
		From:    "in.transcript.error",
		Match: map[string]any{
			"payload.kind": "api_error",
		},
		To: "out.instance.finish",
		Payload: map[string]any{
			"session": "{{session}}",
			"failed":  true,
			"error":   "{{payload.message}}",
		},
	})
	add(pins.Wire{
		ID:      "child-agent-error-finish",
		Title:   "automation child harness error → failed finish",
		Enabled: true,
		Builtin: true,
		From:    "in.agent.event",
		Match: map[string]any{
			"payload.event": "error",
		},
		To: "out.instance.finish",
		Payload: map[string]any{
			"session": "{{session}}",
			"failed":  true,
		},
	})
	//: смена egress-уровня — карточка в топик сессии
	// (default → общий чат, session у события пуст).
	add(pins.Wire{
		ID:      "egress-policy-changed-notify",
		Title:   "egress set_level → карточка в топик",
		Enabled: true,
		Builtin: true,
		From:    "in.egress.policy-changed",
		To:      "out.notify.text",
		Target:  "telegram",
		Payload: map[string]any{
			"session": "{{session}}",
			"text":    "🛡️ egress {{payload.session}}: {{payload.old_level}} → {{payload.new_level}} (applied={{payload.applied}})",
		},
	})
	// / С2: human-гейт — кнопки + дайджест одним
	// сообщением (контекст решения рядом с решением).
	add(pins.Wire{
		ID:      "run-gate-ask",
		Title:   "recipe human-гейт pending → дайджест + кнопки владельцу",
		Enabled: true,
		Builtin: true,
		From:    "in.run.event",
		Match: map[string]any{
			"payload.kind":   "gate",
			"payload.status": "pending",
		},
		To:     "out.notify.keyboard",
		Target: "telegram",
		Payload: map[string]any{
			"session":   "{{session}}",
			"thread_id": "{{payload.thread_id}}",
			"text": "🚧 Гейт {{payload.gate}} сценария {{payload.recipe}} (стадия {{payload.stage}}), " +
				"прогон {{payload.run}} — нужно твоё решение.\n\n{{payload.summary}}\n{{payload.parked_note}}",
			"buttons": []any{
				[]any{
					map[string]any{"text": "✅ Принять", "data": "gate:{{payload.run}}:{{payload.gate}}:pass"},
					map[string]any{"text": "❌ Отклонить", "data": "gate:{{payload.run}}:{{payload.gate}}:fail"},
				},
				[]any{
					map[string]any{"text": "⏰ 1ч", "data": "park:{{payload.run}}:1h"},
					map[string]any{"text": "⏰ 4ч", "data": "park:{{payload.run}}:4h"},
					map[string]any{"text": "⏰ завтра", "data": "park:{{payload.run}}:tmr"},
				},
			},
		},
	})
	//: провал прогона — карточка в топик сессии.
	add(pins.Wire{
		ID:      "run-failed-card",
		Title:   "recipe прогон failed → карточка",
		Enabled: true,
		Builtin: true,
		From:    "in.run.event",
		Match: map[string]any{
			"payload.kind":   "status",
			"payload.status": "failed",
		},
		To:     "out.notify.text",
		Target: "telegram",
		Payload: map[string]any{
			"session":   "{{session}}",
			"thread_id": "{{payload.thread_id}}",
			"text":      "❌ Прогон {{payload.recipe}} {{payload.run}} провален: {{payload.text}}",
		},
	})
	//: успешное завершение прогона — строка-карточка
	// (полный дайджест — этап digest рецепта, это только сигнал).
	add(pins.Wire{
		ID:      "run-done-card",
		Title:   "recipe прогон done → карточка",
		Enabled: true,
		Builtin: true,
		From:    "in.run.event",
		Match: map[string]any{
			"payload.kind":   "status",
			"payload.status": "done",
		},
		To:     "out.notify.text",
		Target: "telegram",
		Payload: map[string]any{
			"session":   "{{session}}",
			"thread_id": "{{payload.thread_id}}",
			"text":      "✅ Прогон {{payload.recipe}} {{payload.run}} завершён — детали на странице «Автоматизация и сценарии»",
		},
	})
	return set
}

// applyConfigWires накладывает config.pins.wires на набор (
// §10.2): пользовательские провода добавляются целиком, встроенные —
// только enabled-оверрайд (определение живёт в коде). Битые провода
// пропускаются с debug-логом: конфиг не должен ронять listener.
func applyConfigWires(set *pins.WireSet, cfg *Config) {
	if set == nil || cfg == nil {
		return
	}
	for _, wc := range cfg.Pins.Wires {
		if wc.Builtin {
			w, ok := set.Get(wc.ID)
			if !ok {
				logDebug("pins: wire %s: встроенный провод не найден — пропуск", wc.ID)
				continue
			}
			if wc.Enabled != nil {
				w.Enabled = *wc.Enabled
			}
			if err := set.Upsert(w); err != nil {
				logDebug("pins: wire %s из конфига: %v", wc.ID, err)
			}
			continue
		}
		w := pins.Wire{
			ID: wc.ID, Title: wc.Title, Enabled: true,
			From: wc.From, Match: wc.Match, To: wc.To, Target: wc.Target,
			Payload: wc.Payload, AllowOnReplay: wc.AllowOnReplay,
			MaxPerMinute: wc.MaxPerMinute,
		}
		if wc.Enabled != nil {
			w.Enabled = *wc.Enabled
		}
		if err := set.Upsert(w); err != nil {
			logDebug("pins: wire %s из конфига: %v", wc.ID, err)
		}
	}
}

// consoleNotifyProvider — минимальный провайдер notify.text до Ф2, когда
// Telegram/outbox станут основными провайдерами. Пишет в stdout listener'а.
func consoleNotifyProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	text, _ := c.PayloadMap()["text"].(string)
	fmt.Printf("[pins] notify: %s\n", text)
	return pins.ProviderResult{OK: true, Detail: map[string]any{"chars": len(text)}}, nil
}

func registerCorePins(reg *pins.Registry) {
	add := func(d pins.Descriptor) { reg.Register(d) }

	add(pins.Descriptor{
		ID: "in.agent.event", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Agent event",
		Description: "Нормализованное событие harness'а (turn/tool/question/error/answer).",
		Sources:     []string{"claudecode", "opencode"},
		// answer несёт полный текст ответа (Telegram делит его на части).
		Limits: pins.Limits{MaxPayloadBytes: 256 << 10},
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"event"},
			Properties: map[string]*pins.Schema{
				"event": {Type: "string"},
				"tool":  {Type: "string"},
				"ok":    {Type: "boolean"},
				"raw":   {},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.session.state", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Session state",
		Description: "Изменения состояния сессии; снапшот флота — in.sessions.snapshot.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"state"},
			Properties: map[string]*pins.Schema{
				"state":  {Type: "string"},
				"since":  {Type: "string"},
				"reason": {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.sessions.snapshot", Kind: pins.KindIn, Mode: pins.ModeState,
		Title:       "Sessions snapshot",
		Description: "Снапшот флота: rich-строки /api/sessions (state, метрики, current_activity, last_result), бэкенды.",
		// 100+ сессий с rich-полями и preview по 220 символов: дефолтных
		// 64 КиБ мало.
		Limits: pins.Limits{MaxPayloadBytes: 256 << 10},
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"sessions"},
			Properties: map[string]*pins.Schema{
				"sessions": {Type: "array", Items: &pins.Schema{Type: "object",
					Description: "rich-строка /api/sessions: session, name, state, state_since, backend, peak, topic_id, path, tmux_alive, last_result, current_activity, metrics"}},
				"at":              {Type: "string"},
				"now":             {Type: "string"},
				"backends":        {Type: "array", Items: &pins.Schema{Type: "string"}},
				"default_backend": {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.session.metrics", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Session metrics",
		Description: "Метрики сессии: actions, токены in/out, cache. Эмитится при изменении и только при внешних подписчиках.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"actions", "tokens_in", "tokens_out"},
			Properties: map[string]*pins.Schema{
				"ready":            {Type: "boolean"},
				"actions":          {Type: "number"},
				"tokens_in":        {Type: "number"},
				"tokens_out":       {Type: "number"},
				"cache_read":       {Type: "number"},
				"today_actions":    {Type: "number"},
				"today_tokens_in":  {Type: "number"},
				"today_tokens_out": {Type: "number"},
				"at":               {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.inbox.message", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Inbox message",
		Description: "Письмо от другого проекта.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"from", "kind"},
			Properties: map[string]*pins.Schema{
				"from":  {Type: "string"},
				"kind":  {Type: "string"},
				"topic": {Type: "string"},
				"path":  {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.transcript.error", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Transcript error",
		Description: "API Error/Not logged in и подобные из транскрипта.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"kind"},
			Properties: map[string]*pins.Schema{
				"kind":    {Type: "string"},
				"message": {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.interp.note", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Interpreter note",
		Description: "Заметка интерпретатора (или drop).",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"trigger"},
			Properties: map[string]*pins.Schema{
				"trigger": {Type: "string"},
				"text":    {Type: "string"},
				"dropped": {Type: "boolean"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.tickets.change", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Tickets change",
		Description: "Статус/заголовок тикета изменился (created/modified/deleted); базовая линия не эмитится.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"project", "ticket", "status", "change"},
			Properties: map[string]*pins.Schema{
				"project": {Type: "string"},
				"ticket":  {Type: "string"},
				"status":  {Type: "string"},
				"title":   {Type: "string"},
				"change":  {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.egress.denied", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Egress denied",
		Description: "Deny-хиты egress-прокси контейнеров: попытки обхода сетевой границы, троттленная сводка с примерами.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"kind", "count"},
			Properties: map[string]*pins.Schema{
				"kind":    {Type: "string"},
				"count":   {Type: "number"},
				"samples": {Type: "array"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.egress.state", Kind: pins.KindIn, Mode: pins.ModeState,
		Title:       "Egress policy state",
		Description: "Применённая egress-политика прокси: hash конфига, уровни и IP сессий, последняя ошибка reconcile.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"applied"},
			Properties: map[string]*pins.Schema{
				"applied":     {Type: "boolean"},
				"config_hash": {Type: "string"},
				"levels":      {Type: "object"},
				"ips":         {Type: "object"},
				"error":       {Type: "string"},
				"at":          {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.egress.policy-changed", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Egress policy changed",
		Description: "Смена egress-уровня сессии/дефолта через out.egress.set-level: old → new, применена ли политика.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"kind", "session", "new_level"},
			Properties: map[string]*pins.Schema{
				"kind":      {Type: "string"},
				"session":   {Type: "string", Description: "имя сессии или default"},
				"old_level": {Type: "string"},
				"new_level": {Type: "string", Enum: []any{"none", "locked", "open"}},
				"applied":   {Type: "boolean"},
				"error":     {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.git.hook", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Git hook",
		Description: "Git-хук инстанса: pre-commit / pre-merge-commit (best-effort, не блокирует).",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"hook"},
			Properties: map[string]*pins.Schema{
				"hook":   {Type: "string"},
				"repo":   {Type: "string"},
				"branch": {Type: "string"},
				"source": {Type: "string"},
				"paths":  {Type: "number"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.run.event", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Run event",
		Description: "Прогон сценария: стадии/артефакты/проблемы/статусы. Пишет CLI `godpack run …` (fail-open), снапшот флота прогонов — in.run.state.",
		Sources:     []string{"run-cli", "automation"},
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"kind"},
			Properties: map[string]*pins.Schema{
				"run":      {Type: "string"},
				"recipe":   {Type: "string"},
				"project":  {Type: "string"},
				"kind":     {Type: "string", Description: "stage|artifact|problem|status|attempt"},
				"stage":    {Type: "string"},
				"event":    {Type: "string", Description: "stage: start|done|skip"},
				"note":     {Type: "string"},
				"path":     {Type: "string"},
				"text":     {Type: "string"},
				"severity": {Type: "string"},
				"status":   {Type: "string", Description: "status: running|done|failed"},
				"summary":  {Type: "string", Description: "gate pending: дайджест решения"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.run.state", Kind: pins.KindIn, Mode: pins.ModeState,
		Title:       "Runs state",
		Description: "Снапшот флота прогонов сценариев: активные/последние прогоны с прогрессом стадий. Строится лениво — при наличии подписчиков.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"runs"},
			Properties: map[string]*pins.Schema{
				"runs": {Type: "array", Items: &pins.Schema{Type: "object",
					Description: "run_id, recipe, status, sid, project, started_at, stages_done/total, problems"}},
				"at": {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.session.question", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Session question",
		Description: "Вопрос/разрешение и его исход: kind=ask_user|permission|answer, status=pending|answered|skipped|timeout.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"kind", "status"},
			Properties: map[string]*pins.Schema{
				"kind":           {Type: "string"},
				"status":         {Type: "string"},
				"tool":           {Type: "string"},
				"questions":      {Type: "number"},
				"question_index": {Type: "number"},
				"source":         {Type: "string"},
				"multi_select":   {Type: "boolean"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.vault.note", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Delivery:    pins.DeliveryLive,
		Title:       "Vault note",
		Description: "Запись/правка заметки vault проекта (PostToolUse, best-effort).",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"path"},
			Properties: map[string]*pins.Schema{
				"path":    {Type: "string"},
				"project": {Type: "string"},
				"tool":    {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.instance.event", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Instance event",
		Description: "created/failed/merged/finished sub-harness-экземпляра.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"project", "instance", "kind"},
			Properties: map[string]*pins.Schema{
				"project":  {Type: "string"},
				"instance": {Type: "string"},
				"kind":     {Type: "string"},
				"reason":   {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.schedule.tick", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Schedule tick",
		Description: "Сработка/пропуск/отсрочка автоматизации.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"name", "outcome"},
			Properties: map[string]*pins.Schema{
				"name":    {Type: "string"},
				"outcome": {Type: "string"},
				"session": {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.telegram.update", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Telegram update",
		Description: "Сообщение/кнопка/вложение из Telegram.",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"kind"},
			Properties: map[string]*pins.Schema{
				"kind":    {Type: "string"},
				"chat_id": {Type: "number"},
				"text":    {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "in.web.action", Kind: pins.KindIn, Mode: pins.ModeEvent,
		Title:       "Web action",
		Description: "Факт действия из web UI (наблюдение, не исполнитель).",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"action"},
			Properties: map[string]*pins.Schema{
				"action":  {Type: "string"},
				"session": {Type: "string"},
			},
		}},
	})

	add(pins.Descriptor{
		ID: "out.notify.text", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Send text notification",
		Description: "Текст в мессенджер/UI; target выбирает провайдера (telegram, console).",
		Limits:      pins.Limits{TimeoutMS: int(notifyCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"text"},
				Properties: map[string]*pins.Schema{
					"text":      {Type: "string"},
					"format":    {Type: "string", Enum: []any{"plain", "html", "markdown"}},
					"target":    {Type: "string"},
					"session":   {Type: "string"},
					"chat_id":   {Type: "number"},
					"thread_id": {Type: "number"},
					"dedup_key": {Type: "string"},
					//: транспорт-нейтральный адрес
					// (ChannelRef строками; числовые TG-поля остаются).
					"channel":    {Type: "string"},
					"thread_ref": {Type: "string"},
				},
			},
			Output: &pins.Schema{Type: "object"},
			Error:  &pins.Schema{Type: "object"},
		},
	})
	add(pins.Descriptor{
		ID: "out.notify.edit", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Edit notification",
		Description: "Правка отправленного сообщения (🔧/💭), опционально снять клавиатуру.",
		Limits:      pins.Limits{TimeoutMS: int(notifyCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"text", "message_id"},
			Properties: map[string]*pins.Schema{
				"text":            {Type: "string"},
				"message_id":      {Type: "number"},
				"chat_id":         {Type: "number"},
				"thread_id":       {Type: "number"},
				"channel":         {Type: "string"}, //
				"thread_ref":      {Type: "string"}, //
				"session":         {Type: "string"},
				"remove_keyboard": {Type: "boolean"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.notify.media", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Send media",
		Description: "Фото/видео/голос/файл с подписью (telegram_out, /photo, /file).",
		Limits:      pins.Limits{TimeoutMS: int(notifyMediaTimeout / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"kind", "path"},
			Properties: map[string]*pins.Schema{
				"kind":       {Type: "string", Enum: []any{"photo", "voice", "video", "file", "document", "auto"}},
				"path":       {Type: "string"},
				"caption":    {Type: "string"},
				"chat_id":    {Type: "number"},
				"thread_id":  {Type: "number"},
				"channel":    {Type: "string"}, //
				"thread_ref": {Type: "string"}, //
				"session":    {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.notify.keyboard", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Notify keyboard",
		Description: "Сообщение с inline-кнопками: кнопки — данные (text + callback data).",
		Limits:      pins.Limits{MaxPayloadBytes: 64 << 10, TimeoutMS: int(15 * time.Second / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"text", "buttons"},
			Properties: map[string]*pins.Schema{
				"text":    {Type: "string"},
				"session": {Type: "string"},
				"buttons": {Type: "array", Items: &pins.Schema{Type: "array", Items: &pins.Schema{
					Type: "object", Required: []string{"text", "data"},
					Properties: map[string]*pins.Schema{
						"text": {Type: "string"}, "data": {Type: "string"},
					},
				}}},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.notify.typing", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Typing indicator",
		Description: "Эфемерный индикатор набора: best-effort, короткий таймаут, без ретраев.",
		// ephemeral: 5 с хватает на sendChatAction; писать в outbox/ждать
		// 429 незачем — потеря индикатора некритична.
		Limits: pins.Limits{TimeoutMS: int(5 * time.Second / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object",
			Properties: map[string]*pins.Schema{
				"chat_id":    {Type: "number"},
				"thread_id":  {Type: "number"},
				"channel":    {Type: "string"}, //
				"thread_ref": {Type: "string"}, //
				"session":    {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.notify.topic", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Ensure topic",
		Description: "Существующий forum-топик сессии или создание нового.",
		Limits:      pins.Limits{TimeoutMS: int(notifyCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"session"},
				Properties: map[string]*pins.Schema{
					"session": {Type: "string"},
				},
			},
			Output: &pins.Schema{
				Type: "object", Required: []string{"topic_id"},
				Properties: map[string]*pins.Schema{
					"topic_id": {Type: "number"},
				},
			},
		},
	})
	add(pins.Descriptor{
		ID: "out.session.send", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Send text to session",
		Description: "Ввод текста в сессию (answering-режим, автостарт, tmux/opencode).",
		Limits:      pins.Limits{TimeoutMS: int(sessionCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"text", "session"},
			Properties: map[string]*pins.Schema{
				"text":    {Type: "string"},
				"session": {Type: "string"},
				//: mattermost — легитимный source входящего (иначе
				// deliverUserText из MM-воркера падает на enum).
				"source": {Type: "string", Enum: []any{"telegram", "mattermost", "ui", "hook", "tmux", "system", "backfill"}},
				"notify": {Type: "boolean"},
				"mode":   {Type: "string", Enum: []any{"deliver", "inject"}},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.session.stop", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Stop session",
		Description: "Прервать ход сессии: Esc в tmux или abort opencode.",
		Limits:      pins.Limits{TimeoutMS: int(sessionCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"session"},
			Properties: map[string]*pins.Schema{
				"session": {Type: "string"},
				"source":  {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.automation.run", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Run automation",
		Description: "Запустить автоматизацию немедленно (вне расписания).",
		Limits:      pins.Limits{TimeoutMS: int(automationRunTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"name"},
				Properties: map[string]*pins.Schema{
					"name": {Type: "string"},
				},
			},
			Output: &pins.Schema{
				Type: "object", Required: []string{"outcome"},
				Properties: map[string]*pins.Schema{
					"name":    {Type: "string"},
					"outcome": {Type: "string", Enum: []any{"executed", "error"}},
				},
			},
		},
	})
	add(pins.Descriptor{
		ID: "out.session.spawn", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Spawn session",
		Description: "Создать/пересоздать сессию: топик, tmux/opencode, ожидание CLI, промпт.",
		Limits:      pins.Limits{TimeoutMS: int(sessionCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"session"},
				Properties: map[string]*pins.Schema{
					"session": {Type: "string"},
					"prompt":  {Type: "string"},
					"workdir": {Type: "string"},
					"backend": {Type: "string"},
					"harness": {Type: "string", Enum: []any{"claudecode", "opencode"}},
				},
			},
			Output: &pins.Schema{
				Type: "object", Required: []string{"topic_id"},
				Properties: map[string]*pins.Schema{
					"topic_id":  {Type: "number"},
					"harness":   {Type: "string"},
					"restarted": {Type: "boolean"},
				},
			},
		},
	})
	add(pins.Descriptor{
		ID: "out.instance.request", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Request instance",
		Description: "Заявка на sub-harness-инстанс (instance.requested); создание — воркер заявок.",
		Limits:      pins.Limits{TimeoutMS: int(instanceRequestTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"project"},
				Properties: map[string]*pins.Schema{
					"project":        {Type: "string"},
					"actor":          {Type: "string"},
					"reason":         {Type: "string"},
					"ref":            {Type: "string"},
					"request_id":     {Type: "string"},
					"parent_session": {Type: "string"},
					"parent_path":    {Type: "string"},
					"cross_session":  {Type: "string"},
					// (delegate v1): ручки ребёнка.
					"backend":    {Type: "string"},
					"harness":    {Type: "string"},
					"max_tokens": {Type: "integer"},
					"zones": {Type: "object", Properties: map[string]*pins.Schema{
						"write":         {Type: "array", Items: &pins.Schema{Type: "string"}},
						"read":          {Type: "array", Items: &pins.Schema{Type: "string"}},
						"full":          {Type: "boolean"},
						"cross_session": {Type: "string"},
					}},
				},
			},
			Output: &pins.Schema{
				Type: "object", Required: []string{"id"},
				Properties: map[string]*pins.Schema{
					"id":      {Type: "string"},
					"project": {Type: "string"},
					"status":  {Type: "string"},
				},
			},
		},
	})
	add(pins.Descriptor{
		ID: "out.instance.finish", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Finish instance",
		Description: "Завершить automation-child по turn_end: review/auto/discard. Для ручных инстансов — no-op.",
		Limits:      pins.Limits{TimeoutMS: int(instanceFinishTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"session"},
				Properties: map[string]*pins.Schema{
					"session": {Type: "string"},
					"force":   {Type: "boolean"},
					"no_qa":   {Type: "boolean"},
					"failed":  {Type: "boolean"},
					"error":   {Type: "string"},
				},
			},
			Output: &pins.Schema{
				Type: "object",
				Properties: map[string]*pins.Schema{
					"ok":     {Type: "boolean"},
					"action": {Type: "string"},
					"state":  {Type: "string"},
					"child":  {Type: "string"},
				},
			},
		},
	})
	add(pins.Descriptor{
		ID: "out.session.answer", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Answer question",
		Description: "Ответ на AskUserQuestion: вариант, текст, multiselect или skip (протокол qN-файлов).",
		Limits:      pins.Limits{TimeoutMS: int(sessionCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"session"},
				Properties: map[string]*pins.Schema{
					"session":        {Type: "string"},
					"skip":           {Type: "boolean"},
					"question_index": {Type: "number"},
					"option_index":   {Type: "number"},
					"text":           {Type: "string"},
					"multi_select":   {Type: "boolean"},
					"source":         {Type: "string", Enum: []any{"telegram", "mattermost", "ui", "hook", "tmux", "system", "backfill"}},
				},
			},
			Output: &pins.Schema{
				Type: "object", Required: []string{"kind"},
				Properties: map[string]*pins.Schema{
					"question_index": {Type: "number"},
					"kind":           {Type: "string", Enum: []any{"option", "text", "skip"}},
					"path":           {Type: "string"},
				},
			},
		},
	})
	add(pins.Descriptor{
		ID: "out.session.attach", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Attach file",
		Description: "Перенести локальный файл (upload/Telegram) в user_attachments/ проекта.",
		Limits:      pins.Limits{TimeoutMS: int(sessionCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"session", "path"},
				Properties: map[string]*pins.Schema{
					"session": {Type: "string"},
					"path":    {Type: "string"},
					"name":    {Type: "string"},
					"kind":    {Type: "string", Enum: []any{"image", "document"}},
				},
			},
			Output: &pins.Schema{
				Type: "object", Required: []string{"path"},
				Properties: map[string]*pins.Schema{
					"path": {Type: "string"},
				},
			},
		},
	})
	add(pins.Descriptor{
		ID: "out.session.action", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Run session action",
		Description: "Команда godpack из реестра действий.",
		Limits:      pins.Limits{TimeoutMS: int(sessionActionTimeout / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"name"},
			Properties: map[string]*pins.Schema{
				"name":    {Type: "string"},
				"args":    {Type: "string"},
				"session": {Type: "string"},
			},
		}},
	})
	for _, op := range typedSessionActions {
		add(pins.Descriptor{
			ID: "out.session." + op.Name, Kind: pins.KindOut, Mode: pins.ModeCall,
			Title:       op.Title,
			Description: op.Desc,
			Limits:      pins.Limits{TimeoutMS: int(sessionActionTimeout / time.Millisecond)},
			Schemas: pins.Schemas{
				Input: &pins.Schema{Type: "object", Properties: map[string]*pins.Schema{
					"session": {Type: "string"},
					"args":    {Type: "string"},
				}},
				Output: actionDetailSchema(),
			},
		})
	}
	add(pins.Descriptor{
		ID: "out.event.append", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Append event",
		Description: "Durable-запись журнала (только свой namespace).",
		Limits:      pins.Limits{MaxPayloadBytes: 256 << 10, TimeoutMS: int(eventAppendTimeout / time.Millisecond)},
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"session", "type"},
			Properties: map[string]*pins.Schema{
				"session": {Type: "string"},
				"type":    {Type: "string"},
				"source":  {Type: "string"},
				"role":    {Type: "string"},
				"text":    {Type: "string"},
				"fp":      {Type: "string"},
				"meta":    {Type: "object"},
				"ts":      {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.http.request", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "External HTTP request (dangerous)",
		Description: "Опасный пин; выключен по умолчанию.",
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"url"},
			Properties: map[string]*pins.Schema{
				"method":  {Type: "string", Enum: []any{"GET", "POST", "PUT", "PATCH", "DELETE"}},
				"url":     {Type: "string"},
				"headers": {Type: "object"},
				"body":    {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.shell.exec", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Run shell command (dangerous)",
		Description: "Опасный пин; выключен по умолчанию.",
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"cmd"},
			Properties: map[string]*pins.Schema{
				"cmd": {Type: "string"},
				"cwd": {Type: "string"},
			},
		}},
	})
	add(pins.Descriptor{
		ID: "out.egress.set-level", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Set egress level (dangerous)",
		Description: "Сменить egress-уровень сессии или дефолт: none|locked|open. Dangerous, owner-only; применяется reconcile'ом без пересоздания контейнера.",
		Limits:      pins.Limits{TimeoutMS: int(sessionCallTimeout / time.Millisecond)},
		Schemas: pins.Schemas{
			Input: &pins.Schema{
				Type: "object", Required: []string{"level"},
				Properties: map[string]*pins.Schema{
					"session": {Type: "string", Description: "имя сессии; пусто/\"default\" — container.egress_level"},
					"level":   {Type: "string", Enum: []any{"none", "locked", "open"}},
					"ttl":     {Type: "string", Description: "не в v1 — заданный ttl отклоняется"},
				},
			},
			Output: &pins.Schema{Type: "object"},
			Error:  &pins.Schema{Type: "object"},
		},
	})
	add(pins.Descriptor{
		ID: "out.fs.write", Kind: pins.KindOut, Mode: pins.ModeCall,
		Title:       "Write file (dangerous)",
		Description: "Опасный пин; выключен по умолчанию.",
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"path"},
			Properties: map[string]*pins.Schema{
				"path":    {Type: "string"},
				"content": {Type: "string"},
				"append":  {Type: "boolean"},
			},
		}},
	})
}

// resetPinsBusForTest пересоздаёт шину и провода с путями audit/journal
// от ТЕКУЩЕГО GODPACK_HOME (D-1, контейнерная приёмка fixtest3):
// init() вяжет pins.jsonl/pins-events.jsonl на старт процесса, поэтому
// t.Setenv(GODPACK_HOME) внутри теста на них не действовал. Вызывается
// из isolateHome. Состояние (подписки/провайдеры) пересоздаётся теми же
// конструкторами — семантика шины не меняется.
func resetPinsBusForTest() {
	pinsBus = newPinsBus()
	pinsWires = newPinsWires(pinsBus)
}
