package hooks

// sessionstart_features_test.go v2: SessionStart объявляет
// только включённые фичи проекта; выключенные отсутствуют; противоречие
// с AGENTS.md даёт одну строку-предупреждение.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func sessionStartFor(t *testing.T, proj string) string {
	t.Helper()
	cfg := &tconfig.Config{
		Sessions: map[string]*tconfig.SessionInfo{
			"proj": {Path: proj, TopicID: 1},
		},
	}
	return strings.Join(sessionStartLines(cfg, &HookData{Cwd: proj}, "proj"), "\n")
}

func writeFeatures(t *testing.T, proj, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(proj, "godpack.features.json"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestSessionStartFeaturesEnabledByDefault(t *testing.T) {
	proj := t.TempDir()
	got := sessionStartFor(t, proj)
	for _, want := range []string{"godpack features: instances, recipes", "- instances:", "- recipes:"} {
		if !strings.Contains(got, want) {
			t.Fatalf("нет %q в контексте:\n%s", want, got)
		}
	}
}

func TestSessionStartFeaturesDisabledNotAnnounced(t *testing.T) {
	proj := t.TempDir()
	writeFeatures(t, proj, `{"version":1,"features":{"instances":{"enabled":false}}}`)
	got := sessionStartFor(t, proj)
	if strings.Contains(got, "- instances:") {
		t.Fatalf("выключенная фича объявлена:\n%s", got)
	}
	if !strings.Contains(got, "godpack features: recipes") || !strings.Contains(got, "- recipes:") {
		t.Fatalf("recipes должна остаться:\n%s", got)
	}
}

func TestSessionStartStaleSectionWarning(t *testing.T) {
	proj := t.TempDir()
	writeFeatures(t, proj, `{"version":1,"features":{"instances":{"enabled":false}}}`)
	if err := os.WriteFile(filepath.Join(proj, "AGENTS.md"),
		[]byte("# P\n\n## Sub-harness: параллельный экземпляр\nтекст\n"), 0644); err != nil {
		t.Fatal(err)
	}
	got := sessionStartFor(t, proj)
	if !strings.Contains(got, "⚠ godpack:") || !strings.Contains(got, "Sub-harness") {
		t.Fatalf("нет предупреждения о stale-секции:\n%s", got)
	}
}

func TestSessionStartCorruptFeaturesFailOpen(t *testing.T) {
	proj := t.TempDir()
	writeFeatures(t, proj, `{not json`)
	got := sessionStartFor(t, proj)
	// fail-open: действуют дефолты, хук не падает.
	if !strings.Contains(got, "- instances:") || !strings.Contains(got, "- recipes:") {
		t.Fatalf("битый конфиг должен дать дефолты:\n%s", got)
	}
}

func TestSessionStartChildDoesNotSeeInstances(t *testing.T) {
	proj := t.TempDir()
	manifest := `{"session":"child--i001","instance":"i001","project":"child","branch":"inst/i001","parent_session":"child"}`
	if err := os.WriteFile(filepath.Join(proj, ".godpack-instance.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	got := sessionStartFor(t, proj)
	if strings.Contains(got, "- instances:") {
		t.Fatalf("ребёнку нельзя объявлять instances:\n%s", got)
	}
	if !strings.Contains(got, "godpack features: recipes") {
		t.Fatalf("recipes должна остаться:\n%s", got)
	}
}

func TestSessionStartGlobalDefaults(t *testing.T) {
	proj := t.TempDir()
	cfg := &tconfig.Config{
		Features: tconfig.FeaturesConfig{Defaults: map[string]bool{"instances": false}},
		Sessions: map[string]*tconfig.SessionInfo{
			"proj": {Path: proj, TopicID: 1},
		},
	}
	got := strings.Join(sessionStartLines(cfg, &HookData{Cwd: proj}, "proj"), "\n")
	if strings.Contains(got, "- instances:") {
		t.Fatalf("global default false должен скрыть instances:\n%s", got)
	}
	if !strings.Contains(got, "- recipes:") {
		t.Fatalf("recipes должна остаться включённой:\n%s", got)
	}
}
