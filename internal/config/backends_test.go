package config

import (
	"encoding/json"
	"reflect"
	"testing"
)

//: градация бэкендов «провайдер → модель».

const backendsModelsJSON = `{
  "default_backend": "qwen",
  "backends": {
    "qwen": {
      "ANTHROPIC_BASE_URL": "https://qwen.example/api",
      "ANTHROPIC_AUTH_TOKEN": "secret",
      "ANTHROPIC_MODEL": "qwen3.7-plus",
      "models": {
        "flash": {"ANTHROPIC_MODEL": "qwen3.8-flash", "CLAUDE_CODE_MAX_CONTEXT_TOKENS": "240000"},
        "max":   {"ANTHROPIC_MODEL": "qwen3.8-max"},
        "qwen4": {"ANTHROPIC_MODEL": "qwen4"}
      }
    },
    "glm": {"ANTHROPIC_BASE_URL": "https://glm.example", "ANTHROPIC_MODEL": "glm-5.1"}
  }
}`

func TestUnmarshalBackendModels(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(backendsModelsJSON), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.DefaultBackend != "qwen" {
		t.Fatalf("default_backend = %q", c.DefaultBackend)
	}
	// env бэкенда не должен содержать "models" как строковый ключ
	if _, ok := c.Backends["qwen"]["models"]; ok {
		t.Error(`Backends["qwen"] should not contain a "models" env key`)
	}
	if got := c.Backends["qwen"]["ANTHROPIC_AUTH_TOKEN"]; got != "secret" {
		t.Errorf("token = %q", got)
	}
	want := map[string]map[string]map[string]string{
		"qwen": {
			"flash": {"ANTHROPIC_MODEL": "qwen3.8-flash", "CLAUDE_CODE_MAX_CONTEXT_TOKENS": "240000"},
			"max":   {"ANTHROPIC_MODEL": "qwen3.8-max"},
			"qwen4": {"ANTHROPIC_MODEL": "qwen4"},
		},
	}
	if !reflect.DeepEqual(c.BackendModels, want) {
		t.Errorf("BackendModels =\n%#v\nwant\n%#v", c.BackendModels, want)
	}
	// бэкенд без models — пустая карта не создаётся
	if len(c.BackendModels["glm"]) != 0 {
		t.Errorf("glm should have no models, got %#v", c.BackendModels["glm"])
	}
}

