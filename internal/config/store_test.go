package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Snapshot must be a fully independent copy: mutating it never leaks
// into the store or into other snapshots.
func TestSnapshotIsolation(t *testing.T) {
	rec := true
	cfg := &Config{
		BotToken: "t",
		Enabled:  true,
		Sessions: map[string]*SessionInfo{
			"foo": {TopicID: 1, Path: "/tmp/foo", Backend: "glm"},
		},
		Backends: map[string]map[string]string{
			"glm": {"ANTHROPIC_BASE_URL": "http://a", "ANTHROPIC_AUTH_TOKEN": "k"},
		},
		PeakWindows: map[string][]PeakWindow{
			"glm": {{Days: []string{"mon"}, Start: "10:00", End: "12:00"}},
		},
		Automations: []Automation{{
			Name: "a1", Enabled: true,
			Trigger: AutomationTrigger{Type: "time", Days: []string{"mon"}, At: "09:00"},
			Action:  AutomationAction{Type: "spawn", Session: "foo", AllowedTools: []string{"Read"}},
		}},
		Feed:        FeedConfig{Record: &rec},
		Interpreter: InterpreterConfig{Enabled: true, Model: "m", Triggers: map[string]bool{"pretooluse": true}},
		Addons: map[string]AddonConfig{
			"mascot": {Settings: map[string]any{
				"greeting": "hi",
				"nested":   map[string]any{"k": "v"},
			}},
		},
		Pins: PinsConfig{
			Enabled: &rec,
			Wires: []WireConfig{{
				ID:      "w1",
				Enabled: &rec,
				Match:   map[string]any{"harness": "opencode"},
				Payload: map[string]any{"text": "{{payload.text}}"},
			}},
		},
		Instance: InstanceConfig{HeavyExclude: []string{"vendor/"}},
		Permissions: PermissionsConfig{
			Owner: "maxim",
			Projects: map[string]ProjectPermissions{
				"demo": {
					Agent: AgentPermissions{Autonomy: "gated"},
					Pins:  PinPermissions{Deny: []string{"out.session.send"}, Dangerous: []string{"out.shell.exec"}},
					Sessions: map[string]SessionPermissions{
						"demo--i001": {Agent: AgentPermissions{Autonomy: "full"}},
					},
				},
			},
		},
	}
	s := NewStore(cfg)

	// Mutate the first snapshot in every deep field.
	s1 := s.Snapshot()
	s1.Enabled = false
	s1.Sessions["foo"].Backend = "changed"
	s1.Sessions["new"] = &SessionInfo{TopicID: 9}
	s1.Backends["glm"]["ANTHROPIC_AUTH_TOKEN"] = "stolen"
	s1.PeakWindows["glm"][0].Start = "23:00"
	s1.Automations[0].Action.AllowedTools[0] = "Bash"
	s1.Automations[0].Trigger.Days[0] = "sun"
	*s1.Feed.Record = false
	s1.Interpreter.Triggers["pretooluse"] = false
	s1.Addons["mascot"].Settings["greeting"] = "changed"
	s1.Addons["mascot"].Settings["nested"].(map[string]any)["k"] = "changed"
	s1.Addons["new"] = AddonConfig{}
	*s1.Pins.Enabled = false
	*s1.Pins.Wires[0].Enabled = false
	s1.Pins.Wires[0].Match["harness"] = "claude"
	s1.Pins.Wires[0].Payload["text"] = "changed"
	s1.Instance.HeavyExclude[0] = "changed"
	s1.Permissions.Owner = "other"
	pp := s1.Permissions.Projects["demo"]
	pp.Pins.Deny[0] = "out.notify.text"
	pp.Pins.Dangerous[0] = "out.fs.write"
	pp.Sessions["demo--i001"] = SessionPermissions{Agent: AgentPermissions{Autonomy: "gated"}}
	s1.Permissions.Projects["demo"] = pp
	s1.Permissions.Projects["new"] = ProjectPermissions{}

	// Store and a second snapshot must be untouched.
	s2 := s.Snapshot()
	if !s2.Enabled {
		t.Error("Enabled leaked through snapshot mutation")
	}
	if s2.Sessions["foo"].Backend != "glm" {
		t.Errorf("SessionInfo.Backend leaked: %q", s2.Sessions["foo"].Backend)
	}
	if _, ok := s2.Sessions["new"]; ok {
		t.Error("added session leaked into store")
	}
	if s2.Backends["glm"]["ANTHROPIC_AUTH_TOKEN"] != "k" {
		t.Error("backends inner map leaked")
	}
	if s2.PeakWindows["glm"][0].Start != "10:00" {
		t.Error("peak window slice leaked")
	}
	if s2.Automations[0].Action.AllowedTools[0] != "Read" || s2.Automations[0].Trigger.Days[0] != "mon" {
		t.Error("automation slices leaked")
	}
	if !*s2.Feed.Record {
		t.Error("Feed.Record leaked")
	}
	if !s2.Interpreter.Triggers["pretooluse"] {
		t.Error("interpreter triggers map leaked")
	}
	if got := s2.Addons["mascot"].Settings["greeting"]; got != "hi" {
		t.Errorf("addon settings leaked: %v", got)
	}
	if got := s2.Addons["mascot"].Settings["nested"].(map[string]any)["k"]; got != "v" {
		t.Errorf("nested addon settings leaked: %v", got)
	}
	if _, ok := s2.Addons["new"]; ok {
		t.Error("added addon leaked into store")
	}
	if s2.Pins.Enabled == nil || !*s2.Pins.Enabled {
		t.Error("pins.enabled leaked")
	}
	if len(s2.Pins.Wires) != 1 || s2.Pins.Wires[0].Enabled == nil || !*s2.Pins.Wires[0].Enabled {
		t.Error("wire enabled leaked")
	}
	if s2.Pins.Wires[0].Match["harness"] != "opencode" || s2.Pins.Wires[0].Payload["text"] != "{{payload.text}}" {
		t.Error("wire maps leaked")
	}
	if s2.Instance.HeavyExclude[0] != "vendor/" {
		t.Error("instance heavy_exclude leaked")
	}
	if s2.Permissions.Owner != "maxim" {
		t.Error("permissions owner leaked")
	}
	pp2 := s2.Permissions.Projects["demo"]
	if pp2.Pins.Deny[0] != "out.session.send" || pp2.Pins.Dangerous[0] != "out.shell.exec" {
		t.Error("permissions pin lists leaked")
	}
	if got := pp2.Sessions["demo--i001"].Agent.Autonomy; got != "full" {
		t.Errorf("permissions session map leaked: %q", got)
	}
	if _, ok := s2.Permissions.Projects["new"]; ok {
		t.Error("added permissions project leaked into store")
	}

	// Replace swaps the snapshot atomically.
	s.Replace(&Config{BotToken: "t2"})
	if s.Snapshot().BotToken != "t2" {
		t.Error("Replace did not swap snapshot")
	}

	// nil-safe.
	if NewStore(nil).Snapshot() != nil {
		t.Error("nil store snapshot must be nil")
	}
}

