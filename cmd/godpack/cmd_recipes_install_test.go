package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/recipes"
)

// TestRunInstall_Integration — установка global-рецепта из локального git.
func TestRunInstall_Integration(t *testing.T) {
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
	recipe := map[string]any{
		"name":             "hello",
		"title":            "Test recipe",
		"min_core_version": "0.0.1",
		"trigger":          map[string]string{"type": "manual"},
		"run":              map[string]string{},
		"caps":             map[string]int{},
		"stages": []map[string]any{
			{"name": "s1", "goal": "g1"},
		},
	}
	data, _ := json.Marshal(recipe)
	if err := os.WriteFile(filepath.Join(repo, "hello.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# hello"), 0644); err != nil {
		t.Fatal(err)
	}
	run(repo, "git", "add", "-A")
	run(repo, "git", "commit", "-q", "-m", "init")

	err := runCtlInstall([]string{repo, "--name", "hello-pack"})
	if err != nil {
		t.Fatalf("runCtlInstall: %v", err)
	}
	dest := filepath.Join(recipes.GlobalDir(), "hello-pack")
	if _, err := os.Stat(dest); err != nil {
		t.Errorf("каталог не создан: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "hello.json")); err != nil {
		t.Error("hello.json не скопирован")
	}
	if _, err := os.Stat(filepath.Join(dest, "README.md")); err != nil {
		t.Error("README.md не скопирован")
	}

	// повторный install — отказ.
	err = runCtlInstall([]string{repo, "--name", "hello-pack"})
	if err == nil || !strings.Contains(err.Error(), "уже установлен") {
		t.Errorf("повторный install должен отказать, got: %v", err)
	}
}

// TestRunInstall_MinCoreVersionReject — несовместимая версия = отказ.
func TestRunInstall_MinCoreVersionReject(t *testing.T) {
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
	recipe := map[string]any{
		"name":             "future",
		"min_core_version": "99.0.0",
		"trigger":          map[string]string{"type": "manual"},
		"run":              map[string]string{},
		"caps":             map[string]int{},
		"stages": []map[string]any{
			{"name": "s1", "goal": "g1"},
		},
	}
	data, _ := json.Marshal(recipe)
	if err := os.WriteFile(filepath.Join(repo, "future.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	run(repo, "git", "add", "-A")
	run(repo, "git", "commit", "-q", "-m", "init")

	err := runCtlInstall([]string{repo, "--name", "future-pack"})
	if err == nil {
		t.Fatal("ожидался отказ по min_core_version")
	}
	if !strings.Contains(err.Error(), "core") {
		t.Errorf("ошибка должна содержать 'core': %v", err)
	}
}

// TestRunInstall_NoRecipes — нет *.json = отказ.
func TestRunInstall_NoRecipes(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# empty"), 0644); err != nil {
		t.Fatal(err)
	}
	run(repo, "git", "add", "-A")
	run(repo, "git", "commit", "-q", "-m", "init")

	err := runCtlInstall([]string{repo, "--name", "empty-pack"})
	if err == nil {
		t.Fatal("ожидался отказ: нет json")
	}
	if !strings.Contains(err.Error(), "*.json") {
		t.Errorf("ошибка должна содержать '*.json': %v", err)
	}
}

// TestCopyRecipeTree_Excludes — фильтр расширений и .git.
func TestCopyRecipeTree_Excludes(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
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
	write("hello.json", `{"name":"hello"}`)
	write("README.md", "# hi")
	write("sub/extra.json", `{"name":"extra"}`)
	write(".git/config", "gitdata")
	write("evil.bin", "binary")
	write("evil.py", "print('hi')") // недопустимое расширение
	if err := copyRecipeTree(src, dst); err != nil {
		t.Fatalf("copyRecipeTree: %v", err)
	}
	mustExist := []string{"hello.json", "README.md", "sub/extra.json"}
	for _, rel := range mustExist {
		if _, err := os.Stat(filepath.Join(dst, rel)); err != nil {
			t.Errorf("%s: отсутствует (%v)", rel, err)
		}
	}
	mustNotExist := []string{".git", "evil.bin", "evil.py"}
	for _, rel := range mustNotExist {
		if _, err := os.Stat(filepath.Join(dst, rel)); err == nil {
			t.Errorf("%s: не должен был скопироваться", rel)
		}
	}
}
