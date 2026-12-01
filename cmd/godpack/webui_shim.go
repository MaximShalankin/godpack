package main

// webui_shim.go — шим на internal/webui (волна webui):
// веб-сервер, API, файлы и job-store живут в пакете; здесь — алиасы для
// listener'а (startWebUI) и cmd_table (uiPort) и вайринг швов пакета на
// main-склейку (config store, actions, eventlog_glue, backfill, interpreter).

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"

	// Встроенные аддоны (порция 4.1):
	// регистрация из init(); webui отдаёт их статику через реестр
	// addons.RegisterHandler, сам конкретные аддоны не импортирует.
	//: mascot/city/fleetclock/runs вынесены в дисковые
	// аддоны (отдельные репо godpack-addon-<id>).
	//: esllimits — внешний Go-воркер (заготовка
	// godpack-addon-esllimits), waves — гибрид: панель на диске, Go-движок
	// анализа транскриптов остался в ядре (привилегированная зона).
	_ "github.com/MaximShalankin/godpack/internal/addons/instances"
	"github.com/MaximShalankin/godpack/internal/addons/tickets"
	"github.com/MaximShalankin/godpack/internal/addons/waves"
	"github.com/MaximShalankin/godpack/internal/answers"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/recipes"
	"github.com/MaximShalankin/godpack/internal/sessionview"
	"github.com/MaximShalankin/godpack/internal/webui"
)

var (
	startWebUI = webui.Start
	uiPort     = webui.UIPort
)

// Вайринг швов пакета (var-инициализация, порядок init не важен).
var _ = wireWebUISeams()

