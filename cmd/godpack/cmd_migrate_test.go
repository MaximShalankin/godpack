package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustWriteFile(t *testing.T, path, payload string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// : migrateLegacy копирует config/state/каталоги в новые
// пути, оставляет старые файлы и идемпотентен при повторном запуске.
func TestMigrateLegacyCopiesAndKeepsOriginals(t *testing.T) {
	root := t.TempDir()

	mustWriteFile(t, filepath.Join(root, ".tgtmux.json"), `{"bot_token":"legacy"}`)
	mustWriteFile(t, filepath.Join(root, ".tgtmux-inbox-state.json"), `{"projects":{}}`)
	mustWriteFile(t, filepath.Join(root, ".tgtmux-logs", "events", "s.jsonl"), `{"seq":1}`)
	mustWriteFile(t, filepath.Join(root, ".tgtmux-outbox", "queue", "m.json"), `{"id":"m"}`)
	mustWriteFile(t, filepath.Join(root, ".tgtmux-instances", "proj", "events.jsonl"), `{"type":"created"}`)

	lines, err := migrateLegacy(root, migrateOptions{})
	if err != nil {
		t.Fatalf("migrateLegacy: %v", err)
	}
	if len(lines) == 0 {
		t.Fatal("no migration lines")
	}

	cases := map[string]string{
		".godpack.json":                        `{"bot_token":"legacy"}`,
		".godpack-inbox-state.json":            `{"projects":{}}`,
		".godpack-logs/events/s.jsonl":         `{"seq":1}`,
		".godpack-outbox/queue/m.json":         `{"id":"m"}`,
		".godpack-instances/proj/events.jsonl": `{"type":"created"}`,
	}
	for rel, want := range cases {
		if got := mustReadFile(t, filepath.Join(root, rel)); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	// Originals are kept.
	for _, rel := range []string{".tgtmux.json", ".tgtmux-logs/events/s.jsonl", ".tgtmux-outbox/queue/m.json"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("legacy %s missing: %v", rel, err)
		}
	}

	// Second run: no error, no overwrite of already-migrated files.
	mustWriteFile(t, filepath.Join(root, ".godpack.json"), `{"bot_token":"newer"}`)
	if _, err := migrateLegacy(root, migrateOptions{}); err != nil {
		t.Fatalf("second migrateLegacy: %v", err)
	}
	if got := mustReadFile(t, filepath.Join(root, ".godpack.json")); got != `{"bot_token":"newer"}` {
		t.Errorf("second run overwrote target: %q", got)
	}
}

// --dry-run/planLegacy не создаёт файлов.
func TestPlanLegacyDoesNotWrite(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".tgtmux.json"), `{"bot_token":"t"}`)

	lines, err := planLegacy(root, migrateOptions{})
	if err != nil {
		t.Fatalf("planLegacy: %v", err)
	}
	if len(lines) == 0 {
		t.Fatal("no plan lines")
	}
	if _, err := os.Stat(filepath.Join(root, ".godpack.json")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created target, stat err=%v", err)
	}
}

// Отсутствие legacy-файлов — не ошибка, просто пустой отчёт.
func TestMigrateLegacyNoop(t *testing.T) {
	lines, err := migrateLegacy(t.TempDir(), migrateOptions{})
	if err != nil {
		t.Fatalf("migrateLegacy: %v", err)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "skip ") {
			t.Errorf("unexpected line for empty root: %q", line)
		}
	}
}

type mergedSession struct {
	TopicID   int64  `json:"topic_id"`
	Path      string `json:"path"`
	Backend   string `json:"backend"`
	InboxMode string `json:"inbox_mode"`
}

