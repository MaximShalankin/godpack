package config

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeOrigin(t *testing.T) {
	cases := []struct {
		in, want string
		wantErr  bool
	}{
		{"http://127.0.0.1:4000", "http://127.0.0.1:4000", false},
		{"http://localhost:4000/v1", "http://127.0.0.1:4000", false},
		{"http://[::1]:4000/health", "http://127.0.0.1:4000", false},
		{"https://Example.COM/path?q=1", "https://example.com:443", false},
		{"http://example.com", "http://example.com:80", false},
		{"ftp://example.com", "", true},
		{"", "", true},
	}
	for _, c := range cases {
		got, err := NormalizeOrigin(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("NormalizeOrigin(%q): expected error, got %q", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeOrigin(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("NormalizeOrigin(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestProxyConfigDefaults(t *testing.T) {
	var p ProxyConfig
	if got := p.EffectiveStart(); got != "lazy" {
		t.Errorf("EffectiveStart() = %q, want lazy", got)
	}
	if got := p.EffectiveRestart(); got != "on-failure" {
		t.Errorf("EffectiveRestart() = %q, want on-failure", got)
	}
	if got := p.EffectiveStartTimeout(); got != 30*time.Second {
		t.Errorf("EffectiveStartTimeout() = %s, want 30s", got)
	}
	if got := p.EffectiveStopTimeout(); got != 10*time.Second {
		t.Errorf("EffectiveStopTimeout() = %s, want 10s", got)
	}
}

func TestValidateProxies(t *testing.T) {
	cfg := &Config{
		Backends: map[string]map[string]string{
			"ds": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000"},
		},
		Proxies: map[string]ProxyConfig{
			"bad name": {Command: ""},
			"dup1": {
				Command:   "litellm",
				HealthURL: "http://127.0.0.1:4000/health/liveliness",
			},
			"dup2": {
				Command:   "litellm",
				HealthURL: "http://localhost:4000/health/liveliness",
			},
			"explicit": {
				Command:   "litellm",
				HealthURL: "http://127.0.0.1:5000/health",
				Backends:  []string{"missing"},
			},
			"public": {
				Command:   "litellm",
				HealthURL: "http://example.com:4000/health",
			},
			"explicit-no-health": {
				Command:  "litellm",
				Backends: []string{"ds"},
			},
			"dupA": {
				Command:   "litellm",
				HealthURL: "http://127.0.0.1:7000/health",
				Backends:  []string{"ds"},
			},
			"dupB": {
				Command:   "litellm",
				HealthURL: "http://127.0.0.1:7001/health",
				Backends:  []string{"ds"},
			},
		},
		ProxyDirect: []string{"missing-direct"},
	}
	got := strings.Join(ValidateProxies(cfg), "\n")
	for _, want := range []string{
		"имя должно соответствовать",
		"пустой command",
		"у нескольких прокси",
		"нет в backends",
		"не loopback",
		"health_url обязателен",
		"привязан к нескольким прокси",
		"proxy_direct_backends",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings missing %q:\n%s", want, got)
		}
	}
}

func TestBackendProxyMode(t *testing.T) {
	cfg := &Config{
		Backends: map[string]map[string]string{
			"openai/glm-5.1": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000/v1"},
			"cloud":          {"ANTHROPIC_BASE_URL": "https://api.example.com"},
			"gpu":            {"ANTHROPIC_BASE_URL": "http://127.0.0.1:8003"},
			"orphan":         {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4999"},
			"direct-mark":    {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000"},
		},
		Proxies: map[string]ProxyConfig{
			"gw": {Command: "x", HealthURL: "http://127.0.0.1:4000/health/liveliness"},
			"explicit": {
				Command:   "x",
				HealthURL: "http://127.0.0.1:5001/health/liveliness",
				Backends:  []string{"cloud"},
			},
		},
		ProxyDirect: []string{"gpu", "direct-mark"},
	}
	cases := []struct {
		backend string
		want    BackendMode
		proxy   string
	}{
		{"openai/glm-5.1", BackendModeGateway, "gw"},
		{"cloud", BackendModeGateway, "explicit"},
		{"gpu", BackendModeDirect, ""},
		{"direct-mark", BackendModeDirect, ""},
		{"orphan", BackendModeOrphan, ""},
		{"missing", BackendModeDirect, ""},
	}
	for _, c := range cases {
		name, mode := BackendProxyMode(cfg, c.backend)
		if mode != c.want || name != c.proxy {
			t.Errorf("BackendProxyMode(%q) = %q,%q, want %q,%q",
				c.backend, name, mode, c.proxy, c.want)
		}
	}
	if _, mode := BackendProxyMode(nil, "cloud"); mode != BackendModeDirect {
		t.Errorf("nil config mode = %q", mode)
	}
}

func TestProxyNamesSorted(t *testing.T) {
	cfg := &Config{Proxies: map[string]ProxyConfig{"b": {}, "a": {}}}
	names := ProxyNames(cfg)
	if len(names) != 2 || names[0] != "a" || names[1] != "b" {
		t.Fatalf("ProxyNames = %v", names)
	}
	if ProxyNames(nil) != nil {
		t.Fatal("nil cfg must return nil")
	}
}
