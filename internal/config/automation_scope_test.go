package config

import (
	"os"
	"testing"
)

// : старые автоматики без scope получают project по
// action.session; personal чистит project; неизвестный scope — fail-closed
// в personal.
func TestLoadNormalizesAutomationScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	raw := `{
	  "sessions": {
	    "demo": {"topic_id": 1, "path": "/tmp/demo"},
	    "other": {"topic_id": 2, "path": "/tmp/other"}
	  },
	  "automations": [
	    {"name":"legacy","enabled":true,"trigger":{"type":"time","at":"09:00"},
	     "action":{"type":"inject","session":"demo","prompt":"p"}},
	    {"name":"personal","enabled":true,"scope":"personal","project":"x",
	     "trigger":{"type":"time","at":"09:00"},
	     "action":{"type":"inject","session":"demo","prompt":"p"}},
	    {"name":"explicit","enabled":true,"scope":"project",
	     "trigger":{"type":"time","at":"09:00"},
	     "action":{"type":"inject","session":"other","prompt":"p"}},
	    {"name":"badscope","enabled":true,"scope":"global",
	     "trigger":{"type":"time","at":"09:00"},
	     "action":{"type":"inject","session":"demo","prompt":"p"}}
	  ]
	}`
	if err := os.WriteFile(Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct{ scope, project string }{
		"legacy":   {AutomationScopeProject, "demo"},
		"personal": {AutomationScopePersonal, ""},
		"explicit": {AutomationScopeProject, "other"},
		"badscope": {AutomationScopePersonal, ""},
	}
	for name, w := range want {
		var got *Automation
		for i := range cfg.Automations {
			if cfg.Automations[i].Name == name {
				got = &cfg.Automations[i]
			}
		}
		if got == nil {
			t.Fatalf("%s потеряна", name)
		}
		if got.Scope != w.scope || got.Project != w.project {
			t.Errorf("%s: scope=%q project=%q, want %q/%q", name, got.Scope, got.Project, w.scope, w.project)
		}
	}

	// Нормализация сохраняется: повторная загрузка читает уже явные поля.
	reloaded, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	for i := range reloaded.Automations {
		if reloaded.Automations[i].Name == "legacy" &&
			(reloaded.Automations[i].Scope != AutomationScopeProject || reloaded.Automations[i].Project != "demo") {
			t.Fatalf("legacy не сохранилась: %+v", reloaded.Automations[i])
		}
	}
}
