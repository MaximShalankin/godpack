package hooks

// pretool_pipeline.go — pre-tool pipeline: единый проход
// PreToolUse-гейтов ДО emitAgentEvent и recordOutputEvents и ВНЕ ветки
// топика — enforcement не зависит от Telegram (сессия без topic_id /
// enabled:false гейтится так же), а deny не оставляет фантомный
// tool_started в event log (закрыт структурно).
//
// Порядок гейтов: tool policy → instance-zone → inbox → tickets → vault.
// Каждый гейт расщеплён (§2): Assess — чистая проверка вердикта (ничего
// не отправляет, не завершает процесс), Notify — доставка warn/notice
// (deliverGateNotices), только в Telegram-ветке при topicID != 0.
// Аудит — единая точка (§3): auditGateVerdict → eventlog.AppendAction
//, warn/deny пишутся всегда, allow — только с пометкой гейта
// (MCP-аудит).

import (
	"fmt"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// gateVerdict — вердикт одного гейта pipeline: чистый результат Assess,
// без отправок и выхода из процесса.
type gateVerdict struct {
	Gate    string // источник: tool-policy | instance-zone | inbox | tickets | vault
	Verdict string // allow | warn | deny
	Reason  string // deny — текст агенту (stderr), warn — текст владельцу (топик)
	Notice  string // информационное сообщение в топик (inbox: переходы/квитанция)
	Audit   bool   // писать allow-вердикт в аудит (warn/deny пишутся всегда)
}

// gateDenyError — deny пайплайна как ошибка: HandleOutputHook превращает
// её в stderr + exit 2 (вызов блокируется, причина уходит агенту). Ошибкой,
// а не прямым os.Exit в гейте — чтобы проход был тестируем в процессе.
type gateDenyError struct{ v gateVerdict }

func (e *gateDenyError) Error() string { return e.v.Reason }

// runPreToolPipeline — единый проход PreToolUse-гейтов (3):
// tool policy → instance-zone → inbox → tickets → vault. Каждый вердикт
// проходит аудит; deny обрывает проход (побеждает первый по порядку) и
// возвращается вызывающему — ДО любых tool-событий. warn/notice копятся
// для Telegram-ветки (deliverGateNotices).
func runPreToolPipeline(cfg *tconfig.Config, hd *HookData, sessionName string) (deny *gateVerdict, notices []gateVerdict) {
	if hd == nil || hd.HookEventName != "PreToolUse" {
		return nil, nil
	}
	// Порядок — часть контракта: не менять без тикета.
	assessors := []func(*tconfig.Config, *HookData, string) *gateVerdict{
		assessToolPolicyGate,
		assessInstanceZoneGate,
		assessInboxGate,
		assessTicketsGate,
		assessVaultGate,
	}
	for _, assess := range assessors {
		v := assess(cfg, hd, sessionName)
		if v == nil {
			continue
		}
		auditGateVerdict(sessionName, hd, *v)
		if v.Verdict == "deny" {
			logDebug("pretool: DENY gate=%s session=%s tool=%s: %s", v.Gate, sessionName, hd.ToolName, v.Reason)
			return v, notices
		}
		if v.Verdict == "warn" || v.Notice != "" {
			notices = append(notices, *v)
		}
	}
	return nil, notices
}

// runPostToolPipeline — PostToolUse-часть pipeline: deny
// здесь нет (запись уже сделана) — inbox фиксирует переходы статусов и
// напоминает о квитанции, vault обновляет индекс (reindex — side effect,
// не вердикт). Уведомления копятся для Telegram-ветки; warn — в аудит.
func runPostToolPipeline(cfg *tconfig.Config, hd *HookData, sessionName string) (notices []gateVerdict) {
	if hd == nil || hd.HookEventName != "PostToolUse" {
		return nil
	}
	if v := assessInboxGate(cfg, hd, sessionName); v != nil {
		auditGateVerdict(sessionName, hd, *v)
		if v.Verdict == "warn" || v.Notice != "" {
			notices = append(notices, *v)
		}
	}
	vaultReindexAfterWrite(cfg, hd, sessionName)
	return notices
}

// auditGateVerdict — единая точка аудита вердиктов:
// warn/deny — всегда, allow — только если гейт пометил Audit (MCP-аудит
// ). Писатель — eventlog.AppendAction, не новый.
// Best-effort: аудит не блокирует вызов.
func auditGateVerdict(sessionName string, hd *HookData, v gateVerdict) {
	if v.Verdict == "allow" && !v.Audit {
		return
	}
	if v.Verdict != "allow" {
		logDebug("pretool: %s gate=%s session=%s tool=%s: %s",
			strings.ToUpper(v.Verdict), v.Gate, sessionName, hd.ToolName, v.Reason)
	}
	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	tool := ""
	if hd != nil {
		tool = hd.ToolName
	}
	_, _ = lg.AppendAction(eventlog.SourceHook, sessionName, eventlog.ActionFields{
		Action:  fmt.Sprintf("gate:%s tool:%s", v.Gate, tool),
		OK:      v.Verdict != "deny",
		Verdict: v.Verdict,
		Err:     TextPreview(v.Reason, 200),
		Actor:   eventlog.ActorHook,
	})
}

// auditResolveMiss — аудит-строка resolve=miss: cwd вне
// всех проектов реестра — enforcement не применялся, след фиксируем.
func auditResolveMiss(hd *HookData) {
	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	_, _ = lg.AppendAction(eventlog.SourceHook, "", eventlog.ActionFields{
		Action:  "resolve=miss",
		OK:      true,
		Verdict: "allow",
		Err:     TextPreview("cwd="+hd.Cwd+" tool="+hd.ToolName, 200),
		Actor:   eventlog.ActorHook,
	})
}

// deliverGateNotices — Notify-часть гейтов: вызывается
// только из Telegram-ветки (topicID/GroupID != 0). Warn без топика в
// группу с threadID 0 не уходит — его след остаётся в аудите.
func deliverGateNotices(cfg *tconfig.Config, sessionName string, topicID int64, notices []gateVerdict) {
	if cfg == nil || topicID == 0 || cfg.GroupID == 0 {
		return
	}
	for _, v := range notices {
		var msgs []string
		if v.Verdict == "warn" && v.Reason != "" {
			msgs = append(msgs, v.Reason)
		}
		if v.Notice != "" {
			msgs = append(msgs, v.Notice)
		}
		for _, m := range msgs {
			if err := NotifyAsync(cfg, cfg.GroupID, topicID, m, ""); err != nil {
				logDebug("pretool: notify enqueue failed gate=%s session=%s: %v", v.Gate, sessionName, err)
			}
		}
	}
}
