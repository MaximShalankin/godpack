package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/features"
	"github.com/MaximShalankin/godpack/internal/instances"
)

// TestCheckInstanceFeatureEnabled —: проектный тумблер
// отклоняет, дефолт (on) и fail-open не ломают прежнее поведение.
func TestCheckInstanceFeatureEnabled(t *testing.T) {
	mk := func(t *testing.T, featuresJSON string) string {
		t.Helper()
		dir := t.TempDir()
		if featuresJSON != "" {
			if err := os.WriteFile(filepath.Join(dir, features.ProjectFileName),
				[]byte(featuresJSON), 0644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	t.Run("disabled by project file", func(t *testing.T) {
		dir := mk(t, `{"version":1,"features":{"instances":{"enabled":false}}}`)
		err := checkInstanceFeatureEnabled(nil, dir)
		if err == nil || !strings.Contains(err.Error(), "отключена") {
			t.Fatalf("err = %v, want отказ", err)
		}
	})
	t.Run("enabled by project file", func(t *testing.T) {
		dir := mk(t, `{"version":1,"features":{"instances":{"enabled":true}}}`)
		if err := checkInstanceFeatureEnabled(nil, dir); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
	})
	t.Run("missing file = default on", func(t *testing.T) {
		dir := mk(t, "")
		if err := checkInstanceFeatureEnabled(nil, dir); err != nil {
			t.Fatalf("err = %v, want nil (default on)", err)
		}
	})
	t.Run("corrupt file = fail-open", func(t *testing.T) {
		dir := mk(t, `{broken`)
		if err := checkInstanceFeatureEnabled(nil, dir); err != nil {
			t.Fatalf("err = %v, want fail-open nil", err)
		}
	})
	t.Run("global default off", func(t *testing.T) {
		dir := mk(t, "")
		cfg := &Config{}
		cfg.Features.Defaults = map[string]bool{"instances": false}
		if err := checkInstanceFeatureEnabled(cfg, dir); err == nil {
			t.Fatal("want отказ при глобальном дефолте off")
		}
	})
	t.Run("project overrides global default", func(t *testing.T) {
		dir := mk(t, `{"version":1,"features":{"instances":{"enabled":true}}}`)
		cfg := &Config{}
		cfg.Features.Defaults = map[string]bool{"instances": false}
		if err := checkInstanceFeatureEnabled(cfg, dir); err != nil {
			t.Fatalf("err = %v, want nil (project > global)", err)
		}
	})
}

// TestFeatureProjectPath (находка bookworm 2026-11-24):
// req.Project — ИМЯ проекта для control plane; гейт обязан читать
// godpack.features.json по пути (ProjectPath → ParentPath), а не
// резолвить имя относительно cwd.
func TestFeatureProjectPath(t *testing.T) {
	dir := t.TempDir() // имя каталога не совпадает с именем проекта
	if err := os.WriteFile(filepath.Join(dir, features.ProjectFileName),
		[]byte(`{"version":1,"features":{"instances":{"enabled":false}}}`), 0644); err != nil {
		t.Fatal(err)
	}

	t.Run("ProjectPath wins over project name", func(t *testing.T) {
		got := featureProjectPath(instances.Request{Project: "proj-name", ProjectPath: dir})
		if got != dir {
			t.Fatalf("path = %q, want %q", got, dir)
		}
		if err := checkInstanceFeatureEnabled(nil, got); err == nil {
			t.Fatal("want отказ: проектный файл off должен читаться по пути")
		}
	})
	t.Run("ParentPath fallback", func(t *testing.T) {
		got := featureProjectPath(instances.Request{Project: "proj-name", ParentPath: dir})
		if got != dir {
			t.Fatalf("path = %q, want %q", got, dir)
		}
	})
	t.Run("project name fallback keeps legacy", func(t *testing.T) {
		if got := featureProjectPath(instances.Request{Project: "proj-name"}); got != "proj-name" {
			t.Fatalf("path = %q, want proj-name", got)
		}
	})
	t.Run("empty", func(t *testing.T) {
		if got := featureProjectPath(instances.Request{}); got != "" {
			t.Fatalf("path = %q, want empty", got)
		}
	})
	t.Run("bare name without path = default on", func(t *testing.T) {
		// каталога с таким именем нет → действуют только дефолты
		if err := checkInstanceFeatureEnabled(nil, featureProjectPath(
			instances.Request{Project: "nonexistent-project-xyz"})); err != nil {
			t.Fatalf("голое имя: err = %v, want nil (default on)", err)
		}
	})
}
