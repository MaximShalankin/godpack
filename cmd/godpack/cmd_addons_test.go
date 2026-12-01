package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// TestAddonIDFromURL — извлечение id из разных git-URL.
func TestAddonIDFromURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/org/my-addon.git": "my-addon",
		"https://github.com/org/my-addon":     "my-addon",
		"git@github.com:org/my-addon.git":     "my-addon",
		"https://example.com/Upper-Case.git":  "upper-case",
		"file:///tmp/local.git":               "local",
	}
	for url, want := range cases {
		got := addonIDFromURL(url)
		if got != want {
			t.Errorf("addonIDFromURL(%q) = %q, want %q", url, got, want)
		}
	}
}

// TestApplyGitToken — подстановка GODPACK_GIT_TOKEN.
func TestApplyGitToken(t *testing.T) {
	t.Setenv("GODPACK_GIT_TOKEN", "tok-123")
	cases := map[string]string{
		"https://github.com/org/repo.git": "https://tok-123@github.com/org/repo.git",
		"http://example.com/repo.git":     "http://tok-123@example.com/repo.git",
		"git@github.com:org/repo.git":     "git@github.com:org/repo.git", // SSH — не трогаем
		"https://user@host/repo.git":      "https://user@host/repo.git",  // уже есть auth
	}
	for url, want := range cases {
		got := applyGitToken(url)
		if got != want {
			t.Errorf("applyGitToken(%q) = %q, want %q", url, got, want)
		}
	}
	// без env — не трогаем.
	t.Setenv("GODPACK_GIT_TOKEN", "")
	if got := applyGitToken("https://github.com/org/repo.git"); got != "https://github.com/org/repo.git" {
		t.Errorf("без токена: %q", got)
	}
}

// TestCopyAddonTree_Excludes — фильтр расширений и .git/.github.
func TestCopyAddonTree_Excludes(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	// создаём дерево:
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", `{"title":"x"}`)
	write("panel.js", "export function mount(){}")
	write("README.md", "# hi")
	write("assets/pic.png", "fake-png")
	write(".git/config", "gitdata")
	write(".github/workflows/ci.yml", "ci")
	write("evil.sh", "#!/bin/sh")    // недопустимое расширение
	write("evil.bin", "binary-data") // недопустимое расширение
	if err := copyAddonTree(src, dst); err != nil {
		t.Fatalf("copyAddonTree: %v", err)
	}
	mustExist := []string{"manifest.json", "panel.js", "README.md", "assets/pic.png"}
	for _, rel := range mustExist {
		if _, err := os.Stat(filepath.Join(dst, rel)); err != nil {
			t.Errorf("%s: отсутствует (%v)", rel, err)
		}
	}
	mustNotExist := []string{".git", ".github", "evil.sh", "evil.bin"}
	for _, rel := range mustNotExist {
		if _, err := os.Stat(filepath.Join(dst, rel)); err == nil {
			t.Errorf("%s: не должен был скопироваться", rel)
		}
	}
}

