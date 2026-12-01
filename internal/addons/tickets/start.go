package tickets

// start.go — триггер «В работу» (порция 3): подтверждённое
// действие владельца на доске → статус IN_PROGRESS + промпт сессии
// проекта через deliverUserText (тот же путь, что у inbox-watcher'а
//: мёртвая сессия — авто-старт, живая — доставка промптом).
// Никакого watcher'а: триггер инициируется явным действием на доске.

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// Швы на main (вайринг — cmd/godpack/webui_shim.go). Без установки
// триггер меняет только статус (доставка отсутствует — безопасный no-op).
var (
	DeliverUserText func(cfg *tconfig.Config, sessName, text string, source eventlog.Source, notify func(string)) (actions.DeliveryResult, error)
	AppendEvent     func(session string, ev eventlog.Event)
)

// ErrAlreadyInProgress — повторный запуск: тикет уже IN_PROGRESS.
var ErrAlreadyInProgress = errors.New("ticket already in progress")

// startPrompt — промпт-старт сессии проекта (как inboxPrompt).
const startPrompt = "Прочитай `tickets/%s` и приступай к работе по тикету; " +
	"критерии готовности — в тикете, ход работы фиксируй в нём же."

// StartTicket — «В работу»: статус → IN_PROGRESS (mtime-guard), затем
// доставка промпта сессии проекта (авто-старт при мёртвой). Ошибка
// доставки не откатывает статус — возвращается с пояснением.
func StartTicket(cfg *tconfig.Config, project, file string, mtime int64) (ret int64, autoStarted bool, err error) {
	defer func() { audit(project, "ticket-start:"+file, time.Now(), err) }()

	// Текущее состояние — до мутации (предупреждение «уже в работе»).
	dir, err := projectPath(cfg, project)
	if err != nil {
		return 0, false, err
	}
	base, err := ticketFile(file)
	if err != nil {
		return 0, false, err
	}
	body, err := readGuarded(filepath.Join(dir, "tickets", base), mtime)
	if err != nil {
		return 0, false, err
	}
	if ParseTicket(project, base, body).Status == "IN_PROGRESS" {
		return 0, false, ErrAlreadyInProgress
	}

	mt, err := SetTicketStatus(cfg, project, base, "IN_PROGRESS", mtime)
	if err != nil {
		return 0, false, err
	}
	if DeliverUserText == nil {
		return mt, false, nil
	}
	res, derr := DeliverUserText(cfg, project, fmt.Sprintf(startPrompt, base), eventlog.SourceSystem, nil)
	if derr != nil {
		return mt, false, fmt.Errorf("статус обновлён, но доставка промпта не удалась: %w", derr)
	}
	if AppendEvent != nil {
		AppendEvent(project, eventlog.Event{
			Session: project,
			Source:  eventlog.SourceUI,
			Type:    eventlog.TypeSystem,
			Text:    "ticket-start: " + base,
			Meta:    map[string]any{"kind": "ticket_start", "file": base, "auto_started": res.AutoStarted},
		})
	}
	return mt, res.AutoStarted, nil
}
