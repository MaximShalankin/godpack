package main

// run_resume.go — возобновление прогона без повторного analyze.
//
// Прогон может пережить смерть tmux-сессии: прогресс/артефакты/решения
// лежат на диске. Resume поднимает сессию (или инжектит живую) и даёт
// агенту короткую инструкцию «продолжай с текущего места», не повторяя
// уже закрытые стадии. Гейты при `stage done` перепроверяются сами.

import (
	"fmt"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/recipes"
)

// resumePrompt собирает инструкцию продолжения. Если есть нерешённый
// human-гейт — он в фокусе; иначе — первая незакрытая стадия.
func resumePrompt(m recipes.Meta, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Продолжи прогон сценария %s (run %s) с текущего прогресса.\n", m.Recipe, m.RunID)
	if reason != "" {
		fmt.Fprintf(&b, "Причина возобновления: %s.\n", reason)
	}
	b.WriteString("Не переделывай стадии, уже отмеченные done/skipped, и не повторяй analyze целиком.\n")

	r, recOK := loadRecipeOf(m)
	gates, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	pendingGate, pendingStage := "", ""
	for i := len(gates) - 1; i >= 0; i-- {
		gr := gates[i]
		if gr.Status == recipes.GatePending && !humanGateResolved(gates, gr.Gate) {
			pendingGate, pendingStage = gr.Gate, gr.Stage
			break
		}
	}
	if pendingGate != "" {
		fmt.Fprintf(&b, "\nHuman-гейт %s (стадия %s) ждёт владельца.\n", pendingGate, pendingStage)
		fmt.Fprintf(&b, "Если решение уже пришло — повтори `godpack run stage %s done %s`: гейт перепроверится и увидит вердикт.\n", m.RunID, pendingStage)
		fmt.Fprintf(&b, "Если решения ещё нет — не выдумывай его; при необходимости напомни кнопками: `godpack run ask %s %s`.\n", m.RunID, pendingGate)
	} else {
		prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
		states := recipes.StageStates(prog)
		next := ""
		if recOK {
			for _, st := range r.Stages {
				if states[st.Name] != "done" && states[st.Name] != "skipped" {
					next = st.Name
					break
				}
			}
		}
		if next != "" {
			fmt.Fprintf(&b, "\nПродолжай со стадии %s (она ещё не закрыта).\n", next)
		} else {
			b.WriteString("\nВсе стадии закрыты — проверь финал: `godpack run finish " + m.RunID + "`.\n")
		}
	}
	if recOK {
		b.WriteString("\n" + recipes.ProtocolPrompt(r, m.RunID))
	}
	return b.String()
}

// resumeRun поднимает/подталкивает сессию прогона. Живую сессию только
// инжектит (busy — не спавним дубль); мёртвую — пересоздаёт.
func resumeRun(m recipes.Meta, reason string) error {
	// Свежая meta: вызывающий мог держать снапшот до закрытия/парковки.
	if fresh, err := recipes.LoadMeta(m.Recipe, m.RunID); err == nil {
		m = fresh
	}
	if m.Status != recipes.RunStatusRunning {
		return fmt.Errorf("прогон %s уже %s — возобновлять нечего", m.RunID, m.Status)
	}
	cfg, err := loadConfig()
	if err != nil || cfg == nil {
		return fmt.Errorf("конфиг недоступен: %v", err)
	}
	sid := m.SID
	if sid == "" {
		if r, ok := loadRecipeOf(m); ok {
			sid = r.Run.Session
		}
	}
	if sid == "" {
		return fmt.Errorf("у прогона %s нет сессии для возобновления", m.RunID)
	}
	prompt := resumePrompt(m, reason)
	if tmuxSessionExists(sessionName(sid)) {
		if err := injectSession(sid, prompt); err != nil {
			return fmt.Errorf("сессия %s жива, но inject не удался: %w", sid, err)
		}
	} else {
		if _, err := automationRecipeSpawn(cfg, SpawnRequest{
			Session: sid, Prompt: prompt, Workdir: m.Project, Backend: m.Backend,
		}); err != nil {
			return fmt.Errorf("спавн сессии %s: %w", sid, err)
		}
	}
	updated, uerr := recipes.Unpark(m.Recipe, m.RunID, "resume: "+reason, time.Now())
	if uerr != nil {
		return uerr
	}
	emitRunPayloadPin(updated, map[string]any{
		"run": m.RunID, "recipe": m.Recipe, "kind": "resumed",
		"status": recipes.RunStatusRunning, "text": reason,
	})
	return nil
}

// runCtlResume — `godpack run resume <run|@last> [--reason T]`.
func runCtlResume(args []string) error {
	f := parseRunFlags(args, "recipe", "reason")
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	//: чужая сессия не снимает парковку/не будит прогон.
	if err := ensureRunOwner(m, f.bools["force"]); err != nil {
		return err
	}
	reason := f.values["reason"]
	if reason == "" {
		reason = "manual resume"
	}
	if err := resumeRun(m, reason); err != nil {
		return err
	}
	fmt.Printf("run %s resumed\n", m.RunID)
	return nil
}
