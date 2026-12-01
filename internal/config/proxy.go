package config

// proxy.go — локальные API-шлюзы: нормализация origin,
// имена, дефолты и warn-only валидация. Жизненный цикл процессов —
// internal/proxy.

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

var proxyNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidProxyName — имя прокси попадает в имена файлов state/log/lock.
func ValidProxyName(name string) bool { return proxyNameRe.MatchString(name) }

// EffectiveStart — режим старта: lazy (default), eager, manual.
func (p ProxyConfig) EffectiveStart() string {
	switch p.Start {
	case "eager", "manual":
		return p.Start
	default:
		return "lazy"
	}
}

// EffectiveRestart — политика перезапуска: on-failure (default), never.
func (p ProxyConfig) EffectiveRestart() string {
	if p.Restart == "never" {
		return "never"
	}
	return "on-failure"
}

// EffectiveStartTimeout — ожидание health после spawn (1..600 s).
func (p ProxyConfig) EffectiveStartTimeout() time.Duration {
	return clampSeconds(p.StartTimeoutS, 30, 1, 600)
}

// EffectiveStopTimeout — ожидание SIGTERM перед SIGKILL (1..120 s).
func (p ProxyConfig) EffectiveStopTimeout() time.Duration {
	return clampSeconds(p.StopTimeoutS, 10, 1, 120)
}

func clampSeconds(v, def, min, max int) time.Duration {
	if v <= 0 {
		v = def
	}
	if v < min {
		v = min
	}
	if v > max {
		v = max
	}
	return time.Duration(v) * time.Second
}

// NormalizeOrigin — канонический origin URL для привязки backend↔proxy:
// scheme://host:port; путь/query/fragment отбрасываются, host — lower,
// localhost/loopback-IP канонизируются в 127.0.0.1, порт — из схемы.
func NormalizeOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("пустой URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("URL %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("URL %q: поддерживается http/https", raw)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", fmt.Errorf("URL %q: нет host", raw)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	} else if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		host = "127.0.0.1"
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if strings.Contains(host, ":") { // IPv6 literal
		host = "[" + host + "]"
	}
	return scheme + "://" + host + ":" + port, nil
}

// IsLoopbackURL — origin/URL указывает на loopback.
func IsLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// BackendMode — режим backend'а относительно шлюза.
type BackendMode string

const (
	BackendModeGateway BackendMode = "gateway"
	BackendModeDirect  BackendMode = "direct"
	BackendModeOrphan  BackendMode = "orphan"
)

// BackendProxyMode — чистая привязка backend→proxy (R8): явный список
// имеет глобальный приоритет, затем origin, затем orphan для loopback.
func BackendProxyMode(cfg *Config, backend string) (string, BackendMode) {
	if cfg == nil {
		return "", BackendModeDirect
	}
	env := cfg.Backends[backend]
	if len(env) == 0 || containsStr(cfg.ProxyDirect, backend) {
		return "", BackendModeDirect
	}
	base := strings.TrimSpace(env["ANTHROPIC_BASE_URL"])
	if base == "" {
		return "", BackendModeDirect
	}
	bo, err := NormalizeOrigin(base)
	if err != nil {
		return "", BackendModeDirect
	}
	for _, name := range ProxyNames(cfg) {
		p := cfg.Proxies[name]
		for _, b := range p.Backends {
			if b == backend {
				return name, BackendModeGateway
			}
		}
	}
	for _, name := range ProxyNames(cfg) {
		p := cfg.Proxies[name]
		if len(p.Backends) > 0 {
			continue
		}
		if origin, err := ProxyOrigin(cfg, name, p); err == nil && origin == bo {
			return name, BackendModeGateway
		}
	}
	if len(cfg.Proxies) > 0 && IsLoopbackURL(base) {
		return "", BackendModeOrphan
	}
	return "", BackendModeDirect
}

// ProxyOrigin — origin шлюза; без health_url explicit Backends не даёт
// origin (provider URL — не шлюз).
func ProxyOrigin(cfg *Config, name string, p ProxyConfig) (string, error) {
	if strings.TrimSpace(p.HealthURL) != "" {
		return NormalizeOrigin(p.HealthURL)
	}
	if len(p.Backends) > 0 {
		return "", fmt.Errorf("proxy %q: health_url обязателен для явного списка Backends", name)
	}
	return "", fmt.Errorf("proxy %q: нет health_url — привязка по origin невозможна", name)
}

// ProxyBoundBackends — backend'ы прокси: explicit-список или origin.
func ProxyBoundBackends(cfg *Config, name string, p ProxyConfig) []string {
	if len(p.Backends) > 0 {
		return append([]string(nil), p.Backends...)
	}
	if cfg == nil || strings.TrimSpace(p.HealthURL) == "" {
		return nil
	}
	origin, err := NormalizeOrigin(p.HealthURL)
	if err != nil {
		return nil
	}
	var out []string
	for backend, env := range cfg.Backends {
		base := strings.TrimSpace(env["ANTHROPIC_BASE_URL"])
		if base == "" {
			continue
		}
		if bo, err := NormalizeOrigin(base); err == nil && bo == origin {
			out = append(out, backend)
		}
	}
	sort.Strings(out)
	return out
}