func wireWebUISeams() bool {
	webui.Version = version
	webui.BuildHash = buildHash
	webui.DebugLog = logDebug
	webui.CurrentConfig = currentConfig
	webui.UpdateConfig = withConfigUpdate
	webui.ConfigPath = getConfigPath
	webui.InterpWarmupOnce = interpWarmupOnce
	webui.BackfillSession = backfillSession
	webui.DeliverUserText = deliverUserText
	webui.StopSession = stopSession
	webui.InstanceRequest = requestInstance
	webui.AttachFile = func(req webui.AttachRequest) (string, error) {
		return attachSession(currentConfig(), AttachRequest{
			Session: req.Session, Path: req.Path, Name: req.Name, Kind: req.Kind,
		})
	}
	webui.AnswerQuestion = func(req webui.AnswerRequest) (webui.AnswerResult, error) {
		//: web — тот же resolver, что Telegram. Открытый
		// ask-вопрос сессии+индекса резолвится в сторе (first-answer-wins,
		// stale, cross-channel close карточки в TG); без объекта (вопрос
		// без карточек/legacy) — прежний путь через out.session.answer.
		if req.QuestionIndex >= 0 {
			for _, s := range answersStores() {
				if q, ok := s.OpenAskByIndex(req.Session, req.QuestionIndex); ok {
					choice := webAskChoice(req)
					//: свободный текст на вопрос с вариантами диалог
					// не принимает (Enter подтверждает первый вариант) —
					// нормализуем «2»/текст варианта в индекс, остальное
					// честной ошибкой, вопрос остаётся открытым.
					if req.Text != "" && !req.Skip && !req.MultiSelect {
						normalized, err := normalizeAskTextChoice(q.Ask(), req.Text)
						if err != nil {
							return webui.AnswerResult{}, err
						}
						choice = normalized
					}
					_, err := answerResolverFor(s).Resolve(answers.Answer{
						Kind: answers.KindAsk, ObjectID: q.ID, Choice: choice,
						Transport: "web", MessageRef: "web",
					})
					if err != nil {
						return webui.AnswerResult{}, err
					}
					return webui.AnswerResult{QuestionIndex: req.QuestionIndex, Kind: "answer"}, nil
				}
			}
		}
		res, err := answerSession(currentConfig(), AnswerRequest{
			Session: req.Session, Skip: req.Skip,
			QuestionIndex: req.QuestionIndex, OptionIndex: req.OptionIndex,
			Text: req.Text, MultiSelect: req.MultiSelect, Source: req.Source,
		})
		return webui.AnswerResult{QuestionIndex: res.QuestionIndex, Kind: res.Kind}, err
	}
	webui.ProjectPathForSession = getProjectPathForSession
	webui.RunRecipe = func(cfg *Config, recipe, project, session, preamble string) (string, error) {
		return RunRecipeNow(cfg, recipe, project, session, preamble)
	}
	webui.ParkRun = func(runID, until string) error {
		m, ok := findRunByID(runID)
		if !ok {
			return fmt.Errorf("прогон не найден: %s", runID)
		}
		if m.Status != recipes.RunStatusRunning {
			return fmt.Errorf("прогон %s уже %s", m.RunID, m.Status)
		}
		ts, err := snoozeUntil(until, time.Now())
		if err != nil {
			return err
		}
		updated, err := recipes.Park(m.Recipe, m.RunID, ts, time.Now())
		if err != nil {
			return err
		}
		emitRunParkedPin(updated, "parked", "web snooze "+until)
		return nil
	}
	webui.ResumeRun = func(runID string) error {
		m, ok := findRunByID(runID)
		if !ok {
			return fmt.Errorf("прогон не найден: %s", runID)
		}
		return resumeRun(m, "web resume")
	}
	webui.AppendEvent = appendSessionEvent
	webui.PinsBus = func() *pins.Bus { return pinsBus }
	webui.PinsActions = func() any { return BuildActionCatalog() }
	webui.AnswerPermission = func(id, decision, by string) (webui.PermissionAnswer, error) {
		p, err := answerPermissionRequest(id, decision, by)
		return webui.PermissionAnswer{
			ID: p.ID, Session: p.Session, Status: p.Status, Decision: p.Decision,
		}, err
	}
	webui.DangerousPins = func() []string {
		out := make([]string, 0, len(dangerousPins))
		for id := range dangerousPins {
			out = append(out, id)
		}
		sort.Strings(out)
		return out
	}
	webui.ListPermissions = func(session string) ([]webui.PermissionPending, error) {
		list, err := permissionPendingStoreForSession(session).ListSession(session)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		out := make([]webui.PermissionPending, 0, len(list))
		for _, p := range list {
			if p.Status != permissions.PendingPending {
				continue
			}
			out = append(out, webui.PermissionPending{
				ID: p.ID, Session: p.Session, Tool: p.Tool, Summary: p.Summary,
				CreatedAt: p.CreatedAt,
				Stale:     now.Sub(p.CreatedAt) > permissions.StaleAfter,
			})
		}
		return out, nil
	}
	webui.PinsWires = func() *pins.WireSet { return pinsWires }
	sessionview.LastAssistant = func(session string) (string, time.Time, bool) {
		c, ok := readLastAssistant(session)
		if !ok {
			return "", time.Time{}, false
		}
		return c.Text, c.TS, true
	}
	// Аддон tickets: реестр проектов для доски; доставка
	// промпта «В работу» и событие в event log — порция 3.
	tickets.CurrentConfig = currentConfig
	tickets.DebugLog = logDebug
	tickets.DeliverUserText = deliverUserText
	tickets.AppendEvent = appendSessionEvent
	// Аддон waves: контекст сессий из Claude-транскриптов.
	// P3: пакет больше не регистрирует манифест — только Go-API движка.
	waves.CurrentConfig = currentConfig
	// CLI `godpack addons …` перечитывает ~/.godpack-addons без listener'а
	// (шов cmd_addons.go; вайринг — здесь, как и остальные швы webui).
	scanExternalAddonsHook = webui.ScanExternalAddons
	return true
}

// readUIAPIToken — токен web UI из ~/.godpack/api-token (:
// передаётся браузеру через #token=, файл 0600 читается только
// владельцем).
func readUIAPIToken() string {
	data, err := os.ReadFile(paths.File(".godpack/api-token"))
	if err != nil {
		return ""
	}
	tok := strings.TrimSpace(string(data))
	if len(tok) < 32 {
		return ""
	}
	return tok
}
