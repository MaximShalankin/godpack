package main

// run_parking.go — парковка прогонов у human-гейта.
//
// Семантика: status прогона остаётся running, а state=awaiting-owner +
// parked_until говорят watchdog'у «владелец ещё думает». Snooze 1ч/4ч/
// завтра перезаписывает срок; ответ владельца снимает парковку и
// возвращает агента в прогон (inject, а при мёртвой сессии — resume).

import (
	"fmt"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/recipes"
)

// defaultParkUntil — срок парковки по умолчанию при входе в human-гейт.
func defaultParkUntil(now time.Time) time.Time {
	return now.Add(recipes.DefaultParkWindow)
}

// snoozeUntil разбирает snooze-код из кнопки/API (1h|4h|tmr|tomorrow).
// "завтра" — следующий день, 09:00 локального времени.
func snoozeUntil(kind string, now time.Time) (time.Time, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "1h", "1ч":
		return now.Add(time.Hour), nil
	case "4h", "4ч":
		return now.Add(4 * time.Hour), nil
	case "tmr", "tomorrow", "завтра":
		y, mo, d := now.Date()
		return time.Date(y, mo, d+1, 9, 0, 0, 0, now.Location()), nil
	default:
		return time.Time{}, fmt.Errorf("snooze: ожидалось 1h|4h|tmr, got %q", kind)
	}
}

// parkRunForGate паркует прогон на время ожидания владельца и сообщает
// об этом шине (kind=parked). Ошибка парковки не должна ронять гейт:
// гейт важнее метаданных, поэтому вызывающий только логирует.
func parkRunForGate(m recipes.Meta, gateID, stage string, now time.Time) recipes.Meta {
	updated, err := recipes.Park(m.Recipe, m.RunID, defaultParkUntil(now), now)
	if err != nil {
		fmt.Printf("[parking] %s/%s: %v\n", m.Recipe, m.RunID, err)
		return m
	}
	emitRunParkedPin(updated, "parked", "human-гейт "+gateID+" стадии "+stage)
	return updated
}

// unparkRun снимает парковку и сообщает шине (kind=parked, status=unparked).
func unparkRun(m recipes.Meta, reason string, now time.Time) recipes.Meta {
	updated, err := recipes.Unpark(m.Recipe, m.RunID, reason, now)
	if err != nil {
		fmt.Printf("[parking] %s/%s: %v\n", m.Recipe, m.RunID, err)
		return m
	}
	if updated.State == "" && updated.ParkedUntil == nil {
		emitRunParkedPin(updated, "unparked", reason)
	}
	return updated
}

// emitRunParkedPin — событие парковки в in.run.event для UI/фида.
func emitRunParkedPin(m recipes.Meta, status, text string) {
	payload := map[string]any{
		"run": m.RunID, "recipe": m.Recipe, "kind": "parked", "status": status,
	}
	if text != "" {
		payload["text"] = text
	}
	if m.ParkedUntil != nil {
		payload["until"] = m.ParkedUntil.Format(time.RFC3339)
		payload["parked_note"] = parkedNote(m)
	}
	emitRunPayloadPin(m, payload)
}

// parkedNote — человекочитаемая строка о парковке (пусто, если её нет).
func parkedNote(m recipes.Meta) string {
	if m.ParkedUntil == nil {
		return ""
	}
	return "⏰ припарковано до " + m.ParkedUntil.Local().Format("02.01 15:04") +
		" (владелец может ответить позже)"
}

// snoozeButtons — ряд кнопок snooze для human-гейта.
func snoozeButtons(runID string) []any {
	return []any{
		map[string]any{"text": "⏰ 1ч", "data": "park:" + runID + ":1h"},
		map[string]any{"text": "⏰ 4ч", "data": "park:" + runID + ":4h"},
		map[string]any{"text": "⏰ завтра", "data": "park:" + runID + ":tmr"},
	}
}

// findRunByID ищет прогон по id среди всех рецептов.
func findRunByID(runID string) (recipes.Meta, bool) {
	runs, err := recipes.ListRuns("")
	if err != nil {
		return recipes.Meta{}, false
	}
	for _, m := range runs {
		if m.RunID == runID {
			return m, true
		}
	}
	return recipes.Meta{}, false
}

// humanGateResolved — закрыт ли human-гейт по текущему журналу результатов.
// Бинарный pass/fail или все пункты itemized получают вердикт.
func humanGateResolved(results []recipes.GateResult, gateID string) bool {
	hs := recipes.HumanGate(results, gateID)
	if hs.PlainRes != "" {
		return true
	}
	return len(hs.Items) > 0 && len(hs.Verdicts) >= len(hs.Items)
}

// handleRunParkCallback — кнопка snooze в сообщении human-гейта:
// park:<run-id>:<1h|4h|tmr>. Срок перезаписывается от «сейчас».
func handleRunParkCallback(config *Config, cb *CallbackQuery) {
	parts := strings.Split(strings.TrimPrefix(cb.Data, "park:"), ":")
	if len(parts) != 2 {
		logDebug("[callback] park: bad format %q", cb.Data)
		return
	}
	runID, kind := parts[0], parts[1]
	m, ok := findRunByID(runID)
	if !ok {
		answerCallbackQuery(config, cb.ID, "⚠️ прогон не найден")
		return
	}
	if m.Status != recipes.RunStatusRunning {
		answerCallbackQuery(config, cb.ID, "⏹ прогон уже закрыт")
		return
	}
	now := time.Now()
	until, err := snoozeUntil(kind, now)
	if err != nil {
		answerCallbackQuery(config, cb.ID, "⚠️ "+err.Error())
		return
	}
	updated, err := recipes.Park(m.Recipe, m.RunID, until, now)
	if err != nil {
		answerCallbackQuery(config, cb.ID, "⚠️ "+err.Error())
		return
	}
	emitRunParkedPin(updated, "parked", "snooze "+kind)
	answerCallbackQuery(config, cb.ID,
		"⏰ отложено до "+until.Local().Format("02.01 15:04"))
}

// handleRunResumeCallback — кнопка «возобновить»: runresume:<run-id>.
func handleRunResumeCallback(config *Config, cb *CallbackQuery) {
	runID := strings.TrimPrefix(cb.Data, "runresume:")
	m, ok := findRunByID(runID)
	if !ok {
		answerCallbackQuery(config, cb.ID, "⚠️ прогон не найден")
		return
	}
	if err := resumeRun(m, "telegram resume"); err != nil {
		answerCallbackQuery(config, cb.ID, "⚠️ "+err.Error())
		return
	}
	answerCallbackQuery(config, cb.ID, "▶ прогон возобновлён")
}