func readMergedSessions(t *testing.T, path string) map[string]mergedSession {
	t.Helper()
	var got struct {
		Sessions map[string]mergedSession `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(mustReadFile(t, path)), &got); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return got.Sessions
}

// : migrate не должен просто пропускать существующий .godpack.json.
// Сессии, созданные уже после первого migrate, остаются только в legacy и
// теряются новым бинарником (инстансы i006/i008/i009 в раскатке 2026-11-07).
func TestMigrateLegacyMergesSessionsIntoExistingConfig(t *testing.T) {
	root := t.TempDir()
	legacy := `{
  "bot_token":"tok","chat_id":1,"group_id":2,
  "sessions":{
    "alpha":{"topic_id":10,"path":"/p/alpha","backend":"glm"},
    "alpha--i008":{"topic_id":11,"path":"/p/instances/alpha--i008"}
  }}`
	target := `{
  "bot_token":"tok","chat_id":1,"group_id":2,
  "sessions":{
    "alpha":{"topic_id":10,"path":"/p/alpha","backend":"ds","inbox_mode":"force"}
  }}`
	legacyPath := filepath.Join(root, ".tgtmux.json")
	targetPath := filepath.Join(root, ".godpack.json")
	mustWriteFile(t, legacyPath, legacy)
	mustWriteFile(t, targetPath, target)

	lines, err := migrateLegacy(root, migrateOptions{})
	if err != nil {
		t.Fatalf("migrateLegacy: %v", err)
	}
	if len(lines) == 0 || !strings.Contains(lines[0], "merge") || !strings.Contains(lines[0], "+1 sessions") {
		t.Fatalf("expected merge report with one added session, got %v", lines)
	}

	got := readMergedSessions(t, targetPath)
	if s, ok := got["alpha--i008"]; !ok || s.TopicID != 11 || s.Path != "/p/instances/alpha--i008" {
		t.Fatalf("new session not merged: %+v", got["alpha--i008"])
	}
	// Conflict without --prefer-legacy: target keeps its value, but the
	// target-only field must survive the merge.
	if s := got["alpha"]; s.Backend != "ds" || s.InboxMode != "force" {
		t.Fatalf("alpha = %+v, want backend ds + inbox_mode force", s)
	}
	if mustReadFile(t, legacyPath) != legacy {
		t.Fatal("legacy config was modified")
	}
	backups, _ := filepath.Glob(targetPath + ".bak-*")
	if len(backups) != 1 {
		t.Fatalf("target backup = %v, want exactly one", backups)
	}

	// --prefer-legacy resolves conflicts in favour of the legacy value but
	// still keeps fields only the target has.
	if _, err := migrateLegacy(root, migrateOptions{preferLegacy: true}); err != nil {
		t.Fatalf("migrateLegacy prefer-legacy: %v", err)
	}
	got = readMergedSessions(t, targetPath)
	if s := got["alpha"]; s.Backend != "glm" || s.InboxMode != "force" {
		t.Fatalf("after prefer-legacy alpha = %+v, want backend glm + inbox_mode force", s)
	}

	// Idempotent: a third run changes nothing.
	before := mustReadFile(t, targetPath)
	if _, err := migrateLegacy(root, migrateOptions{preferLegacy: true}); err != nil {
		t.Fatalf("third migrateLegacy: %v", err)
	}
	if after := mustReadFile(t, targetPath); after != before {
		t.Fatal("idempotent merge rewrote the target")
	}
}

// Пере-миграция в пустой target переносит и базовые поля, иначе конфиг
// остался бы без bot_token (сценарий «target создан случайным запуском»).
func TestMigrateLegacyMergesCoreFieldsIntoEmptyTarget(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".tgtmux.json"), `{
  "bot_token":"tok","chat_id":1,"group_id":2,"default_backend":"glm",
  "sessions":{"alpha":{"topic_id":10,"path":"/p/alpha"}}}`)
	targetPath := filepath.Join(root, ".godpack.json")
	mustWriteFile(t, targetPath, `{}`)

	if _, err := migrateLegacy(root, migrateOptions{}); err != nil {
		t.Fatalf("migrateLegacy: %v", err)
	}
	got := mustReadFile(t, targetPath)
	for _, want := range []string{`"bot_token": "tok"`, `"chat_id": 1`, `"group_id": 2`, `"alpha"`} {
		if !strings.Contains(got, want) {
			t.Errorf("merged target missing %s:\n%s", want, got)
		}
	}
}

// --dry-run с существующим target описывает merge, но не пишет.
func TestPlanLegacyMergeDoesNotWrite(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".tgtmux.json"), `{"sessions":{"b":{"topic_id":2,"path":"/b"}}}`)
	targetPath := filepath.Join(root, ".godpack.json")
	target := `{"sessions":{"a":{"topic_id":1,"path":"/a"}}}`
	mustWriteFile(t, targetPath, target)

	lines, err := planLegacy(root, migrateOptions{})
	if err != nil {
		t.Fatalf("planLegacy: %v", err)
	}
	if len(lines) == 0 || !strings.Contains(lines[0], "merge") {
		t.Fatalf("expected merge plan line, got %v", lines)
	}
	if got := mustReadFile(t, targetPath); got != target {
		t.Fatalf("dry-run rewrote target: %q", got)
	}
	backups, _ := filepath.Glob(targetPath + ".bak-*")
	if len(backups) != 0 {
		t.Fatalf("dry-run created backup: %v", backups)
	}
}

// --config-only не копирует state-каталоги (outbox с накопленной очередью
// нельзя переносить вслепую) — только мержит конфиг.
func TestMigrateConfigOnly(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".tgtmux.json"), `{"sessions":{"a":{"topic_id":1,"path":"/a"}}}`)
	mustWriteFile(t, filepath.Join(root, ".tgtmux-inbox-state.json"), `{"projects":{}}`)
	mustWriteFile(t, filepath.Join(root, ".tgtmux-logs", "events", "s.jsonl"), `{"seq":1}`)

	if _, err := migrateLegacy(root, migrateOptions{configOnly: true}); err != nil {
		t.Fatalf("migrateLegacy config-only: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".godpack.json")); err != nil {
		t.Fatalf("config not migrated: %v", err)
	}
	for _, rel := range []string{".godpack-inbox-state.json", ".godpack-logs"} {
		if _, err := os.Stat(filepath.Join(root, rel)); !os.IsNotExist(err) {
			t.Errorf("config-only copied %s (stat err=%v)", rel, err)
		}
	}
}
