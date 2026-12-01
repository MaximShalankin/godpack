package main

// instance_budget.go — cost guard для automation-child.
// Usage уже пишется по сессиям; здесь проверяем лимит после
// каждого дозаписанного usage-батча. Срабатывание: stop child, trace,
// finish_state=failed, короткая карточка в parent. Worktree сохраняется
// для разбора (retention/GC — отдельный slice).

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	usagepkg "github.com/MaximShalankin/godpack/internal/usage"
)

var instanceBudgetStop = func(session string) error {
	return stopSessionImpl(session, eventlog.Source("automation"))
}

func checkInstanceBudget(cfg *Config, session string) {
	if cfg == nil || !strings.Contains(session, "--") {
		return
	}
	base, id, ok := splitChildSession(session)
	if !ok {
		return
	}
	svc := instances.NewService(paths.Home())
	in, found, err := svc.Get(base, id)
	if err != nil || !found || in == nil {
		return
	}
	if in.Automation == "" || in.MaxTokens == nil || *in.MaxTokens <= 0 {
		return
	}
	if in.FinishState != "" && in.FinishState != instances.FinishAwaiting {
		return
	}
	since := time.Now().Add(-24 * time.Hour)
	if t, perr := time.Parse(time.RFC3339, in.CreatedAt); perr == nil {
		since = t
	}
	items, err := usagepkg.AggregateBetween(usagepkg.Dir(), since, time.Now())
	if err != nil {
		logDebug("instance budget: aggregate: %v", err)
		return
	}
	var total int64
	for _, it := range items {
		if it.Project == session {
			total += it.Total()
		}
	}
	if total < *in.MaxTokens {
		return
	}

	msg := fmt.Sprintf("max_tokens exceeded: %d >= %d", total, *in.MaxTokens)
	tracePath, terr := writeInstanceTrace(*in, base, msg, true)
	if terr != nil {
		logDebug("instance budget: trace %s: %v", session, terr)
	}
	if err := instanceBudgetStop(session); err != nil {
		log.Printf("[automation] instance budget: stop %s: %v", session, err)
	}
	_ = svc.RecordFinishState(base, id, instances.FinishFailed, msg)
	card := fmt.Sprintf("🛑 %s: child %s остановлен по max_tokens\nerror: %s\nworktree: %s",
		in.Automation, session, msg, in.Path)
	if tracePath != "" {
		card += "\ntrace: " + tracePath
	}
	automationNotifyParent(cfg, base, card)
}
