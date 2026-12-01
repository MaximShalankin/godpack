package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestRetentionExpired(t *testing.T) {
	now := time.Now().UTC()
	seven := 7
	zero := 0
	one := 1
	old := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339)
	fresh := now.Add(-1 * time.Hour).Format(time.RFC3339)
	cases := []struct {
		name string
		in   instances.Instance
		want bool
	}{
		{"default 7d fresh", instances.Instance{CreatedAt: fresh}, false},
		{"default 7d old", instances.Instance{CreatedAt: old}, false},
		{"zero retention", instances.Instance{CreatedAt: fresh, RetentionDays: &zero}, true},
		{"one day expired", instances.Instance{CreatedAt: old, RetentionDays: &one}, true},
		{"seven days fresh", instances.Instance{CreatedAt: fresh, RetentionDays: &seven}, false},
	}
	for _, c := range cases {
		if got := retentionExpired(&c.in, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestGCInstanceRemovesExpired(t *testing.T) {
	isolateHome(t)
	svc := instances.NewService(paths.Home())
	seven := 7
	if err := svc.RecordCreated("proj", instances.Instance{
		ID: "i001", Child: "proj--i001", Status: instances.StatusActive,
		Automation: "nightly", FinishState: instances.FinishFailed,
		CreatedAt:     time.Now().Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339),
		RetentionDays: &seven, Path: "/tmp/instances/proj--i001", ParentPath: "/tmp",
	}); err != nil {
		t.Fatal(err)
	}
	in, _, _ := svc.Get("proj", "i001")

	oldStop, oldForget, oldRemove := instanceGCStopSession, instanceGCForgetSession, instanceGCRemoveWorktree
	var stopped, forgot, removed bool
	instanceGCStopSession = func(string) { stopped = true }
	instanceGCForgetSession = func(string) { forgot = true }
	instanceGCRemoveWorktree = func(_, _ string) error { removed = true; return nil }
	t.Cleanup(func() {
		instanceGCStopSession, instanceGCForgetSession, instanceGCRemoveWorktree = oldStop, oldForget, oldRemove
	})

	gcInstance(svc, "proj", in, time.Now())
	if !stopped || !forgot || !removed {
		t.Fatalf("gc steps: stop=%v forget=%v remove=%v", stopped, forgot, removed)
	}
	got, _, _ := svc.Get("proj", "i001")
	if got.Status != instances.StatusDeleted {
		t.Errorf("status = %q, want deleted", got.Status)
	}
}

func TestRemoveInstanceWorktreeRefusesMainPath(t *testing.T) {
	if err := removeInstanceWorktree("/tmp", "/tmp/main-repo"); err == nil {
		t.Fatal("must refuse a non-instance path")
	}
}

func TestGCInstanceTraces(t *testing.T) {
	isolateHome(t)
	root := paths.LogsJoin("instances")
	oldDir := filepath.Join(root, "old--i001")
	newDir := filepath.Join(root, "new--i002")
	for _, dir := range []string{oldDir, newDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "trace.json"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-100 * 24 * time.Hour)
	if err := os.Chtimes(oldDir, old, old); err != nil {
		t.Fatal(err)
	}
	gcInstanceTraces(time.Now())
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("old trace dir must be removed, err=%v", err)
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Errorf("new trace dir must stay: %v", err)
	}
}
