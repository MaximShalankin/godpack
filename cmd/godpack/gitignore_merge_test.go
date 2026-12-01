package main

// gitignore_merge_test.go — G-1 (fixtest4): регрессионная страховка
// ensureGitignore merge (/D-5). Чужой .gitignore сохраняется,
// строки шаблона дописываются одним блоком, повтор идемпотентен.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureGitignoreMergesForeignFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".gitignore")
	foreign := "# vault-core init\nvault/.index/\nvault/.kg/\ncustom-keep-me\n"
	if err := os.WriteFile(p, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}

	ensureGitignore(dir)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, keep := range []string{"custom-keep-me", "vault/.index/"} {
		if !strings.Contains(text, keep) {
			t.Fatalf("чужая строка %q потеряна:\n%s", keep, text)
		}
	}
	for _, want := range []string{"telegram_out/", ".DS_Store", ".godpack/"} {
		if !strings.Contains(text, want) {
			t.Fatalf("строка шаблона %q не дописана:\n%s", want, text)
		}
	}

	// идемпотентность: повторный вызов не меняет файл
	ensureGitignore(dir)
	again, _ := os.ReadFile(p)
	if string(again) != text {
		t.Fatalf("повторный вызов изменил файл (дубли):\n%s", again)
	}
}

func TestEnsureGitignoreScaffoldMergesExistingProject(t *testing.T) {
	// D-5: ensureProjectScaffold на СУЩЕСТВУЮЩЕМ проекте (не emptyBefore)
	// тоже мержит .gitignore.
	isolateHome(t)
	proj := filepath.Join(t.TempDir(), "existing")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".gitignore"), []byte("vault/.kg/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureProjectScaffold(proj)
	text, _ := os.ReadFile(filepath.Join(proj, ".gitignore"))
	if !strings.Contains(string(text), "telegram_out/") {
		t.Fatalf("scaffold существующего проекта не домержил .gitignore:\n%s", text)
	}
}
