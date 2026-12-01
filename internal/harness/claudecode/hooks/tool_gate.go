package hooks

// tool_gate.go — политика инструментов: PreToolUse-гейт
// allow/deny/warn по глобусам permissions.projects.*.tools + аудит
// каждого вызова MCP-tool в event log (writer —).
// Ограничение: гейт действует только для Claude Code — у OpenCode
// hook-слоя нет. Enforcement не зависит от Telegram
//: assessToolPolicyGate — чистый вердикт; применение
// (аудит/deny exit 2/warn-уведомление) — единый pre-tool pipeline
// (pretool_pipeline.go), deny работает и для сессии без топика.

import (
	"fmt"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

// assessToolPolicyGate — Assess-часть политики инструментов (расщепление
// ): чистый вердикт по permissions.projects.*.tools, без
// отправок и выхода из процесса. Пустая политика = прежнее поведение
// (nil — гейт не сработал; аудит mcp__*-вызовов сохраняется: allow с
// пометкой Audit).
func assessToolPolicyGate(cfg *tconfig.Config, hd *HookData, sessionName string) *gateVerdict {
	if hd.HookEventName != "PreToolUse" || hd.ToolName == "" {
		return nil
	}
	d := permissions.FromConfig(cfg).AllowTool(sessionName, sessionName, hd.ToolName)
	switch {
	case !d.Allowed:
		return &gateVerdict{Gate: "tool-policy", Verdict: "deny", Reason: fmt.Sprintf(
			"⛔ политика tools (%s): %s — %s. Если нужен доступ — попроси владельца добавить правило в permissions.projects.%s.tools.",
			d.Source, d.Reason, hd.ToolName, sessionName)}
	case d.Warn:
		return &gateVerdict{Gate: "tool-policy", Verdict: "warn", Reason: fmt.Sprintf(
			"⚠️ warn-политика tools: `%s` (%s)", hd.ToolName, d.Reason)}
	case strings.HasPrefix(hd.ToolName, "mcp__") || d.Matched:
		// Аудит MCP-вызовов и сработавших правил: allow-вердикт
		// с пометкой Audit — единая точка запишет его без уведомления.
		return &gateVerdict{Gate: "tool-policy", Verdict: "allow", Reason: d.Reason, Audit: true}
	}
	return nil
}
