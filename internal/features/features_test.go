package features

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCfg(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ProjectFileName), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveDefaults(t *testing.T) {
	st := Resolve(t.TempDir(), nil)
	if !st.Enabled["instances"] || !st.Enabled["recipes"] {
		t.Fatalf("defaults = %+v, want instances+recipes enabled", st.Enabled)
	}
	if st.Source["instances"] != "default" {
		t.Fatalf("source = %q, want default", st.Source["instances"])
	}
}

func TestResolveProjectOverridesGlobal(t *testing.T) {
	dir := t.TempDir()
	writeCfg(t, dir, `{"version":1,"features":{"instances":{"enabled":true}}}`)
	st := Resolve(dir, map[string]bool{"instances": false, "recipes": false})
	if !st.Enabled["instances"] || st.Source["instances"] != "project" {
		t.Fatalf("project override lost: %+v", st)
	}
	if st.Enabled["recipes"] || st.Source["recipes"] != "global" {
		t.Fatalf("global default lost: %+v", st)
	}
}

func TestResolveMissingAndCorruptFailOpen(t *testing.T) {
	st := Resolve(t.TempDir(), nil)
	if st.ConfigError != "" {
		t.Fatalf("missing file must be silent, got %q", st.ConfigError)
	}
	dir := t.TempDir()
	writeCfg(t, dir, `{oops`)
	st = Resolve(dir, nil)
	if st.ConfigError == "" {
		t.Fatal("corrupt file must be reported")
	}
	if !st.Enabled["instances"] {
		t.Fatalf("corrupt file must fail open to defaults: %+v", st)
	}
}

func TestResolveUnknownFeature(t *testing.T) {
	dir := t.TempDir()
	writeCfg(t, dir, `{"version":1,"features":{"instnces":{"enabled":false}}}`)
	st := Resolve(dir, nil)
	if len(st.Unknown) != 1 || st.Unknown[0] != "instnces" {
		t.Fatalf("unknown = %v", st.Unknown)
	}
}

// Опечатка в глобальных features.defaults тоже ловится (bookworm
// 2026-11-24: раньше молча игнорировалась).
func TestResolveUnknownGlobalDefault(t *testing.T) {
	dir := t.TempDir()
	st := Resolve(dir, map[string]bool{"instnces": false, "recipes": false})
	if len(st.UnknownGlobal) != 1 || st.UnknownGlobal[0] != "instnces" {
		t.Fatalf("unknownGlobal = %v", st.UnknownGlobal)
	}
	// известный ключ при этом работает как дефолт
	if st.Enabled["recipes"] || st.Source["recipes"] != "global" {
		t.Fatalf("recipes = %v (%s)", st.Enabled["recipes"], st.Source["recipes"])
	}
	// и попадает в issues с понятным текстом
	issues := Check(st)
	found := false
	for _, i := range issues {
		if i.Kind == IssueUnknownFeature && i.Feature == "instnces" &&
			strings.Contains(i.Detail, "features.defaults") {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestSessionLinesOnlyEnabled(t *testing.T) {
	dir := t.TempDir()
	writeCfg(t, dir, `{"version":1,"features":{"instances":{"enabled":false}}}`)
	lines := SessionLines(Resolve(dir, nil))
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "- instances:") {
		t.Fatalf("disabled instances announced:\n%s", joined)
	}
	if !strings.Contains(joined, "godpack features: recipes") {
		t.Fatalf("header wrong:\n%s", joined)
	}
	// Порядок стабилен (по ID).
	if !strings.HasPrefix(lines[0], SessionHeader) {
		t.Fatalf("header line = %q", lines[0])
	}
}

func TestCheckStaleAndMissingSections(t *testing.T) {
	dir := t.TempDir()
	writeCfg(t, dir, `{"version":1,"features":{"instances":{"enabled":false}}}`)
	agents := "# P\n\n## Sub-harness: параллельный экземпляр\nx\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(agents), 0644); err != nil {
		t.Fatal(err)
	}
	issues := Check(Resolve(dir, nil))
	var stale, missing int
	for _, iss := range issues {
		switch iss.Kind {
		case IssueStaleSection:
			stale++
		case IssueMissingSection:
			missing++
		}
	}
	if stale != 1 {
		t.Fatalf("stale = %d, want 1: %+v", stale, issues)
	}
	// recipes включена, в AGENTS.md её нет → info-находка.
	if missing != 1 {
		t.Fatalf("missing = %d, want 1: %+v", missing, issues)
	}
	// WarningLine несёт только stale.
	warn := WarningLine(Resolve(dir, nil))
	if !strings.Contains(warn, "Sub-harness") || strings.Contains(warn, "recipes") {
		t.Fatalf("warning = %q", warn)
	}
}

func TestCheckAliasesChessSimHeadings(t *testing.T) {
	dir := t.TempDir()
	agents := "# P\n\n## Telegram integration (tgtmux)\n\n## Рецепты (recipes/)\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(agents), 0644); err != nil {
		t.Fatal(err)
	}
	issues := Check(Resolve(dir, nil))
	for _, iss := range issues {
		if iss.Kind == IssueMissingSection && iss.Feature == "recipes" {
			t.Fatalf("Рецепты (recipes/) must match alias: %+v", issues)
		}
	}
}

func TestWithPreamble(t *testing.T) {
	dir := t.TempDir()
	got := WithPreamble("Задача", dir, nil)
	if !strings.Contains(got, SessionHeader) || !strings.HasSuffix(got, "Задача") {
		t.Fatalf("preamble = %q", got)
	}
	if n := strings.Count(WithPreamble(got, dir, nil), SessionHeader); n != 1 {
		t.Fatalf("double preamble: %d", n)
	}
	writeCfg(t, dir, `{"version":1,"features":{"instances":{"enabled":false},"recipes":{"enabled":false}}}`)
	if got := WithPreamble("Задача", dir, nil); got != "Задача" {
		t.Fatalf("no enabled features must leave prompt intact: %q", got)
	}
}
