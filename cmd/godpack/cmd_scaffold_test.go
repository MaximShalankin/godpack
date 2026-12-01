package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MaximShalankin/godpack/internal/features"
)

func TestScaffoldCheckMissingSectionIsOK(t *testing.T) {
	dir := t.TempDir()
	// chess_sim-подобный файл: recipes есть по алиасу, Sub-harness нет.
	agents := "# P\n\n## Рецепты (recipes/)\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(agents), 0644); err != nil {
		t.Fatal(err)
	}
	rep := scaffoldCheck(dir, nil)
	if !rep.OK {
		t.Fatalf("missing-section не должен валить check: %+v", rep.Issues)
	}
	var gotInstance, gotRecipes bool
	for _, f := range rep.Features {
		switch f.ID {
		case "instances":
			gotInstance = f.Enabled
		case "recipes":
			gotRecipes = f.Enabled
		}
	}
	if !gotInstance || !gotRecipes {
		t.Fatalf("features = %+v, want both enabled by default", rep.Features)
	}
}

func TestScaffoldCheckStaleSectionFails(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"version":1,"features":{"instances":{"enabled":false}}}`
	if err := os.WriteFile(filepath.Join(dir, features.ProjectFileName), []byte(cfg), 0644); err != nil {
		t.Fatal(err)
	}
	agents := "# P\n\n## Sub-harness: параллельный экземпляр\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(agents), 0644); err != nil {
		t.Fatal(err)
	}
	rep := scaffoldCheck(dir, nil)
	if rep.OK {
		t.Fatalf("stale-section должен валить check: %+v", rep.Issues)
	}
	found := false
	for _, iss := range rep.Issues {
		if iss.Kind == features.IssueStaleSection && iss.Feature == "instances" {
			found = true
		}
	}
	if !found {
		t.Fatalf("нет stale-section в отчёте: %+v", rep.Issues)
	}
}

func TestScaffoldCheckUnknownFeatureFails(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"version":1,"features":{"instnces":{"enabled":true}}}`
	if err := os.WriteFile(filepath.Join(dir, features.ProjectFileName), []byte(cfg), 0644); err != nil {
		t.Fatal(err)
	}
	rep := scaffoldCheck(dir, nil)
	if rep.OK {
		t.Fatalf("unknown feature должен валить check: %+v", rep.Issues)
	}
}