// ProxyHealthURL — health-проба: только health_url (для explicit
// Backends дефолт из provider URL запрещён).
func ProxyHealthURL(name string, p ProxyConfig) (string, error) {
	if strings.TrimSpace(p.HealthURL) != "" {
		return strings.TrimSpace(p.HealthURL), nil
	}
	return "", fmt.Errorf("proxy %q: health_url обязателен", name)
}

// ProxyNames — имена прокси в детерминированном порядке; общий helper
// для config/proxy/doctor (K7).
func ProxyNames(cfg *Config) []string {
	if cfg == nil {
		return nil
	}
	names := make([]string, 0, len(cfg.Proxies))
	for name := range cfg.Proxies {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Validate — warn-only проверки одного прокси.
func (p ProxyConfig) Validate(name string) []string {
	var w []string
	add := func(format string, args ...any) {
		w = append(w, fmt.Sprintf("proxies.%s: %s", name, fmt.Sprintf(format, args...)))
	}
	if !ValidProxyName(name) {
		add("имя должно соответствовать [a-z0-9][a-z0-9_-]{0,63}")
	}
	if strings.TrimSpace(p.Command) == "" {
		add("пустой command")
	}
	switch p.Start {
	case "", "lazy", "eager", "manual":
	default:
		add("start=%q: допустимо lazy|eager|manual", p.Start)
	}
	switch p.Restart {
	case "", "on-failure", "never":
	default:
		add("restart=%q: допустимо on-failure|never", p.Restart)
	}
	if p.HealthURL != "" {
		if _, err := NormalizeOrigin(p.HealthURL); err != nil {
			add("health_url: %v", err)
		} else if !IsLoopbackURL(p.HealthURL) {
			add("health_url не loopback — прокси будет доступен из сети")
		}
	}
	if p.HealthURL == "" && len(p.Backends) == 0 {
		add("нет health_url и backends — привязка backend'ов по URL невозможна")
	}
	if p.HealthURL == "" && len(p.Backends) > 0 {
		add("health_url обязателен для явного списка Backends — origin шлюза не выводится из provider URL")
	}
	return w
}

// ValidateProxies — warn-only проверки всей секции: имена, дубли
// origin, ссылки на несуществующие backend'ы.
func ValidateProxies(cfg *Config) []string {
	if cfg == nil || len(cfg.Proxies) == 0 {
		return nil
	}
	var warnings []string
	origins := map[string][]string{}
	for name, p := range cfg.Proxies {
		warnings = append(warnings, p.Validate(name)...)
		for _, b := range p.Backends {
			if _, ok := cfg.Backends[b]; !ok {
				warnings = append(warnings,
					fmt.Sprintf("proxies.%s: backends содержит %q — нет в backends", name, b))
			}
		}
		if p.HealthURL != "" {
			if origin, err := NormalizeOrigin(p.HealthURL); err == nil {
				origins[origin] = append(origins[origin], name)
			}
		}
	}
	for origin, names := range origins {
		if len(names) > 1 {
			warnings = append(warnings,
				fmt.Sprintf("proxies: origin %s у нескольких прокси: %s", origin, strings.Join(names, ", ")))
		}
	}
	// Явный direct-маркер должен ссылаться на существующий backend.
	for _, b := range cfg.ProxyDirect {
		if _, ok := cfg.Backends[b]; !ok {
			warnings = append(warnings,
				fmt.Sprintf("proxy_direct_backends: %q нет в backends", b))
		}
	}
	// Дубли backend→proxy: explicit-списки и origin-привязки.
	bindings := map[string][]string{}
	for name, p := range cfg.Proxies {
		for _, b := range p.Backends {
			bindings[b] = append(bindings[b], name+" (explicit)")
		}
		if len(p.Backends) > 0 || p.HealthURL == "" {
			continue
		}
		origin, err := NormalizeOrigin(p.HealthURL)
		if err != nil {
			continue
		}
		for backend, env := range cfg.Backends {
			base := strings.TrimSpace(env["ANTHROPIC_BASE_URL"])
			if base == "" {
				continue
			}
			if bo, err := NormalizeOrigin(base); err == nil && bo == origin {
				bindings[backend] = append(bindings[backend], name)
			}
		}
	}
	for backend, names := range bindings {
		if len(names) > 1 {
			warnings = append(warnings,
				fmt.Sprintf("backends.%s привязан к нескольким прокси: %s", backend, strings.Join(names, ", ")))
		}
	}
	return warnings
}
