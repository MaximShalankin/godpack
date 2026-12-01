// protocol.go — рендер протокола прогона: блок, который
// инжектится агенту в промпт. Агент «сверяется сам с собой» — протокол
// у него в контексте всё время; маркеры CLI возвращают прогресс в шину.
package recipes

import (
	"fmt"
	"strings"
)

// ProtocolPrompt рендерит протокол прогона для промпта агента.
func ProtocolPrompt(r Recipe, runID string) string {
	var b strings.Builder
	title := r.Title
	if title == "" {
		title = r.Name
	}
	fmt.Fprintf(&b, "=== СЦЕНАРИЙ godpack: %s (run %s) ===\n", title, runID)
	b.WriteString("Работай по стадиям строго по порядку. Каждую стадию отмечай явно:\n")
	b.WriteString("  godpack run stage " + runID + " start <имя>\n")
	b.WriteString("  godpack run stage " + runID + " done <имя> --note \"итог стадии\"\n")
	b.WriteString("Артефакт стадии: godpack run artifact " + runID + " --path <отн.путь> --stage <имя>\n")
	b.WriteString("Проблема/находка: godpack run problem " + runID + " --text \"...\" --severity info|warn|error\n")
	b.WriteString("Финал: godpack run finish " + runID + "   (провал — --status failed)\n\n")
	b.WriteString("Стадии:\n")
	for i, st := range r.Stages {
		line := fmt.Sprintf(" %d. %s — %s", i+1, st.Name, st.Goal)
		if len(st.Artifacts) > 0 {
			line += fmt.Sprintf(" (артефакты: %s)", strings.Join(st.Artifacts, ", "))
		}
		b.WriteString(line + "\n")
		for _, g := range st.Gates {
			kind := "check"
			hint := ""
			if g.Human {
				kind = "human"
				if g.SummaryFile != "" {
					hint = " — дайджест " + g.SummaryFile + " уйдёт в чат вместе с кнопками"
				}
			}
			fmt.Fprintf(&b, "    гейт %s [%s]%s%s\n", g.ID, kind, gateNote(g), hint)
		}
	}
	fmt.Fprintf(&b, "\nЛимиты: проблем ≤ %d; попыток на гейт ≤ %d (жёсткость: %s).\n",
		r.Caps.MaxProblems, r.Caps.MaxAttempts, r.Enforcement)
	b.WriteString("Не выдумывай стадии и не пропускай маркеры: без них прогресс прогона невидим.\n")
	return b.String()
}

func gateNote(g Gate) string {
	switch g.OnFail {
	case "ask":
		return " — при провале спросит владельца"
	case "fail":
		return " — при провале прогон падает"
	default:
		return ""
	}
}
