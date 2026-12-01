package main

// instance_gc.go — retention/GC для automation-child (slice 4c/6e).
// Упавший child с keep_on_failure=true живёт retention_days (дефолт 7),
// затем worktree/session/claim удаляются; trace остаётся дольше
// (instanceTraceRetention). Успешные finish/discard удаляют worktree сразу
// штатным lifecycle.

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	defaultInstanceRetentionDays = 7
	instanceTraceRetention       = 90 * 24 * time.Hour
	instanceGCInterval           = 10 * time.Minute
)

var (
	instanceGCStopSession = func(child string) {
		tm := sessionName(child)
		if tmuxSessionExists(tm) {
			if err := killTmuxSessionAndWait(tm, 10*time.Second); err != nil {
				log.Printf("[automation] gc: stop %s: %v", child, err)
			}
		}
	}
	instanceGCForgetSession = func(child string) {
		if err := withConfigUpdate(func(c *Config) error {
			delete(c.Sessions, child)
			return nil
		}); err != nil {
			log.Printf("[automation] gc: forget session %s: %v", child, err)
			return
		}
		requestLiveConfigReload()
	}
	instanceGCRemoveWorktree = removeInstanceWorktree
)

func instanceGCLoop() {
	time.Sleep(2 * time.Second)
	gcAutomationInstances(time.Now())
	ticker := time.NewTicker(instanceGCInterval)
	defer ticker.Stop()
	for now := range ticker.C {
		gcAutomationInstances(now)
	}
}

func gcAutomationInstances(now time.Time) {
	svc := instances.NewService(paths.Home())
	projects, err := instances.NewStore(paths.Home()).Projects()
	if err != nil {
		log.Printf("[automation] gc: projects: %v", err)
		return
	}
	for _, project := range projects {
		st, err := svc.List(project)
		if err != nil {
			continue
		}
		for _, in := range st.Instances {
			if in == nil || in.Automation == "" || in.FinishState != instances.FinishFailed {
				continue
			}
			if !retentionExpired(in, now) {
				continue
			}
			gcInstance(svc, project, in, now)
		}
	}
	gcInstanceTraces(now)
}

func retentionExpired(in *instances.Instance, now time.Time) bool {
	days := defaultInstanceRetentionDays
	if in.RetentionDays != nil {
		days = *in.RetentionDays
	}
	if days <= 0 {
		return true
	}
	created, err := time.Parse(time.RFC3339, in.CreatedAt)
	if err != nil {
		return false
	}
	return now.Sub(created) >= time.Duration(days)*24*time.Hour
}

func gcInstance(svc *instances.Service, project string, in *instances.Instance, now time.Time) {
	if in.Child == "" {
		return
	}
	instanceGCStopSession(in.Child)
	instanceGCForgetSession(in.Child)
	if in.Path != "" {
		if err := instanceGCRemoveWorktree(in.ParentPath, in.Path); err != nil {
			log.Printf("[automation] gc: remove %s: %v", in.Path, err)
		}
	}
	root := strings.TrimSpace(in.ParentPath)
	if root != "" {
		if top, err := gitOutput(root, "rev-parse", "--show-toplevel"); err == nil {
			_ = instances.NewClaimStore(strings.TrimSpace(top)).SetStatus(in.Child, instances.ClaimDeleted)
		}
	}
	if err := svc.RecordDeleted(project, in.ID); err != nil {
		log.Printf("[automation] gc: record %s/%s: %v", project, in.ID, err)
	}
	log.Printf("[automation] gc: removed failed child %s (age=%s, retention=%v)",
		in.Child, now.Sub(mustParseTime(in.CreatedAt)).Round(time.Minute), in.RetentionDays)
}

func mustParseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func removeInstanceWorktree(parentPath, worktree string) error {
	clean := filepath.Clean(worktree)
	if !strings.Contains(clean, string(filepath.Separator)+"instances"+string(filepath.Separator)) {
		return &gcPathError{path: worktree}
	}
	if _, err := os.Stat(clean); os.IsNotExist(err) {
		return nil
	}
	if parentPath != "" {
		if _, err := gitOutput(parentPath, "worktree", "remove", "--force", clean); err == nil {
			return nil
		}
	}
	// Not a registered worktree anymore (or parent path is stale): remove
	// the directory, still restricted to the instances root.
	return os.RemoveAll(clean)
}

type gcPathError struct{ path string }

func (e *gcPathError) Error() string {
	return "refuse to remove non-instance path " + e.path
}

func gcInstanceTraces(now time.Time) {
	root := paths.LogsJoin("instances")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > instanceTraceRetention {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}
