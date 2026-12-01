package main

// instance_harness_test.go п4: явные harness/backend для
// instance-детей (фолбэк на parent, явные значения, честные ошибки).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/harness/generic"
	"github.com/MaximShalankin/godpack/internal/instances"
)

// stubInstanceSeams подменяет внешние эффекты создания инстанса и возвращает
// буфер отправленных в панель текстов.
func stubInstanceSeams(t *testing.T, cfg *Config) *[]string {
	t.Helper()
	oldTopic, oldStart, oldAlive, oldScaffold := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold
	oldSend, oldWait := instanceSendText, instanceWaitGenericReady
	t.Cleanup(func() {
		instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold = oldTopic, oldStart, oldAlive, oldScaffold
		instanceSendText, instanceWaitGenericReady = oldSend, oldWait
	})
	sent := &[]string{}
	instanceSendText = func(_, text string) error {
		*sent = append(*sent, text)
		return nil
	}
	instanceCreateTopic = func(_ *Config, _ string) (int64, error) { return 777, nil }
	instanceStartTmux = func(string, string, string, bool) error { return nil }
	instanceTmuxAlive = func(string) bool { return true }
	instanceScaffold = func(string) {}
	instanceWaitGenericReady = func(string, generic.Profile) error { return nil }
	return sent
}

// instanceRepoFixture — минимальный git-репозиторий проекта для worktree.
func instanceRepoFixture(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")
	return repo
}

// Фолбэк: пустые opts → ребёнок наследует parent.Backend/Harness
// (легаси-поведение сохранено).
func TestInstanceChildHarnessBackendFallback(t *testing.T) {
	isolateHome(t)
	repo := instanceRepoFixture(t)
	cfg := &Config{
		GroupID: 1,
		Sessions: map[string]*SessionInfo{
			"repo": {Path: repo, TopicID: 1, Backend: "ds"},
		},
	}
	stubInstanceSeams(t, cfg)
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}

	if _, err := createInstanceWithOptions(ctx, "fb", "HEAD", "task", instances.Zones{}, instanceCreateOptions{CreateTopic: true}); err != nil {
		t.Fatalf("createInstanceWithOptions: %v", err)
	}
	info := cfg.Sessions["repo--fb"]
	if info == nil {
		t.Fatal("child not registered")
	}
	if info.Backend != "ds" {
		t.Errorf("fallback backend = %q, want ds (parent)", info.Backend)
	}
	if sessionHarness(info) != "claudecode" {
		t.Errorf("fallback harness = %q, want claudecode (parent)", info.Harness)
	}
	// Bootstrap без generic-пометки.
	if len(cfg.Sessions) == 0 || !bootstrapSent(t, cfg, "repo--fb") {
		t.Fatal("bootstrap not sent")
	}
}

// Явные значения: backend и harness ребёнка из opts (автоматизация
// action.backend/action.harness), manifest и панель знают их.
func TestInstanceChildExplicitGenericBackend(t *testing.T) {
	isolateHome(t)
	repo := instanceRepoFixture(t)
	cfg := &Config{
		GroupID: 1,
		Sessions: map[string]*SessionInfo{
			"repo": {Path: repo, TopicID: 1, Backend: "ds"},
		},
		// Профиль generic обязан существовать: валидируется до побочных
		// эффектов (создания worktree).
		Harness: config.HarnessConfig{Generic: config.GenericHarnessConfig{
			Bin: "/bin/sh", Args: []string{"-c", "sleep 60"}, ReadyRegex: ".",
		}},
	}
	sent := stubInstanceSeams(t, cfg)
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}

	if _, err := createInstanceWithOptions(ctx, "gx", "HEAD", "task", instances.Zones{}, instanceCreateOptions{
		CreateTopic: true, Backend: "gpu", Harness: "generic",
	}); err != nil {
		t.Fatalf("createInstanceWithOptions: %v", err)
	}
	info := cfg.Sessions["repo--gx"]
	if info == nil {
		t.Fatal("child not registered")
	}
	if info.Backend != "gpu" {
		t.Errorf("explicit backend = %q, want gpu", info.Backend)
	}
	if info.Harness != "generic" {
		t.Errorf("explicit harness = %q, want generic", info.Harness)
	}
	// Bootstrap: generic-ребёнок помечен T0/T1 + /screen.
	joined := strings.Join(*sent, "\n")
	if !strings.Contains(joined, "/screen") || !strings.Contains(joined, "T0/T1") {
		t.Errorf("generic bootstrap must carry /screen + T0/T1 note:\n%.400s", joined)
	}
	// Manifest знает ручки ребёнка.
	manifest, err := os.ReadFile(filepath.Join(info.Path, ".godpack-instance.json"))
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	for _, want := range []string{`"backend": "gpu"`, `"harness": "generic"`} {
		if !strings.Contains(string(manifest), want) {
			t.Errorf("manifest missing %s:\n%s", want, manifest)
		}
	}
}