// LoadTo/Save round-trip in a tmp HOME, including the legacy topic_id
// migration path (moved verbatim from the main package — behavior must
// stay identical).
func TestLoadMigrationAndRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	t.Setenv("GODPACK_HOME", home) // D1: paths.Home() читает GODPACK_HOME первым (контейнер) // Р3.2: Path() смотрит TGTMUX_HOME первым

	legacy := `{"bot_token":"bt","chat_id":42,"group_id":7,"sessions":{"foo":11}}`
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadTo(&discardWriter{})
	if err != nil {
		t.Fatalf("LoadTo: %v", err)
	}
	if cfg.Sessions["foo"] == nil || cfg.Sessions["foo"].TopicID != 11 {
		t.Fatalf("legacy session not migrated: %+v", cfg.Sessions)
	}
	if !cfg.Enabled {
		t.Error("enabled must default to true when key absent")
	}
	// Migration saved the new format back to disk.
	raw, err := os.ReadFile(filepath.Join(home, ".godpack.json"))
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		t.Fatal(err)
	}
	var topics map[string]json.RawMessage
	if err := json.Unmarshal(probe["sessions"], &topics); err != nil {
		t.Fatalf("saved sessions not an object: %v", err)
	}

	// Round-trip.
	cfg.Away = true
	if err := SaveAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	cfg2, err := LoadTo(&discardWriter{})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg2.Away || cfg2.BotToken != "bt" {
		t.Errorf("round-trip lost fields: %+v", cfg2)
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// Р3.4: цепочка миграций — штамп версии один раз, идемпотентность.
func TestMigrationChainIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	t.Setenv("GODPACK_HOME", home) // D1: paths.Home() читает GODPACK_HOME первым (контейнер)
	path := filepath.Join(home, ".godpack.json")

	// Легаси-конфиг без версии: мигрируется и штампует config_version=1.
	legacy := `{"bot_token":"bt","chat_id":42,"sessions":{"foo":11}}`
	os.WriteFile(path, []byte(legacy), 0600)
	cfg, err := LoadTo(&discardWriter{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConfigVersion != CurrentConfigVersion {
		t.Errorf("version after migrate = %d, want %d", cfg.ConfigVersion, CurrentConfigVersion)
	}

	// Повторная загрузка: версия та же, содержимое стабильно (идемпотент).
	second, err := LoadTo(&discardWriter{})
	if err != nil {
		t.Fatal(err)
	}
	if second.ConfigVersion != CurrentConfigVersion {
		t.Errorf("version changed on second load: %d", second.ConfigVersion)
	}
	if len(second.Sessions) != len(cfg.Sessions) || second.Sessions["foo"].TopicID != 11 {
		t.Errorf("sessions lost on second load: %+v", second.Sessions)
	}

	// Новый формат без ключа версии тоже штампуется ровно один раз.
	fresh := `{"bot_token":"n","chat_id":7,"enabled":false,"sessions":{"bar":{"topic_id":3,"path":"/tmp/b"}}}`
	os.WriteFile(path, []byte(fresh), 0600)
	cfg3, err := LoadTo(&discardWriter{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg3.ConfigVersion != CurrentConfigVersion || cfg3.Sessions["bar"] == nil {
		t.Errorf("fresh config not stamped/loaded: v=%d sessions=%v", cfg3.ConfigVersion, cfg3.Sessions)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"config_version": 1`) {
		t.Error("config_version not persisted to disk")
	}
}
