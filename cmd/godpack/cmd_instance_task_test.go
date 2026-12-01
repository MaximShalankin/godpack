package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveTaskArgs(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "task.md")
	if err := os.WriteFile(file, []byte("# Из файла\n\nСделай P1.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// файл + literal склеиваются; пустые пропускаются
	got := resolveTaskArgs([]string{file, "   ", "и literal-строка"})
	want := "# Из файла\n\nСделай P1.\n\nи literal-строка"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if resolveTaskArgs(nil) != "" {
		t.Fatal("nil → want empty")
	}
	if !strings.Contains(resolveTaskArgs([]string{"только текст"}), "только текст") {
		t.Fatal("literal passthrough failed")
	}
}
