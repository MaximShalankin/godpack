package hooks

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestInstanceSpawnMarkerQueuesRequest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TGTMUX_HOME", home)
	t.Setenv("GODPACK_HOME", home) // D1: paths.Home() читает GODPACK_HOME первым

	repo := filepath.Join(t.TempDir(), "mother")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	root, err := instanceGitRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	markerDir := filepath.Join(root, ".godpack")
	if err := os.MkdirAll(markerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(markerDir, "spawn.request.json")
	if err := os.WriteFile(marker, []byte(`{"reason":"parallel deck","ref":"HEAD","zones":{"write":["projects/073"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{
		Sessions: map[string]*tconfig.SessionInfo{
			"mother": {Path: root, TopicID: 1},
		},
	}
	hd := &HookData{
		Cwd:           root,
		HookEventName: "PostToolUse",
		ToolName:      "Write",
		ToolInput:     HookToolInput{Raw: map[string]interface{}{"file_path": marker}},
	}
	if !handleInstanceSpawnMarker(cfg, hd) {
		t.Fatal("marker not handled")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker must be removed, err=%v", err)
	}
	st, err := instances.NewService(paths.Home()).List("mother")
	if err != nil {
		t.Fatal(err)
	}
	if st.Next != 2 || len(st.Instances) != 1 {
		t.Fatalf("state = %+v", st)
	}
	in := st.Instances["i001"]
	if in == nil || in.Status != instances.StatusRequested || in.ParentSession != "mother" || in.Reason != "parallel deck" {
		t.Fatalf("instance = %+v", in)
	}
	if len(in.Zones.Write) != 1 || in.Zones.Write[0] != "projects/073" {
		t.Fatalf("zones = %+v", in.Zones)
	}
	pending, err := instances.NewService(paths.Home()).Pending(10 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Project != "mother" {
		t.Fatalf("pending = %+v", pending)
	}
}

func TestInstanceSpawnMarkerOpenModeNoZones(t *testing.T) {
	t.Setenv("TGTMUX_HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", t.TempDir())
	repo := filepath.Join(t.TempDir(), "mother")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	root, _ := instanceGitRoot(repo)
	markerDir := filepath.Join(root, ".tgtmux")
	_ = os.MkdirAll(markerDir, 0o755)
	marker := filepath.Join(markerDir, "spawn.request.json")
	_ = os.WriteFile(marker, []byte(`{"reason":"open spawn","ref":"HEAD"}`), 0o644)
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{"mother": {Path: root}}} // open default
	hd := &HookData{
		Cwd:           root,
		HookEventName: "PostToolUse",
		ToolName:      "Write",
		ToolInput:     HookToolInput{Raw: map[string]interface{}{"file_path": marker}},
	}
	if !handleInstanceSpawnMarker(cfg, hd) {
		t.Fatal("marker not handled")
	}
	st, err := instances.NewService(paths.Home()).List("mother")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Instances) != 1 || st.Instances["i001"] == nil {
		t.Fatalf("state = %+v", st)
	}
	if got := st.Instances["i001"].Zones.Write; len(got) != 0 {
		t.Fatalf("open spawn zones = %+v", got)
	}
}

func TestInstanceSpawnMarkerGuardedRequiresZones(t *testing.T) {
	t.Setenv("TGTMUX_HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", t.TempDir())
	repo := filepath.Join(t.TempDir(), "mother")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	root, _ := instanceGitRoot(repo)
	markerDir := filepath.Join(root, ".tgtmux")
	_ = os.MkdirAll(markerDir, 0o755)
	marker := filepath.Join(markerDir, "spawn.request.json")
	_ = os.WriteFile(marker, []byte(`{"reason":"guarded spawn","ref":"HEAD"}`), 0o644)
	cfg := &tconfig.Config{
		Sessions: map[string]*tconfig.SessionInfo{"mother": {Path: root}},
		Instance: tconfig.InstanceConfig{Mode: "guarded"},
	}
	hd := &HookData{Cwd: root, ToolName: "Write", ToolInput: HookToolInput{Raw: map[string]interface{}{"file_path": marker}}}
	if !handleInstanceSpawnMarker(cfg, hd) {
		t.Fatal("invalid marker must be handled/rejected")
	}
	st, _ := instances.NewService(paths.Home()).List("mother")
	if len(st.Instances) != 0 {
		t.Fatalf("guarded spawn without zones must not queue: %+v", st.Instances)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("rejected marker must stay: %v", err)
	}
}

func TestInstanceSpawnMarkerRequiresReason(t *testing.T) {
	t.Setenv("TGTMUX_HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", t.TempDir())
	repo := filepath.Join(t.TempDir(), "mother")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	root, _ := instanceGitRoot(repo)
	markerDir := filepath.Join(root, ".tgtmux")
	_ = os.MkdirAll(markerDir, 0o755)
	marker := filepath.Join(markerDir, "spawn.request.json")
	_ = os.WriteFile(marker, []byte(`{"ref":"HEAD"}`), 0o644)
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{"mother": {Path: root}}}
	hd := &HookData{Cwd: root, ToolName: "Write", ToolInput: HookToolInput{Raw: map[string]interface{}{"file_path": marker}}}
	if !handleInstanceSpawnMarker(cfg, hd) {
		t.Fatal("invalid marker must be handled/rejected")
	}
	st, _ := instances.NewService(paths.Home()).List("mother")
	if len(st.Instances) != 0 {
		t.Fatalf("nothing must be queued: %+v", st.Instances)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("invalid marker must stay for the agent: %v", err)
	}
}

func TestInstanceSessionLines(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"project":"p","instance":"i001","session":"p--i001","branch":"inst/i001","cwd":"` + dir + `","parent_session":"p","task":"do the thing"}`
	if err := os.WriteFile(filepath.Join(dir, ".tgtmux-instance.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(instanceSessionLines(dir), "\n")
	for _, want := range []string{"Sub-harness", "p--i001", "parent p", "task: do the thing", "не создавай"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in:\n%s", want, joined)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "uv.lock"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(instanceSessionLines(dir), "\n")
	if !strings.Contains(joined, ".venv отсутствует") {
		t.Fatalf("missing env warning:\n%s", joined)
	}

	if err := os.WriteFile(filepath.Join(dir, ".tgtmux-instance.json"), []byte(`{"project":"p","instance":"i002","session":"p--i002"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(instanceSessionLines(dir), "\n")
	if !strings.Contains(joined, "НЕ ЗАДАНА") {
		t.Fatalf("missing task warning:\n%s", joined)
	}
}

func TestInstanceClaimsLines(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	store := instances.NewClaimStore(repo)
	if err := store.Create(instances.Claim{
		ContractVersion: instances.ContractVersion,
		Instance:        "p--i001",
		Project:         "p",
		Zones:           instances.Zones{Write: []string{"projects/073"}, Read: []string{"src"}},
		Exclusive:       true,
		Status:          instances.ClaimActive,
	}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(instanceClaimsLines(repo), "\n")
	for _, want := range []string{"Instance claims", "p--i001", "projects/073", "src"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in:\n%s", want, joined)
		}
	}
}

func TestInstanceSpawnMarkerIgnoresOtherFiles(t *testing.T) {
	cfg := &tconfig.Config{}
	hd := &HookData{
		Cwd:      "/tmp",
		ToolName: "Write",
		ToolInput: HookToolInput{Raw: map[string]interface{}{
			"file_path": "/tmp/other.json",
		}},
	}
	if handleInstanceSpawnMarker(cfg, hd) {
		t.Fatal("non-marker must not be handled")
	}
}
