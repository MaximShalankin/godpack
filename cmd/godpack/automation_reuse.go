package main

// automation_reuse.go slice 4b: same-task/reset reuse.
//
// For same-task/reset the finish wire does NOT finish a normal turn_end;
// the child stays idle (finish_state=awaiting) and the next automation run
// sends its prompt into the same worktree. Final finish happens when
// max_age_hours/max_reuse_runs is exceeded, the task hash changes, or the
// worktree is dirty/diverged. new/kill keep the old behaviour (finish after
// each run).

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

var (
	automationReuseReview  = requestParentMergeReview
	automationReuseAuto    = startAutoMerge
	automationReuseDiscard = finishInstanceWithImport
	automationReuseDeliver = deliverUserText
)

func automationBackend(cfg *Config, parent string, a Automation) string {
	if a.Action.Backend != "" {
		return a.Action.Backend
	}
	if cfg != nil {
		if info := cfg.Sessions[parent]; info != nil && info.Backend != "" {
			return info.Backend
		}
		return cfg.DefaultBackend
	}
	return ""
}

func automationTaskHash(name, prompt, ref, backend string) string {
	sum := sha256.Sum256([]byte(name + "\x00" + prompt + "\x00" + ref + "\x00" + backend))
	return hex.EncodeToString(sum[:])
}

// automationWaitingChild reports a child waiting for parent review/merge;
// a new run must not create a second child.
func automationWaitingChild(cfg *Config, parent, automationName string) bool {
	in := automationLatestChild(cfg, parent, automationName)
	if in == nil {
		return false
	}
	return in.FinishState == instances.FinishReviewRequested || in.FinishState == instances.FinishMerging
}

// automationReuseChild returns handled=true when the run was consumed by an
// existing child (reused or finished+skipped). handled=false means the caller
// should create a new child.
func automationReuseChild(cfg *Config, a Automation, parent, taskHash string) (bool, error) {
	policy := automation.EffectiveInstanceReuse(&a.Action)
	if policy == automation.InstanceReuseNew {
		return false, nil
	}
	in := automationLatestChild(cfg, parent, a.Name)
	if in == nil {
		return false, nil
	}
	base := strings.TrimSuffix(in.Child, "--"+in.ID)
	if base == "" {
		base = in.Child
	}
	if in.Status != instances.StatusActive {
		return false, nil
	}

	if policy == automation.InstanceReuseKill {
		if err := automationFinishChild(cfg, in, base, true); err != nil {
			return false, err
		}
		return false, nil // existing child removed; create a fresh one
	}

	if !reuseWithinLimits(*in, time.Now()) {
		return true, automationFinishChild(cfg, in, base, false)
	}
	if !tmuxSessionExists(sessionName(in.Child)) {
		// Stale active record: do not force-remove the path blindly — it may
		// be the mother repo if the registry is inconsistent. Mark failed and
		// let the caller create a fresh child.
		svc := instances.NewService(paths.Home())
		_ = svc.RecordFinishState(base, in.ID, instances.FinishFailed, "tmux session missing")
		return false, nil
	}
	if isClaudeBusy(in.Child) || paneHasDraft(sessionName(in.Child)) {
		return true, nil // running guard; skip this run
	}

	if policy == automation.InstanceReuseSameTask {
		if in.TaskHash != "" && in.TaskHash != taskHash {
			return true, automationFinishChild(cfg, in, base, false)
		}
		status, err := gitOutput(in.Path, "status", "--porcelain")
		if err != nil || strings.TrimSpace(status) != "" {
			return true, automationFinishChild(cfg, in, base, false)
		}
		head, err := gitOutput(in.Path, "rev-parse", "--short", "HEAD")
		if err != nil {
			return true, automationFinishChild(cfg, in, base, false)
		}
		if in.LastHead != "" && strings.TrimSpace(head) != in.LastHead {
			return true, automationFinishChild(cfg, in, base, false)
		}
		return true, automationReuseSend(cfg, in, base, a.Action.Prompt)
	}

	// reset: reuse the worktree after resetting it to the base commit.
	head, _ := gitOutput(in.Path, "rev-parse", "--short", "HEAD")
	dirty, _ := gitOutput(in.Path, "status", "--porcelain")
	if strings.TrimSpace(head) != in.BaseCommit || strings.TrimSpace(dirty) != "" {
		if !automation.EffectiveInstanceResetForce(&a.Action) {
			log.Printf("[automation] %q: reuse reset needs reset_force (head=%s base=%s dirty=%q) — skipping",
				a.Name, strings.TrimSpace(head), in.BaseCommit, strings.TrimSpace(dirty))
			return true, nil
		}
		if strings.TrimSpace(head) != "" {
			backup := fmt.Sprintf("refs/godpack/reuse-backup/%s/%d", in.Child, time.Now().Unix())
			if _, err := gitOutput(in.Path, "update-ref", backup, strings.TrimSpace(head)); err != nil {
				return false, fmt.Errorf("reset backup-ref: %w", err)
			}
		}
		if _, err := gitOutput(in.Path, "reset", "--hard", in.BaseCommit); err != nil {
			return false, fmt.Errorf("reset --hard: %w", err)
		}
		if _, err := gitOutput(in.Path, "clean", "-fd"); err != nil {
			return false, fmt.Errorf("clean -fd: %w", err)
		}
	}
	return true, automationReuseSend(cfg, in, base, a.Action.Prompt)
}

