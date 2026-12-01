package main

// pins_instance_finish.go slice 3: child turn_end приходит
// через in.agent.event, встроенный провод child-turn-end-finish вызывает
// out.instance.finish[instances], а провайдер применяет политику
// review|auto|discard из registry-записи automation-child.
//
// Ручные /instance (Automation == "") — no-op: провод матчит все turn_end
// и не должен ничего делать с обычными сессиями.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/recipes"
)

const instanceFinishTimeout = 5 * time.Minute

// Seams for tests: the real implementations are the instance lifecycle.
var (
	instanceFinishReview  = requestParentMergeReview
	instanceFinishAuto    = startAutoMerge
	instanceFinishDiscard = finishInstanceWithImport
)

func instanceFinishProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	session := pinString(payload["session"])
	if session == "" {
		session = c.Session
	}
	base, id, ok := splitChildSession(session)
	if !ok {
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"skipped": "not a child session", "session": session,
		}}, nil
	}
	svc := instances.NewService(paths.Home())
	in, found, err := svc.Get(base, id)
	if err != nil {
		return pins.ProviderResult{}, err
	}
	if !found || in.Automation == "" {
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"skipped": "not an automation child", "child": session,
		}}, nil
	}
	if in.Status != instances.StatusActive {
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"skipped": "not active", "state": in.Status,
		}}, nil
	}
	if in.FinishState != "" && in.FinishState != instances.FinishAwaiting {
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"skipped": "finish already started", "state": in.FinishState,
		}}, nil
	}

	force, _ := payload["force"].(bool)
	noQA, _ := payload["no_qa"].(bool)
	io := &instanceWorkerIO{cfg: cfg}
	childCtx := &ActionContext{Config: cfg, Session: session, Source: eventlog.Source("pin"), IO: io}
	parentCtx := &ActionContext{Config: cfg, Session: base, Source: eventlog.Source("pin"), IO: io}

	if failed, _ := payload["failed"].(bool); failed {
		errText := pinString(payload["error"])
		if errText == "" {
			errText = "child reported an error"
		}
		keep := true
		if in.KeepOnFailure != nil {
			keep = *in.KeepOnFailure
		}
		tracePath, traceErr := writeInstanceTrace(*in, base, errText, keep)
		if traceErr != nil {
			logDebug("instance trace %s: %v", session, traceErr)
		}
		if !keep {
			importSpec := strings.Join(in.Import, ",")
			if derr := instanceFinishDiscard(parentCtx, id, instances.ClaimDeleted, true, true, importSpec); derr != nil {
				_ = svc.RecordFinishState(base, id, instances.FinishFailed, derr.Error())
				return pins.ProviderResult{OK: false, Error: derr.Error()}, derr
			}
		}
		_ = svc.RecordFinishState(base, id, instances.FinishFailed, errText)
		card := fmt.Sprintf("❌ %s: child %s failed\nstage: run\nerror: %s\nkeep_worktree: %v",
			in.Automation, session, errText, keep)
		if tracePath != "" {
			card += "\ntrace: " + tracePath
		}
		automationNotifyParent(cfg, base, card)
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"ok": true, "action": "failed", "state": instances.FinishFailed,
			"child": session, "kept": keep, "trace": tracePath,
		}}, nil
	}

	//: у child'а есть живой прогон рецепта с незакрытым
	// human-гейтом — финиш (discard убил бы worktree) откладывается до
	// решения владельца: агент должен успеть отработать вердикты.
	if hold := childHumanGatePending(session); hold {
		_ = svc.RecordFinishState(base, id, instances.FinishAwaiting, "human gate pending")
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"ok": true, "action": "hold", "state": instances.FinishAwaiting,
			"child": session, "reason": "human gate pending",
		}}, nil
	}

	// slice 4b: same-task/reset keep the child idle between
	// runs; the final finish happens when max_age/max_reuse_runs is hit.
	if reuseDeferrable(*in) {
		head, _ := gitOutput(in.Path, "rev-parse", "--short", "HEAD")
		_ = svc.RecordReuseState(base, id, strings.TrimSpace(head), in.ReuseRuns, instances.FinishAwaiting)
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"ok": true, "action": "reuse", "state": instances.FinishAwaiting, "child": session,
		}}, nil
	}

	policy := in.FinishPolicy
	if policy == "" {
		policy = automation.InstanceMergeReview
	}
	switch policy {
	case automation.InstanceMergeDiscard:
		importSpec := strings.Join(in.Import, ",")
		if err := instanceFinishDiscard(parentCtx, id, instances.ClaimDeleted, force, noQA, importSpec); err != nil {
			_ = svc.RecordFinishState(base, id, instances.FinishFailed, err.Error())
			return pins.ProviderResult{OK: false, Error: err.Error()}, err
		}
		_ = svc.RecordFinishState(base, id, instances.FinishDone, "")
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"ok": true, "action": "discard", "state": instances.FinishDone, "child": session,
		}}, nil
	case automation.InstanceMergeAuto:
		if err := instanceFinishAuto(childCtx, force, noQA); err != nil {
			_ = svc.RecordFinishState(base, id, instances.FinishFailed, err.Error())
			return pins.ProviderResult{OK: false, Error: err.Error()}, err
		}
		_ = svc.RecordFinishState(base, id, instances.FinishMerging, "")
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"ok": true, "action": "auto", "state": instances.FinishMerging, "child": session,
		}}, nil
	default: // review
		if err := instanceFinishReview(childCtx, false); err != nil {
			_ = svc.RecordFinishState(base, id, instances.FinishFailed, err.Error())
			return pins.ProviderResult{OK: false, Error: err.Error()}, err
		}
		_ = svc.RecordFinishState(base, id, instances.FinishReviewRequested, "")
		return pins.ProviderResult{OK: true, Detail: map[string]any{
			"ok": true, "action": "review", "state": instances.FinishReviewRequested, "child": session,
		}}, nil
	}
}

