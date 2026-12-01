package main

// proxy_wiring_test.go — P2-швы gateway (/141): backend по
// сессии/cwd, doctor и container-guard без живого listener'а.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/proxy"
)

func TestProxyBackendForSession(t *testing.T) {
	cfg := &Config{
		DefaultBackend: "glm",
		Sessions: map[string]*SessionInfo{
			"sess": {Path: "/p/sess", Backend: "ds"},
			"def":  {Path: "/p/def"},
		},
	}
	if got := proxyBackendForSession(cfg, "sess"); got != "ds" {
		t.Fatalf("session backend = %q, want ds", got)
	}
	if got := proxyBackendForSession(cfg, "def"); got != "glm" {
		t.Fatalf("default backend = %q, want glm", got)
	}
	if got := proxyBackendForSession(nil, "sess"); got != "" {
		t.Fatalf("nil cfg = %q", got)
	}
}

func TestProxyBackendForCwd(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{
		DefaultBackend: "glm",
		Sessions: map[string]*SessionInfo{
			"sess": {Path: dir, Backend: "ds"},
		},
	}
	if got := proxyBackendForCwd(cfg, dir); got != "ds" {
		t.Fatalf("cwd backend = %q, want ds", got)
	}
	// C2: подкаталог сессионного пути РЕЗОЛВИТСЯ в сессию — осознанная
	// семантика pass 2 FindByCwdDetailed (internal/sessions/sessions.go:
	// «cwd is a subdirectory of a saved path»). Каталоги создаём на диске:
	// ResolvePath резолвит симлинки только у существующих путей (на macOS
	// /var→/private/var) — несуществующий путь остался бы нерезолвнутым
	// и тест зависел бы от платформы (историческая зелень на хосте).
	sub := filepath.Join(dir, "sub")
	sibling := filepath.Join(dir, "..", "unregistered-sibling")
	for _, d := range []string{sub, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := proxyBackendForCwd(cfg, sub); got != "ds" {
		t.Fatalf("subdirectory cwd backend = %q, want ds (pass-2 prefix match)", got)
	}
	if got := proxyBackendForCwd(cfg, sibling); got != "glm" {
		t.Fatalf("sibling cwd backend = %q, want default glm", got)
	}
	if got := proxyBackendForCwd(nil, dir); got != "" {
		t.Fatalf("nil cfg = %q", got)
	}
}

func TestCheckProxiesOrphanAndNone(t *testing.T) {
	isolateHome(t)
	oldMgr, oldCfg := proxyMgr, proxyWiringConfig
	defer func() { proxyMgr, proxyWiringConfig = oldMgr, oldCfg }()

	// Нет proxies — doctor молчит и зелёный.
	cfg := &Config{Backends: map[string]map[string]string{
		"cloud": {"ANTHROPIC_BASE_URL": "https://api.example.com"},
	}}
	proxyWiringConfig = func() *Config { return cfg }
	proxyMgr = proxy.New(func() *config.Config { return cfg })
	out := captureStdout(t, func() error {
		if !checkProxies() {
			t.Errorf("checkProxies without proxies must be true")
		}
		return nil
	})
	if !strings.Contains(out, "(none)") {
		t.Fatalf("output = %q, want (none)", out)
	}

	// Есть proxies, backend с loopback URL без привязки — orphan.
	cfg.Proxies = map[string]config.ProxyConfig{
		"gw": {Command: "x", HealthURL: "http://127.0.0.1:4000/health/liveliness"},
	}
	cfg.Backends["orphan"] = map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:4999"}
	proxyWiringConfig = func() *Config { return cfg }
	proxyMgr = proxy.New(func() *config.Config { return cfg })
	out = captureStdout(t, func() error {
		if checkProxies() {
			t.Errorf("checkProxies with orphan must be false")
		}
		return nil
	})
	if !strings.Contains(out, "orphan") || !strings.Contains(out, "❌") {
		t.Fatalf("output = %q, want orphan failure", out)
	}
}

func TestProxyEnsureBackendDirectAndOrphan(t *testing.T) {
	isolateHome(t)
	oldMgr := proxyMgr
	defer func() { proxyMgr = oldMgr }()
	cfg := &Config{
		Backends: map[string]map[string]string{
			"cloud":  {"ANTHROPIC_BASE_URL": "https://api.example.com"},
			"orphan": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4999"},
		},
		Proxies: map[string]config.ProxyConfig{
			"gw": {Command: "x", HealthURL: "http://127.0.0.1:4000/health/liveliness"},
		},
	}
	proxyMgr = proxy.New(func() *config.Config { return cfg })
	if err := proxyEnsureBackend("cloud"); err != nil {
		t.Fatalf("direct backend must be no-op: %v", err)
	}
	if err := proxyEnsureBackend("orphan"); err == nil {
		t.Fatal("orphan backend must fail")
	}
	if err := proxyEnsureBackend(""); err != nil {
		t.Fatalf("empty backend must be no-op: %v", err)
	}
}

func TestCheckProxiesGatewayAndDirect(t *testing.T) {
	isolateHome(t)
	oldMgr, oldCfg := proxyMgr, proxyWiringConfig
	defer func() { proxyMgr, proxyWiringConfig = oldMgr, oldCfg }()

	dir := t.TempDir()
	cfg := &Config{
		Backends: map[string]map[string]string{
			"gw":     {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000"},
			"direct": {"ANTHROPIC_BASE_URL": "https://api.example.com"},
		},
		Proxies: map[string]config.ProxyConfig{
			"gwproxy": {Command: "x", HealthURL: "http://127.0.0.1:4000/health/liveliness"},
		},
		Sessions: map[string]*SessionInfo{
			"sess": {Path: dir, Backend: "gw"},
		},
	}
	proxyWiringConfig = func() *Config { return cfg }
	proxyMgr = proxy.New(func() *config.Config { return cfg })
	out := captureStdout(t, func() error {
		if !checkProxies() {
			t.Errorf("stopped proxy is not an error until StateError")
		}
		return nil
	})
	if !strings.Contains(out, "✅") {
		t.Fatalf("output = %q, want green", out)
	}
	if got := proxyBackendForSession(cfg, "sess"); got != "gw" {
		t.Fatalf("session backend = %q", got)
	}
}
