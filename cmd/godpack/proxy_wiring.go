package main

// proxy_wiring.go — P2-швы локального LiteLLM-шлюза:
// единый Ensure для панелей/CLI/headless, listener-надзор и статус
// backend'а. Менеджер — internal/proxy (P1).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/platform"
	"github.com/MaximShalankin/godpack/internal/proxy"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

var proxyMgr = proxy.New(currentConfig)

// proxyBackendStatusFn заполняется в init; /backend использует кэш
// supervisor'а (F21), без синхронной пробы.
var proxyBackendStatusFn func(cfg *Config, backend string) string

// containerEnsureLitellmDBFn — шов для тестов.
var containerEnsureLitellmDBFn = container.EnsureLitellmDB

// litellmDBSpec — спека контейнера БД виртуальных ключей шлюза
// . Данные и пароль — под ~/.godpack-services/, рядом с
// litellm.yaml; пароль генерится при первом ensure (0600).
func litellmDBSpec() container.LitellmDBSpec {
	home, _ := os.UserHomeDir()
	svc := filepath.Join(home, ".godpack-services")
	return container.LitellmDBSpec{
		Volume:   filepath.Join(svc, "litellm-db"),
		PassFile: filepath.Join(svc, "litellm-db.pass"),
	}
}

// proxyUsesDB — у прокси в env есть DATABASE_URL: шлюзу нужна БД
// виртуальных ключей, ensure включается декларативно.
func proxyUsesDB(p config.ProxyConfig) bool {
	return p.Env["DATABASE_URL"] != ""
}

func init() {
	proxyMgr.Logf = func(format string, args ...any) { logDebug(format, args...) }
	//: fail-closed ensure БД перед (пере)спавном шлюза —
	// как egress-гейт для контейнерных сессий. Без DATABASE_URL в env
	// прокси БД не нужна и ничего не поднимается.
	proxyMgr.PreSpawn = func(name string, p config.ProxyConfig) error {
		if !proxyUsesDB(p) {
			return nil
		}
		if err := containerEnsureLitellmDBFn(litellmDBSpec()); err != nil {
			return fmt.Errorf("proxy %s: litellm-db: %w", name, err)
		}
		return nil
	}
	proxyBackendStatusFn = func(cfg *Config, backend string) string {
		name, mode := proxy.ProxyForBackendMode(cfg, backend)
		switch mode {
		case proxy.ModeGateway:
			st := proxyMgr.Status(name)
			pid := ""
			if st.PID > 0 {
				pid = fmt.Sprintf(", pid %d", st.PID)
			}
			return fmt.Sprintf("  via litellm: %s (%s%s)", name, st.State, pid)
		case proxy.ModeOrphan:
			return fmt.Sprintf("  ⚠️ loopback backend без прокси (orphan); проверьте proxies.*")
		default:
			if cfg != nil && len(cfg.Proxies) > 0 {
				return "  direct (без прокси)"
			}
			return ""
		}
	}
}

// proxyBackendForSession — backend сессии или default.
func proxyBackendForSession(cfg *Config, session string) string {
	if cfg == nil {
		return ""
	}
	if info := cfg.Sessions[session]; info != nil && info.Backend != "" {
		return info.Backend
	}
	return cfg.DefaultBackend
}

// proxyBackendForCwd — backend по cwd (детерминированный tie-break).
func proxyBackendForCwd(cfg *Config, cwd string) string {
	if cfg == nil {
		return ""
	}
	backend := cfg.DefaultBackend
	if m := sessions.FindByCwdDetailed(cfg, cwd); m.Found {
		if info := cfg.Sessions[m.Name]; info != nil && info.Backend != "" {
			backend = info.Backend
		}
	}
	return backend
}

// proxyEnsureBackend — Ensure для gateway-backend'а; direct — no-op.
func proxyEnsureBackend(backend string) error {
	if backend == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, mode, err := proxyMgr.EnsureBackend(ctx, backend)
	if err != nil {
		return fmt.Errorf("backend %q: %w", backend, err)
	}
	if mode == proxy.ModeOrphan {
		return fmt.Errorf("backend %q: loopback URL без настроенного прокси (orphan)", backend)
	}
	return nil
}

func proxyEnsureSession(cfg *Config, session string) error {
	return proxyEnsureBackend(proxyBackendForSession(cfg, session))
}

func proxyEnsureCwd(cfg *Config, cwd, session string) error {
	if session != "" {
		return proxyEnsureSession(cfg, session)
	}
	return proxyEnsureBackend(proxyBackendForCwd(cfg, cwd))
}

// proxyWiringConfig — шов для тестов doctor'а (checkProxies), чтобы не
// зависеть от глобального config store.
var proxyWiringConfig = currentConfig

// platformJobInfoFn — шов для тестов doctor'а/гейта:
// снимок launchd-job'а без обращения к боевому launchctl.
var platformJobInfoFn = platform.JobInfoOf

// checkProxies — doctor: mode/backend/proxy статусы без блокирующей пробы.
func checkProxies() bool {
	cfg := proxyWiringConfig()
	if cfg == nil || len(cfg.Proxies) == 0 {
		fmt.Println("proxies............ (none)")
		return true
	}
	fmt.Print("proxies............ ")
	var problems []string
	//: шлюзу с DATABASE_URL нужна БД виртуальных ключей.
	dbNeeded := false
	for _, p := range cfg.Proxies {
		if proxyUsesDB(p) {
			dbNeeded = true
			break
		}
	}
	if dbNeeded {
		if st := container.LitellmDBStatusOf(litellmDBSpec()); !st.Healthy {
			problems = append(problems, "litellm-db: "+st.Detail)
		}
	}
	for _, st := range proxyMgr.List() {
		if st.State == proxy.StateError {
			problems = append(problems, fmt.Sprintf("proxy %s: %s (%s)", st.Name, st.State, st.LastError))
		}
		if st.RestartNeeded {
			problems = append(problems, fmt.Sprintf("proxy %s: config changed, restart needed", st.Name))
		}
	}
	// п5: launchd-хирургия прокси — job в домене, exit code,
	// health-порт. Те же проверки — в гейте деплоя (check-proxy-jobs).
	problems = append(problems, proxyJobProblems()...)
	backends := make([]string, 0, len(cfg.Backends))
	for b := range cfg.Backends {
		backends = append(backends, b)
	}
	sort.Strings(backends)
	for _, b := range backends {
		name, mode := config.BackendProxyMode(cfg, b)
		switch mode {
		case config.BackendModeOrphan:
			problems = append(problems, fmt.Sprintf("backend %s: loopback URL без прокси (orphan)", b))
		case config.BackendModeGateway:
			st := proxyMgr.Status(name)
			if st.State == proxy.StateError {
				problems = append(problems, fmt.Sprintf("backend %s → %s: %s", b, name, st.LastError))
			}
		}
	}
	if len(problems) > 0 {
		fmt.Println("❌")
		for _, p := range problems {
			fmt.Println("  " + p)
		}
		return false
	}
	fmt.Println("✅")
	return true
}
