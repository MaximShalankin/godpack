package webui

// seams.go — швы на listener-склейку main (волна webui),
// по образцу internal/hooks/seams.go: main выставляет их в webui_shim.go.
// Без установки каждый шов деградирует в безопасный no-op. Обёртки ниже
// носят прежние имена, чтобы перенесённый код не менялся.

import (
	"errors"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// Version / BuildHash — версия бинарника для /api/health и settings
// (main version/buildHash).
var Version = "dev"
var BuildHash = "dev"

// DebugLog — отладочный лог main.
var DebugLog = func(format string, args ...any) {}

// CurrentConfig — снапшот конфига из store listener'а (Р3.1б).
var CurrentConfig func() *tconfig.Config

// ConfigPath — путь конфига для settings-ответа.
// Запись конфига — только через UpdateConfig (единый писатель).
var ConfigPath func() string

// UpdateConfig — сериализованная read-modify-write конфига (main:
// withConfigUpdate). Используется проводами (config.pins.wires,
// ), чтобы правки из UI не терялись при параллельных
// записях.
var UpdateConfig func(fn func(*tconfig.Config) error) error

// InterpWarmupOnce — keep-alive интерпретатора после смены настроек
// (interpreter.go, main;).
var InterpWarmupOnce func(cfg *tconfig.Config)

// BackfillSession — догрузка хвоста транскрипта в event log при открытии
// сессии (transcript_backfill.go, main;).
var BackfillSession func(session string, info *tconfig.SessionInfo) error

// DeliverUserText / StopSession — общий слой действий (actions.go, main;
// ).
var DeliverUserText func(config *tconfig.Config, sessName, text string, source eventlog.Source, notify func(string)) (actions.DeliveryResult, error)
var StopSession func(sessName string, source eventlog.Source) error

// AnswerQuestion — запись ответа на AskUserQuestion через
// out.session.answer: единый протокол qN-файлов.
var AnswerQuestion func(req AnswerRequest) (AnswerResult, error)

// InstanceRequest — заявка на sub-harness-инстанс через
// out.instance.request.
var InstanceRequest func(req instances.Request) (string, error)

// AttachFile — перенос вложения в user_attachments/ проекта через
// out.session.attach.
var AttachFile func(req AttachRequest) (string, error)

// AnswerPermission — ответ на pending-разрешение (;
// main: permission_gate.go). by = web|telegram|pane.
var AnswerPermission func(id, decision, by string) (PermissionAnswer, error)

// PermissionAnswer — результат применения решения.
type PermissionAnswer struct {
	ID       string `json:"id"`
	Session  string `json:"session"`
	Status   string `json:"status"`
	Decision string `json:"decision,omitempty"`
}

// DangerousPins — опасные пины из каталога (main: dangerousPins) для UI
// грантов.
var DangerousPins func() []string

// ListPermissions — ожидающие разрешения сессии (main: permission_gate.go).
var ListPermissions func(session string) ([]PermissionPending, error)

// PermissionPending — pending-разрешение для инспектора.
type PermissionPending struct {
	ID        string
	Session   string
	Tool      string
	Summary   string
	CreatedAt time.Time
	Stale     bool
}

// AttachRequest — зеркало контракта пина out.session.attach.
type AttachRequest struct {
	Session string
	Path    string
	Name    string
	Kind    string
}

// AnswerRequest / AnswerResult — зеркало контракта пина out.session.answer.
type AnswerRequest struct {
	Session       string
	Skip          bool
	QuestionIndex int // -1 = следующий свободный
	OptionIndex   int // -1 = ответ не вариантом
	Text          string
	MultiSelect   bool
	Source        eventlog.Source
}

type AnswerResult struct {
	QuestionIndex int
	Kind          string
}

// ProjectPathForSession — путь проекта сессии (commands.go, main).
var ProjectPathForSession func(cfg *tconfig.Config, sessionName string) (string, error)

// RunRecipe — ручной запуск прогона рецепта (automation.go, main;
// ). nil → POST /api/runs отвечает 503.
var RunRecipe func(cfg *tconfig.Config, recipe, project, session, preamble string) (string, error)

// ParkRun — snooze парковки прогона: until = 1h|4h|tmr.
// nil → POST /api/runs/<id>/park отвечает 503.
var ParkRun func(runID, until string) error

// ResumeRun — возобновление прогона: inject живой сессии
// или spawn мёртвой. nil → POST /api/runs/<id>/resume отвечает 503.
var ResumeRun func(runID string) error

// AppendEvent — запись в event log (eventlog_glue.go, main).
var AppendEvent func(session string, ev eventlog.Event)

// PinsBus — шина пинов listener'а. nil → API пинов отвечает
// 503 (пакет можно тестировать без вайринга). Шина создаётся в main и
// переживает запросы.
var PinsBus func() *pins.Bus

// PinsWires — набор проводов listener'а: список,
// upsert, enable/disable, удаление. Правки живут в памяти до рестарта.
var PinsWires func() *pins.WireSet

// PinsActions — каталог действий реестра с input/output-схемами
// . nil → /api/pins/actions отвечает 503.
var PinsActions func() any

func logDebug(format string, args ...interface{}) { DebugLog(format, args...) }

func currentConfig() *tconfig.Config {
	if CurrentConfig == nil {
		return nil
	}
	return CurrentConfig()
}

func updateConfig(fn func(*tconfig.Config) error) error {
	if UpdateConfig == nil {
		return errors.New("webui: UpdateConfig seam not set")
	}
	return UpdateConfig(fn)
}

func getConfigPath() string {
	if ConfigPath == nil {
		return ""
	}
	return ConfigPath()
}

func interpWarmupOnce(cfg *tconfig.Config) {
	if InterpWarmupOnce != nil {
		InterpWarmupOnce(cfg)
	}
}

func backfillSession(session string, info *tconfig.SessionInfo) error {
	if BackfillSession == nil {
		return nil
	}
	return BackfillSession(session, info)
}

func deliverUserText(config *tconfig.Config, sessName, text string, source eventlog.Source, notify func(string)) (actions.DeliveryResult, error) {
	if DeliverUserText == nil {
		return actions.DeliveryResult{}, errors.New("webui: DeliverUserText seam not set")
	}
	return DeliverUserText(config, sessName, text, source, notify)
}

func stopSession(sessName string, source eventlog.Source) error {
	if StopSession == nil {
		return errors.New("webui: StopSession seam not set")
	}
	return StopSession(sessName, source)
}

func answerQuestion(req AnswerRequest) (AnswerResult, error) {
	if AnswerQuestion == nil {
		return AnswerResult{}, errors.New("webui: AnswerQuestion seam not set")
	}
	return AnswerQuestion(req)
}

func requestInstance(req instances.Request) (string, error) {
	if InstanceRequest == nil {
		return "", errors.New("webui: InstanceRequest seam not set")
	}
	return InstanceRequest(req)
}

func attachFile(req AttachRequest) (string, error) {
	if AttachFile == nil {
		return "", errors.New("webui: AttachFile seam not set")
	}
	return AttachFile(req)
}

func getProjectPathForSession(cfg *tconfig.Config, sessionName string) (string, error) {
	if ProjectPathForSession == nil {
		return "", errors.New("webui: ProjectPathForSession seam not set")
	}
	return ProjectPathForSession(cfg, sessionName)
}

func dangerousPins() []string {
	if DangerousPins == nil {
		return nil
	}
	return DangerousPins()
}

func listPermissions(session string) ([]PermissionPending, error) {
	if ListPermissions == nil {
		return nil, nil
	}
	return ListPermissions(session)
}

func answerPermission(id, decision, by string) (PermissionAnswer, error) {
	if AnswerPermission == nil {
		return PermissionAnswer{}, errors.New("webui: AnswerPermission seam not set")
	}
	return AnswerPermission(id, decision, by)
}

func appendSessionEvent(session string, ev eventlog.Event) {
	if AppendEvent != nil {
		AppendEvent(session, ev)
	}
}

// statusFeedPath — путь снапшота фиды; тот же источник, что у main
// (statusfeed_writer.go): paths.File (Р3.2).
func statusFeedPath() string { return paths.File(".godpack-status.json") }
