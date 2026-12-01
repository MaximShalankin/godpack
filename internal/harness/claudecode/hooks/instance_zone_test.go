package hooks

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
)

func setupZoneRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	for _, p := range []string{"projects/073/context.md", "projects/074/context.md", "src/harness.txt"} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func mkClaim(t *testing.T, repo, instance, zone, status string) {
	t.Helper()
	store := instances.NewClaimStore(repo)
	if err := store.Create(instances.Claim{
		ContractVersion: instances.ContractVersion,
		Instance:        instance,
		Project:         "repo",
		Worktree:        repo,
		Zones:           instances.Zones{Write: []string{zone}, Read: []string{"src"}},
		Exclusive:       true,
		Status:          status,
	}); err != nil {
		t.Fatal(err)
	}
}

func writeEvent(repo, file string) *HookData {
	return &HookData{
		Cwd:           repo,
		HookEventName: "PreToolUse",
		ToolName:      "Write",
		ToolInput:     HookToolInput{Raw: map[string]interface{}{"file_path": file}},
	}
}

func TestInstanceZoneVerdict(t *testing.T) {
	repo := setupZoneRepo(t)
	guarded := &tconfig.Config{Instance: tconfig.InstanceConfig{Mode: "guarded"}}
	mkClaim(t, repo, "repo--i001", "projects/073", instances.ClaimActive)
	mkClaim(t, repo, "repo--i002", "projects/074", instances.ClaimActive)

	if ok, msg := instanceZoneVerdict(guarded, writeEvent(repo, filepath.Join(repo, "projects/073/x.md")), "repo--i001"); !ok {
		t.Fatalf("own zone must pass: %s", msg)
	}
	if ok, msg := instanceZoneVerdict(guarded, writeEvent(repo, filepath.Join(repo, "src/harness.txt")), "repo--i001"); ok {
		t.Fatalf("harness write must be denied: %s", msg)
	}
	if ok, msg := instanceZoneVerdict(guarded, writeEvent(repo, filepath.Join(repo, "projects/074/other.md")), "repo--i001"); ok {
		t.Fatalf("other claim zone must be denied: %s", msg)
	}
	if ok, _ := instanceZoneVerdict(guarded, writeEvent(repo, "/tmp/outside.txt"), "repo--i001"); !ok {
		t.Fatal("outside worktree must pass")
	}
	if ok, _ := instanceZoneVerdict(guarded, writeEvent(repo, filepath.Join(repo, "src/harness.txt")), "repo"); !ok {
		t.Fatal("mother must pass")
	}
	open := &tconfig.Config{} // default open
	if ok, msg := instanceZoneVerdict(open, writeEvent(repo, filepath.Join(repo, "src/harness.txt")), "repo--i001"); !ok {
		t.Fatalf("open mode must allow harness write: %s", msg)
	}
}

func TestInstanceZoneVerdictRetired(t *testing.T) {
	repo := setupZoneRepo(t)
	guarded := &tconfig.Config{Instance: tconfig.InstanceConfig{Mode: "guarded"}}
	mkClaim(t, repo, "repo--i001", "projects/073", instances.ClaimDeleted)
	if ok, msg := instanceZoneVerdict(guarded, writeEvent(repo, filepath.Join(repo, "projects/073/x.md")), "repo--i001"); ok {
		t.Fatalf("retired instance must be denied: %s", msg)
	}
}