// Инвариант 1: конфиг без models — бит-в-бит прежнее поведение.
func TestUnmarshalNoModelsBitInBit(t *testing.T) {
	in := `{"backends": {"glm": {"ANTHROPIC_BASE_URL": "u", "ANTHROPIC_MODEL": "m"}}}`
	var c Config
	if err := json.Unmarshal([]byte(in), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.BackendModels != nil {
		t.Errorf("BackendModels = %#v, want nil", c.BackendModels)
	}
	want := map[string]map[string]string{"glm": {"ANTHROPIC_BASE_URL": "u", "ANTHROPIC_MODEL": "m"}}
	if !reflect.DeepEqual(c.Backends, want) {
		t.Errorf("Backends = %#v, want %#v", c.Backends, want)
	}
}

func TestMarshalRoundtripBackendModels(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(backendsModelsJSON), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	data, err := json.Marshal(&c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var c2 Config
	if err := json.Unmarshal(data, &c2); err != nil {
		t.Fatalf("re-unmarshal: %v\njson: %s", err, data)
	}
	if !reflect.DeepEqual(c.Backends, c2.Backends) || !reflect.DeepEqual(c.BackendModels, c2.BackendModels) {
		t.Errorf("roundtrip mismatch:\n%#v\n%#v", c2.Backends, c2.BackendModels)
	}
	// models действительно вложены в объект бэкенда, не в отдельный ключ
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["backend_models"]; ok {
		t.Error("top-level backend_models leaked into JSON")
	}
}

// Конфиг без models маршиализуется без models-ключей (бит-в-бит прежний
// формат backends).
func TestMarshalNoModelsUnchanged(t *testing.T) {
	c := Config{Backends: map[string]map[string]string{"glm": {"ANTHROPIC_MODEL": "m"}}}
	data, err := json.Marshal(&c)
	if err != nil {
		t.Fatal(err)
	}
	var probe struct {
		Backends map[string]map[string]json.RawMessage `json:"backends"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		t.Fatal(err)
	}
	for name, fields := range probe.Backends {
		if _, ok := fields["models"]; ok {
			t.Errorf("backends.%s contains a models key: %s", name, data)
		}
	}
	if _, ok := probe.Backends["glm"]["ANTHROPIC_MODEL"]; !ok {
		t.Errorf("env key lost: %s", data)
	}
}

func TestSplitBackendModel(t *testing.T) {
	cases := []struct{ in, b, a string }{
		{"qwen", "qwen", ""},
		{"qwen/flash", "qwen", "flash"},
		{"", "", ""},
		{"/flash", "/flash", ""},
		{"qwen/", "qwen/", ""},
	}
	for _, tc := range cases {
		if b, a := SplitBackendModel(tc.in); b != tc.b || a != tc.a {
			t.Errorf("SplitBackendModel(%q) = (%q,%q), want (%q,%q)", tc.in, b, a, tc.b, tc.a)
		}
	}
}

func TestBackendKnown(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(backendsModelsJSON), &c); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"qwen", "qwen/flash", "qwen/qwen4", "glm"} {
		if !BackendKnown(&c, name) {
			t.Errorf("BackendKnown(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"qwen/turbo", "nope", "nope/flash", "", "glm/flash"} {
		if BackendKnown(&c, name) {
			t.Errorf("BackendKnown(%q) = true, want false", name)
		}
	}
	if BackendKnown(nil, "qwen") {
		t.Error("nil config should be unknown")
	}
}

func TestResolveBackendEnvByName(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(backendsModelsJSON), &c); err != nil {
		t.Fatal(err)
	}
	// дефолт бэкенда
	env := ResolveBackendEnvByName(&c, "qwen")
	if env["ANTHROPIC_MODEL"] != "qwen3.7-plus" || env["ANTHROPIC_AUTH_TOKEN"] != "secret" {
		t.Errorf("plain backend env = %#v", env)
	}
	// градация: оверрайд модели + лимит, наследование токена/base_url
	env = ResolveBackendEnvByName(&c, "qwen/flash")
	if env["ANTHROPIC_MODEL"] != "qwen3.8-flash" {
		t.Errorf("flash model = %q", env["ANTHROPIC_MODEL"])
	}
	if env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "240000" {
		t.Errorf("flash limit = %q", env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"])
	}
	if env["ANTHROPIC_AUTH_TOKEN"] != "secret" || env["ANTHROPIC_BASE_URL"] != "https://qwen.example/api" {
		t.Errorf("flash should inherit token/base_url, got %#v", env)
	}
	// alias без оверрайда модели всё равно резолвится
	if env = ResolveBackendEnvByName(&c, "qwen/max"); env["ANTHROPIC_MODEL"] != "qwen3.8-max" {
		t.Errorf("max model = %q", env["ANTHROPIC_MODEL"])
	}
	// неизвестные адреса → nil
	for _, name := range []string{"nope", "qwen/turbo", ""} {
		if env := ResolveBackendEnvByName(&c, name); env != nil {
			t.Errorf("Resolve(%q) = %#v, want nil", name, env)
		}
	}
	// результат — свежая map: мутация не бьёт по конфигу
	env = ResolveBackendEnvByName(&c, "qwen/flash")
	env["ANTHROPIC_MODEL"] = "mutated"
	if ResolveBackendEnvByName(&c, "qwen/flash")["ANTHROPIC_MODEL"] != "qwen3.8-flash" {
		t.Error("returned map aliases config data")
	}
	if c.Backends["qwen"]["ANTHROPIC_MODEL"] != "qwen3.7-plus" {
		t.Error("base env mutated")
	}
}

func TestBackendModelFlattenAndAliases(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(backendsModelsJSON), &c); err != nil {
		t.Fatal(err)
	}
	want := []string{"glm", "qwen", "qwen/flash", "qwen/max", "qwen/qwen4"}
	if got := BackendModelFlatten(&c); !reflect.DeepEqual(got, want) {
		t.Errorf("Flatten = %v, want %v", got, want)
	}
	if got := BackendModelAliases(&c, "qwen"); !reflect.DeepEqual(got, []string{"flash", "max", "qwen4"}) {
		t.Errorf("Aliases = %v", got)
	}
	if got := BackendModelAliases(&c, "glm"); got != nil {
		t.Errorf("Aliases(glm) = %v, want nil", got)
	}
}
