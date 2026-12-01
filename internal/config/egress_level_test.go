package config

// egress_level_test.go — уровни egress контейнерных сессий:
// строгий enum (неизвестное = ошибка загрузки), дефолт open, per-session
// override, поля конфига.

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateEgressLevel(t *testing.T) {
	for _, ok := range []string{"", "none", "locked", "open"} {
		if err := ValidateEgressLevel(ok); err != nil {
			t.Errorf("ValidateEgressLevel(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"off", "Open", "NONE", "locked ", "proxy", "0", "all"} {
		if err := ValidateEgressLevel(bad); err == nil {
			t.Errorf("ValidateEgressLevel(%q) = nil, want error", bad)
		}
	}
}

func TestContainerEgressLevelDefault(t *testing.T) {
	c := &Config{}
	if got := c.ContainerEgressLevel(); got != EgressLevelOpen {
		t.Fatalf("пустой конфиг: уровень = %q, want open", got)
	}
	var nilCfg *Config
	if got := nilCfg.ContainerEgressLevel(); got != EgressLevelOpen {
		t.Fatalf("nil конфиг: уровень = %q, want open", got)
	}
	c.Container.EgressLevel = "locked"
	if got := c.ContainerEgressLevel(); got != "locked" {
		t.Fatalf("явный уровень = %q, want locked", got)
	}
}

func TestSessionEgressLevel(t *testing.T) {
	c := &Config{
		Sessions: map[string]*SessionInfo{
			"alpha": {Path: "/a"},
			"beta":  {Path: "/b", EgressLevel: "none"},
		},
	}
	// Без override — глобальный дефолт open.
	if got := c.SessionEgressLevel("alpha"); got != "open" {
		t.Fatalf("alpha: %q, want open", got)
	}
	// Override сессии побеждает глобальный дефолт.
	if got := c.SessionEgressLevel("beta"); got != "none" {
		t.Fatalf("beta: %q, want none", got)
	}
	// Глобальный override применяется к сессии без своего.
	c.Container.EgressLevel = "locked"
	if got := c.SessionEgressLevel("alpha"); got != "locked" {
		t.Fatalf("alpha с глобальным locked: %q, want locked", got)
	}
	if got := c.SessionEgressLevel("beta"); got != "none" {
		t.Fatalf("beta: свой override не должен перетираться: %q", got)
	}
	// Неизвестная сессия — глобальный уровень.
	if got := c.SessionEgressLevel("ghost"); got != "locked" {
		t.Fatalf("ghost: %q, want locked", got)
	}
}

// Строгая загрузка: опечатка в egress_level — ошибка
// LoadTo, а не молчаливый дефолт.
func TestLoadRejectsUnknownEgressLevel(t *testing.T) {
	cases := []struct {
		name string
		json string
		want string // подстрока ошибки
	}{
		{"container level", `{"chat_id":1,"container":{"egress":"proxy","egress_level":"Open"}}`, "container.egress_level"},
		{"session level", `{"chat_id":1,"sessions":{"a":{"path":"/a","egress_level":"lockd"}}}`, "sessions.a.egress_level"},
		{"off is not a level", `{"chat_id":1,"container":{"egress_level":"off"}}`, "none|locked|open"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("GODPACK_HOME", home)
			t.Setenv("TGTMUX_HOME", home)
			if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(c.json), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadTo(io.Discard)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("LoadTo error = %v, want substring %q", err, c.want)
			}
		})
	}
}

// Валидные уровни и доп.домены загружаются без ошибок и переживают
// round-trip.
func TestLoadEgressLevelsValid(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	raw := `{"chat_id":1,"container":{"egress":"proxy","egress_level":"locked","egress_allow":["example.com"]},` +
		`"sessions":{"a":{"path":"/a","container":true,"egress_level":"none","egress_allow":["extra.dev"]}}}`
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatalf("LoadTo: %v", err)
	}
	if cfg.ContainerEgressLevel() != "locked" {
		t.Fatalf("container level = %q", cfg.ContainerEgressLevel())
	}
	if got := cfg.SessionEgressLevel("a"); got != "none" {
		t.Fatalf("session level = %q", got)
	}
	if len(cfg.Container.EgressAllow) != 1 || cfg.Container.EgressAllow[0] != "example.com" {
		t.Fatalf("egress_allow = %v", cfg.Container.EgressAllow)
	}
	if len(cfg.Sessions["a"].EgressAllow) != 1 || cfg.Sessions["a"].EgressAllow[0] != "extra.dev" {
		t.Fatalf("session egress_allow = %v", cfg.Sessions["a"].EgressAllow)
	}
}