// instanceTrace — минимальный trace упавшего automation-child
// : карточка в parent + файл в ~/.godpack-logs/instances.
type instanceTrace struct {
	Child        string   `json:"child"`
	Automation   string   `json:"automation,omitempty"`
	Parent       string   `json:"parent,omitempty"`
	Stage        string   `json:"stage"`
	Error        string   `json:"error"`
	Time         string   `json:"time"`
	FinishPolicy string   `json:"finish_policy,omitempty"`
	Import       []string `json:"import,omitempty"`
	KeepWorktree bool     `json:"keep_worktree"`
	Worktree     string   `json:"worktree,omitempty"`
	Branch       string   `json:"branch,omitempty"`
}

func writeInstanceTrace(in instances.Instance, base, errText string, keep bool) (string, error) {
	child := in.Child
	if child == "" {
		child = base + "--" + in.ID
	}
	trace := instanceTrace{
		Child: child, Automation: in.Automation, Parent: base,
		Stage: "run", Error: errText, Time: time.Now().UTC().Format(time.RFC3339),
		FinishPolicy: in.FinishPolicy, Import: append([]string(nil), in.Import...),
		KeepWorktree: keep, Worktree: in.Path, Branch: in.Branch,
	}
	path := paths.LogsJoin("instances", child, "trace.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(trace, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// splitChildSession splits "project--i001" into project and id. Only one
// "--" separator is meaningful; project names with "--" are rejected by
// instance creation.
func splitChildSession(session string) (base, id string, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(session), "--", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// childHumanGatePending — есть ли у сессии child'а живой прогон рецепта
// с незакрытым human-гейтом (pending без полной резолюции).
func childHumanGatePending(session string) bool {
	if session == "" {
		return false
	}
	runs, err := recipes.ListRuns("")
	if err != nil {
		return false
	}
	for _, m := range runs {
		if m.SID != session || m.Status != recipes.RunStatusRunning {
			continue
		}
		results, err := recipes.ReadGateResults(m.Recipe, m.RunID)
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		for _, gr := range results {
			if gr.Status != recipes.GatePending || seen[gr.Gate] {
				continue
			}
			seen[gr.Gate] = true
			hs := recipes.HumanGate(results, gr.Gate)
			if hs.HasPending && hs.PlainRes == "" {
				if len(hs.Items) == 0 || len(hs.Verdicts) < len(hs.Items) {
					return true
				}
			}
		}
	}
	return false
}