func reuseWithinLimits(in instances.Instance, now time.Time) bool {
	if in.MaxReuseRuns > 0 && in.ReuseRuns >= in.MaxReuseRuns {
		return false
	}
	if in.MaxAgeHours > 0 {
		created, err := time.Parse(time.RFC3339, in.CreatedAt)
		if err == nil && now.Sub(created) > time.Duration(in.MaxAgeHours)*time.Hour {
			return false
		}
	}
	return true
}

// reuseDeferrable is used by the finish wire: keep the child idle for the
// next run instead of finishing it now.
func reuseDeferrable(in instances.Instance) bool {
	if in.Automation == "" {
		return false
	}
	if in.ReusePolicy != automation.InstanceReuseSameTask && in.ReusePolicy != automation.InstanceReuseReset {
		return false
	}
	if in.FinishState != "" && in.FinishState != instances.FinishAwaiting {
		return false
	}
	return reuseWithinLimits(in, time.Now())
}

func automationReuseSend(cfg *Config, in *instances.Instance, base, prompt string) error {
	if _, err := automationReuseDeliver(cfg, in.Child, prompt, eventlog.Source("automation"), nil); err != nil {
		return fmt.Errorf("reuse send: %w", err)
	}
	svc := instances.NewService(paths.Home())
	if err := svc.RecordReuseState(base, in.ID, in.LastHead, in.ReuseRuns+1, instances.FinishAwaiting); err != nil {
		log.Printf("[automation] reuse state %s: %v", in.Child, err)
	}
	log.Printf("[automation] reused child %s (%d/%d)", in.Child, in.ReuseRuns+1, in.MaxReuseRuns)
	return nil
}

// automationFinishChild applies the configured finish policy to an existing
// child. force is used for kill/stale cleanup (discard).
func automationFinishChild(cfg *Config, in *instances.Instance, base string, force bool) error {
	io := &instanceWorkerIO{cfg: cfg}
	childCtx := &ActionContext{Config: cfg, Session: in.Child, Source: eventlog.Source("automation"), IO: io}
	parentCtx := &ActionContext{Config: cfg, Session: base, Source: eventlog.Source("automation"), IO: io}
	svc := instances.NewService(paths.Home())
	importSpec := strings.Join(in.Import, ",")

	if force {
		// Safety: never let a stale/incorrect registry entry turn into
		// `git worktree remove` of the mother repository itself.
		clean := filepath.Clean(in.Path)
		if !strings.Contains(clean, string(filepath.Separator)+"instances"+string(filepath.Separator)) {
			return fmt.Errorf("refuse to force-remove non-instance path %q", in.Path)
		}
		return automationReuseDiscard(parentCtx, in.ID, instances.ClaimDeleted, true, true, importSpec)
	}
	switch in.FinishPolicy {
	case automation.InstanceMergeAuto:
		if err := automationReuseAuto(childCtx, false, false); err != nil {
			return err
		}
		return svc.RecordFinishState(base, in.ID, instances.FinishMerging, "")
	case automation.InstanceMergeDiscard:
		if err := automationReuseDiscard(parentCtx, in.ID, instances.ClaimDeleted, true, true, importSpec); err != nil {
			return err
		}
		return svc.RecordFinishState(base, in.ID, instances.FinishDone, "")
	default:
		if err := automationReuseReview(childCtx, false); err != nil {
			return err
		}
		return svc.RecordFinishState(base, in.ID, instances.FinishReviewRequested, "")
	}
}

// automationLatestChild returns the newest active child of this automation.
func automationLatestChild(cfg *Config, parent, automationName string) *instances.Instance {
	if cfg == nil || cfg.Sessions[parent] == nil {
		return nil
	}
	root, err := gitOutput(cfg.Sessions[parent].Path, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil
	}
	base := filepath.Base(strings.TrimSpace(root))
	st, err := instances.NewService(paths.Home()).List(base)
	if err != nil {
		return nil
	}
	var latest *instances.Instance
	for _, in := range st.Instances {
		if in == nil || in.Automation != automationName || in.Status != instances.StatusActive || in.Child == "" {
			continue
		}
		if latest == nil || in.CreatedAt > latest.CreatedAt {
			latest = in
		}
	}
	return latest
}