// TestAddonsInstall_Integration — установка из локального git-репо.
func TestAddonsInstall_Integration(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	// локальный git-репозиторий с манифестом.
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run(repo, "git", "init", "-q", "-b", "main")
	run(repo, "git", "config", "user.email", "t@t")
	run(repo, "git", "config", "user.name", "t")
	manifest := addons.Manifest{
		Title:          "Test Addon",
		Version:        "1.0.0",
		MinCoreVersion: "0.0.1", // меньше дефолта 0.1.0 → должно пройти
		Panels: []addons.Panel{
			{Slot: "overview", Title: "Hi", Entry: "panel.js"},
		},
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(repo, "manifest.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "panel.js"), []byte("export function mount(){}"), 0644); err != nil {
		t.Fatal(err)
	}
	run(repo, "git", "add", "-A")
	run(repo, "git", "commit", "-q", "-m", "init")

	// install.
	err := addonsInstall([]string{repo, "--name", "test-addon"})
	if err != nil {
		t.Fatalf("addonsInstall: %v", err)
	}
	dest := filepath.Join(home, ".godpack-addons", "test-addon")
	if _, err := os.Stat(dest); err != nil {
		t.Errorf("каталог не создан: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "manifest.json")); err != nil {
		t.Error("manifest.json не скопирован")
	}
	if _, err := os.Stat(filepath.Join(dest, "panel.js")); err != nil {
		t.Error("panel.js не скопирован")
	}
	// .git не должен скопироваться.
	if _, err := os.Stat(filepath.Join(dest, ".git")); err == nil {
		t.Error(".git не должен был скопироваться")
	}

	// повторный install — отказ (уже установлен).
	err = addonsInstall([]string{repo, "--name", "test-addon"})
	if err == nil || !strings.Contains(err.Error(), "уже существует") {
		t.Errorf("повторный install должен был отказать, got: %v", err)
	}

	// remove.
	if err := addonsRemove([]string{"test-addon"}); err != nil {
		t.Fatalf("addonsRemove: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("каталог должен был быть удалён")
	}
}

// TestAddonsInstall_MinCoreVersionReject — несовместимая версия = отказ.
func TestAddonsInstall_MinCoreVersionReject(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run(repo, "git", "init", "-q", "-b", "main")
	run(repo, "git", "config", "user.email", "t@t")
	run(repo, "git", "config", "user.name", "t")
	manifest := addons.Manifest{
		Title:          "Future Addon",
		MinCoreVersion: "99.0.0", // заведомо выше текущего
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(repo, "manifest.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	run(repo, "git", "add", "-A")
	run(repo, "git", "commit", "-q", "-m", "init")

	err := addonsInstall([]string{repo, "--name", "future-addon"})
	if err == nil {
		t.Fatal("ожидался отказ по min_core_version")
	}
	if !strings.Contains(err.Error(), "core") {
		t.Errorf("ошибка должна содержать 'core': %v", err)
	}
	// dest не должен был создаться.
	if _, err := os.Stat(filepath.Join(paths.AddonsD(), "future-addon")); !os.IsNotExist(err) {
		t.Error("каталог не должен был создасться после отказа")
	}
}

// TestAddonsInstall_BadManifest — битый манифест = отказ.
func TestAddonsInstall_BadManifest(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run(repo, "git", "init", "-q", "-b", "main")
	run(repo, "git", "config", "user.email", "t@t")
	run(repo, "git", "config", "user.name", "t")
	// битый JSON.
	if err := os.WriteFile(filepath.Join(repo, "manifest.json"), []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	run(repo, "git", "add", "-A")
	run(repo, "git", "commit", "-q", "-m", "init")

	err := addonsInstall([]string{repo, "--name", "bad-addon"})
	if err == nil {
		t.Fatal("ожидался отказ по битому манифесту")
	}
	if !strings.Contains(err.Error(), "manifest") {
		t.Errorf("ошибка должна содержать 'manifest': %v", err)
	}
}

// TestAddonsInstall_NoManifest — нет manifest.json = отказ.
func TestAddonsInstall_NoManifest(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run(repo, "git", "init", "-q", "-b", "main")
	run(repo, "git", "config", "user.email", "t@t")
	run(repo, "git", "config", "user.name", "t")
	// нет manifest.json.
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# hi"), 0644); err != nil {
		t.Fatal(err)
	}
	run(repo, "git", "add", "-A")
	run(repo, "git", "commit", "-q", "-m", "init")

	err := addonsInstall([]string{repo, "--name", "nomanifest"})
	if err == nil {
		t.Fatal("ожидался отказ: нет manifest.json")
	}
	if !strings.Contains(err.Error(), "manifest") {
		t.Errorf("ошибка должна содержать 'manifest': %v", err)
	}
}

// TestAddonsInstall_UnreachableURL — недоступный URL = отказ.
func TestAddonsInstall_UnreachableURL(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	// несуществующий путь.
	err := addonsInstall([]string{"/nonexistent/path/that/does/not/exist.git", "--name", "missing"})
	if err == nil {
		t.Fatal("ожидался отказ по недоступному URL")
	}
	if !strings.Contains(err.Error(), "clone") {
		t.Errorf("ошибка должна содержать 'clone': %v", err)
	}
}
