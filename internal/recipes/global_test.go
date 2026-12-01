package recipes

import (
	"os"
	"path/filepath"
	"testing"
)

// TestResolve_ProjectWinsOverGlobal — project-рецепт выигрывает коллизию.
func TestResolve_ProjectWinsOverGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	proj := t.TempDir()

	// project/recipes/demo.json
	if err := os.MkdirAll(filepath.Join(proj, "recipes"), 0755); err != nil {
		t.Fatal(err)
	}
	pRecipe := `{"name":"demo","trigger":{},"run":{},"caps":{},"stages":[{"name":"s1","goal":"g1"}]}`
	if err := os.WriteFile(filepath.Join(proj, "recipes", "demo.json"), []byte(pRecipe), 0644); err != nil {
		t.Fatal(err)
	}
	// global: ~/.godpack-recipes/demo/demo.json
	gDir := filepath.Join(home, ".godpack-recipes", "demo")
	if err := os.MkdirAll(gDir, 0755); err != nil {
		t.Fatal(err)
	}
	gRecipe := `{"name":"demo","title":"global","trigger":{},"run":{},"caps":{},"stages":[{"name":"s1","goal":"g1"}]}`
	if err := os.WriteFile(filepath.Join(gDir, "demo.json"), []byte(gRecipe), 0644); err != nil {
		t.Fatal(err)
	}

	r, src, _, err := Resolve(proj, "demo")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if src != SourceProject {
		t.Errorf("source = %q, want project", src)
	}
	if r.Title != "" {
		t.Errorf("project-рецепт не должен иметь title (у global есть)")
	}

	// без project — global подхватывается.
	r2, src2, _, err := Resolve("", "demo")
	if err != nil {
		t.Fatalf("Resolve (no project): %v", err)
	}
	if src2 != SourceGlobal {
		t.Errorf("source = %q, want global", src2)
	}
	if r2.Title != "global" {
		t.Errorf("title = %q, want global", r2.Title)
	}
}

// TestResolve_NotFound — отсутствие везде = ошибка.
func TestResolve_NotFound(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	_, _, _, err := Resolve(t.TempDir(), "missing")
	if err == nil {
		t.Fatal("ожидалась ошибка")
	}
}

// TestListAll — union project+global с project-wins.
func TestListAll(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, "recipes"), 0755); err != nil {
		t.Fatal(err)
	}
	writeRecipe := func(dir, name string) {
		t.Helper()
		data := []byte(`{"name":"` + name + `","trigger":{},"run":{},"caps":{},"stages":[{"name":"s","goal":"g"}]}`)
		if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeRecipe(filepath.Join(proj, "recipes"), "alpha")
	writeRecipe(filepath.Join(proj, "recipes"), "shared") // будет перекрыта
	// global:
	gShared := filepath.Join(home, ".godpack-recipes", "shared")
	gBeta := filepath.Join(home, ".godpack-recipes", "beta")
	if err := os.MkdirAll(gShared, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gBeta, 0755); err != nil {
		t.Fatal(err)
	}
	writeRecipe(gShared, "shared")
	writeRecipe(gBeta, "beta")

	entries := ListAll(proj)
	got := map[string]Source{}
	for _, e := range entries {
		got[e.Name] = e.Source
	}
	if got["alpha"] != SourceProject {
		t.Errorf("alpha: source = %q, want project", got["alpha"])
	}
	if got["beta"] != SourceGlobal {
		t.Errorf("beta: source = %q, want global", got["beta"])
	}
	if got["shared"] != SourceProject {
		t.Errorf("shared: source = %q, want project (win)", got["shared"])
	}
}

// TestLoadGlobal — загрузка из ~/.godpack-recipes/<name>/<name>.json.
func TestLoadGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	dir := filepath.Join(home, ".godpack-recipes", "hello")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"name":"hello","title":"Hi","trigger":{},"run":{},"caps":{},"stages":[{"name":"s","goal":"g"}],"min_core_version":"0.1.0"}`)
	if err := os.WriteFile(filepath.Join(dir, "hello.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	r, err := LoadGlobal("hello")
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if r.MinCoreVersion != "0.1.0" {
		t.Errorf("MinCoreVersion = %q, want 0.1.0", r.MinCoreVersion)
	}
	if r.Title != "Hi" {
		t.Errorf("Title = %q, want Hi", r.Title)
	}
}

// TestIsGlobalInstalled — проверка существования.
func TestIsGlobalInstalled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	if IsGlobalInstalled("missing") {
		t.Error("missing shouldn't be installed")
	}
	dir := filepath.Join(home, ".godpack-recipes", "present")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if !IsGlobalInstalled("present") {
		t.Error("present should be installed")
	}
}