// Недопустимый harness и пока не поддерживаемый opencode — честные ошибки
// ДО создания worktree.
func TestInstanceChildHarnessRejected(t *testing.T) {
	isolateHome(t)
	repo := instanceRepoFixture(t)
	cfg := &Config{
		GroupID:  1,
		Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}},
	}
	stubInstanceSeams(t, cfg)
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}

	for _, tc := range []struct {
		harness, wantErr string
	}{
		{"vim", "Недопустимый harness"},
		{"opencode", "opencode"},
	} {
		_, err := createInstanceWithOptions(ctx, "bad"+tc.harness, "HEAD", "task", instances.Zones{}, instanceCreateOptions{
			CreateTopic: true, Harness: tc.harness,
		})
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("harness=%q: err = %v, want %q", tc.harness, err, tc.wantErr)
		}
		if _, statErr := os.Stat(filepath.Join(filepath.Dir(repo), "instances")); !os.IsNotExist(statErr) {
			t.Errorf("harness=%q: worktrees must not be created on rejection (err=%v)", tc.harness, statErr)
		}
	}
}

// Автоматизация type=instance пробрасывает action.backend/action.harness
// в create-шов (фолбэки разрешаются глубже, в createInstanceWithOptions).
func TestAutomationInstancePassesBackendHarness(t *testing.T) {
	cfg := &Config{
		GroupID:  1,
		Sessions: map[string]*SessionInfo{"parent": {Path: "/tmp/parent", TopicID: 10, Backend: "ds"}},
	}
	a := Automation{
		Name: "cheap-codex",
		Action: AutomationAction{
			Type: "instance", Session: "parent", Prompt: "p",
			Backend: "gpu", Harness: "generic",
			Topic: "none", Notify: "none",
		},
	}

	old := automationInstanceCreate
	t.Cleanup(func() { automationInstanceCreate = old })
	var gotOpts instanceCreateOptions
	automationInstanceCreate = func(_ *ActionContext, _, _, _, _ string, _ instances.Zones, opts instanceCreateOptions) (instances.Instance, error) {
		gotOpts = opts
		return instances.Instance{ID: "i001", Child: "parent--i001"}, nil
	}

	if err := automationInstance(cfg, a); err != nil {
		t.Fatalf("automationInstance: %v", err)
	}
	if gotOpts.Backend != "gpu" || gotOpts.Harness != "generic" {
		t.Errorf("opts = backend:%q harness:%q, want gpu/generic", gotOpts.Backend, gotOpts.Harness)
	}
}

func bootstrapSent(t *testing.T, cfg *Config, child string) bool {
	t.Helper()
	info := cfg.Sessions[child]
	if info == nil {
		return false
	}
	marker := filepath.Join(info.Path, ".godpack", "bootstrap.done")
	_, err := os.Stat(marker)
	return err == nil
}
