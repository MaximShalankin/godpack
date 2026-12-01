package main

// session_spawn_test.go — регресс: workdir с "~" обязан
// раскрываться, а несуществующий каталог — падать до создания топика,
// чтобы tmux не открывался молча в $HOME.

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSpawnSessionExpandsTildeAndValidatesWorkdir(t *testing.T) {
	home := isolateHome(t)
	cfg := &Config{ChatID: 1, Sessions: map[string]*SessionInfo{}}
	_, err := spawnSessionImpl(cfg, SpawnRequest{Session: "demo", Workdir: "~/missing-project"})
	if err == nil {
		t.Fatal("ожидалась ошибка для несуществующего workdir")
	}
	if !strings.Contains(err.Error(), "workdir") {
		t.Fatalf("ошибка должна называть workdir: %v", err)
	}
	if !strings.Contains(err.Error(), filepath.Join(home, "missing-project")) {
		t.Fatalf("путь не раскрыт до HOME: %v", err)
	}
	if cfg.Sessions["demo"] != nil {
		t.Fatalf("конфиг изменён до валидации: %+v", cfg.Sessions["demo"])
	}
}

func TestSpawnSessionValidatesSavedSessionPath(t *testing.T) {
	home := isolateHome(t)
	cfg := &Config{ChatID: 1, Sessions: map[string]*SessionInfo{
		"demo": {Path: "~/also-missing"},
	}}
	_, err := spawnSessionImpl(cfg, SpawnRequest{Session: "demo"})
	if err == nil || !strings.Contains(err.Error(), filepath.Join(home, "also-missing")) {
		t.Fatalf("сохранённый Path должен раскрываться: %v", err)
	}
}

func TestCreateTmuxSessionRejectsMissingWorkdir(t *testing.T) {
	isolateHome(t)
	err := createTmuxSession("claude-zz-missing", "zz-missing", "~/zz-missing-dir", false)
	if err == nil || !strings.Contains(err.Error(), "workdir") {
		t.Fatalf("ожидалась ошибка workdir до вызова tmux: %v", err)
	}
}
