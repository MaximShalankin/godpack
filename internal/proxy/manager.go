package proxy

// manager.go — локальные API-шлюзы: привязка backend↔proxy
// по origin, статус и публичный API менеджера. Жизненный цикл процесса —
// process.go, надзор — supervisor.go.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
)

// State — наблюдаемое состояние прокси.
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateExternal State = "external"
	StateError    State = "error"
)

// Mode — режим backend'а относительно шлюза;
// алиас config.BackendMode, чтобы doctor и воркеры аддонов использовали
// ту же чистую привязку.
type Mode = config.BackendMode

const (
	ModeGateway = config.BackendModeGateway
	ModeDirect  = config.BackendModeDirect
	ModeOrphan  = config.BackendModeOrphan
)

// Status — снимок состояния прокси для CLI/doctor/UI.
type Status struct {
	Name           string    `json:"name"`
	State          State     `json:"state"`
	PID            int       `json:"pid,omitempty"`
	ProcessCommand string    `json:"process_command,omitempty"`
	Since          time.Time `json:"since,omitempty"`
	Restarts       int       `json:"restarts,omitempty"`
	Desired        string    `json:"desired,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	LastOK         time.Time `json:"last_ok,omitempty"`
	RestartNeeded  bool      `json:"restart_needed,omitempty"`
	Managed        bool      `json:"managed,omitempty"`
	External       bool      `json:"external,omitempty"`
	ManagedBy      string    `json:"managed_by,omitempty"`
	Failures       int       `json:"failures,omitempty"`
	NextRetryAt    time.Time `json:"next_retry_at,omitempty"`
	Backends       []string  `json:"backends,omitempty"`
}

// Manager — менеджер локальных шлюзов. Config — провайдер свежего
// конфига (store/listener); поля Probe/Now/Tick подменяются в тестах.
type Manager struct {
	Config func() *config.Config
	Logf   func(format string, args ...any)
	Probe  func(ctx context.Context, url string) error
	Now    func() time.Time
	Tick   time.Duration
	// PreSpawn — шов перед спавном процесса прокси (: ensure
	// БД виртуальных ключей для litellm, когда в env есть DATABASE_URL).
	// Ошибка = спавн отменяется (fail-closed). nil — без проверок.
	PreSpawn func(name string, p config.ProxyConfig) error

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex

	seenMu sync.Mutex
	seen   map[string]bool // видели здоровым/поднимали в этой жизни менеджера
}

// New — менеджер с боевыми дефолтами.
func New(cfg func() *config.Config) *Manager {
	return &Manager{
		Config: cfg,
		Logf:   func(string, ...any) {},
		Probe:  HTTPProbe,
		Now:    time.Now,
		Tick:   5 * time.Second,
		locks:  map[string]*sync.Mutex{},
		seen:   map[string]bool{},
	}
}

// ProxyForBackendMode — режим backend'а и имя прокси.
func ProxyForBackendMode(cfg *config.Config, backend string) (string, Mode) {
	return config.BackendProxyMode(cfg, backend)
}

// EnsureBackend — поднять прокси для backend'а. Mode=direct — не ошибка;
// orphan — конфиг рассинхронизирован.
func (m *Manager) EnsureBackend(ctx context.Context, backend string) (Status, Mode, error) {
	cfg := m.config()
	name, mode := ProxyForBackendMode(cfg, backend)
	switch mode {
	case ModeGateway:
		st, err := m.Ensure(ctx, name)
		return st, mode, err
	case ModeOrphan:
		return Status{Name: backend}, mode, fmt.Errorf(
			"backend %q смотрит в loopback, но прокси для него не настроен (orphan)", backend)
	default:
		return Status{Name: backend}, mode, nil
	}
}

// Ensure — поднять прокси или подобрать живой. Ошибка, если порт занят
// чужим процессом, start=manual или health не поднялся.
func (m *Manager) Ensure(ctx context.Context, name string) (Status, error) {
	l := m.proxyLock(name)
	l.Lock()
	defer l.Unlock()
	return m.ensureLocked(ctx, name)
}

// Status — кэшированный снимок из state-файла (без health-пробы).
func (m *Manager) Status(name string) Status {
	return m.statusLocked(name)
}

// Check — обновлённый статус с health-пробой (для CLI/doctor).
func (m *Manager) Check(ctx context.Context, name string) (Status, error) {
	st := m.Status(name)
	cfg := m.config()
	if cfg == nil {
		return st, fmt.Errorf("конфиг не загружен")
	}
	p, ok := cfg.Proxies[name]
	if !ok {
		return st, fmt.Errorf("proxy %q не настроен", name)
	}
	hurl, err := healthURL(cfg, name, p)
	if err != nil {
		return st, err
	}
	if err := m.probe(ctx, hurl); err != nil {
		st.LastError = err.Error()
		if st.State == StateRunning || st.State == StateExternal {
			st.State = StateError
		}
		return st, fmt.Errorf("health: %w", err)
	}
	st.LastOK = m.now()
	m.markSeen(name)
	if st.State == StateStopped || st.State == StateError {
		st.State = StateRunning
		if !st.Managed {
			st.State = StateExternal
		}
	}
	return st, nil
}

// LogPath — путь лога прокси; "" для невалидного имени. Под launchd
// (RunForeground без редиректа) фактический лог — <name>-launchd.log.
func (m *Manager) LogPath(name string) string {
	if !config.ValidProxyName(name) {
		return ""
	}
	if cfg := m.config(); cfg != nil {
		if p, ok := cfg.Proxies[name]; ok {
			if strings.TrimSpace(p.Log) == "" && readState(name).ManagedBy == managedByLaunchd {
				return launchdLogPath(name)
			}
			return logPath(name, p)
		}
	}
	return logPath(name, config.ProxyConfig{})
}

// List — настроенные прокси в стабильном порядке.
func (m *Manager) List() []Status {
	cfg := m.config()
	if cfg == nil {
		return nil
	}
	out := make([]Status, 0, len(cfg.Proxies))
	for _, name := range config.ProxyNames(cfg) {
		if !config.ValidProxyName(name) {
			continue
		}
		out = append(out, m.Status(name))
	}
	return out
}

// ListAll — настроенные + оставшиеся state-файлы (orphans после удаления
// прокси из конфига, R17).
func (m *Manager) ListAll() []Status {
	seen := map[string]bool{}
	out := m.List()
	for _, st := range out {
		seen[st.Name] = true
	}
	for _, name := range stateNames() {
		if seen[name] || !config.ValidProxyName(name) {
			continue
		}
		out = append(out, m.Status(name))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Redact — маскирует секреты прокси в строке (для CLI/doctor).
func (m *Manager) Redact(name, s string) string {
	cfg := m.config()
	if cfg == nil {
		return s
	}
	p, ok := cfg.Proxies[name]
	if !ok {
		return s
	}
	return redact(s, p.Env)
}

// --- внутренние помощники ---

func (m *Manager) config() *config.Config {
	if m == nil || m.Config == nil {
		return nil
	}
	return m.Config()
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) probe(ctx context.Context, url string) error {
	if m.Probe != nil {
		return m.Probe(ctx, url)
	}
	return HTTPProbe(ctx, url)
}

func (m *Manager) proxyLock(name string) *sync.Mutex {
	m.locksMu.Lock()
	defer m.locksMu.Unlock()
	if m.locks == nil {
		m.locks = map[string]*sync.Mutex{}
	}
	l := m.locks[name]
	if l == nil {
		l = &sync.Mutex{}
		m.locks[name] = l
	}
	return l
}

func (m *Manager) markSeen(name string) {
	m.seenMu.Lock()
	defer m.seenMu.Unlock()
	if m.seen == nil {
		m.seen = map[string]bool{}
	}
	m.seen[name] = true
}

func (m *Manager) isSeen(name string) bool {
	m.seenMu.Lock()
	defer m.seenMu.Unlock()
	return m.seen[name]
}

func (m *Manager) statusLocked(name string) Status {
	if !config.ValidProxyName(name) {
		return Status{Name: name, State: StateStopped}
	}
	cfg := m.config()
	ps := readState(name)
	st := statusFromState(name, ps)
	if cfg != nil {
		if p, ok := cfg.Proxies[name]; ok {
			st.Backends = boundBackends(cfg, name, p)
			if ps.ConfigHash != "" && ps.ConfigHash != configHash(name, p) {
				st.RestartNeeded = true
			}
		}
	}
	if st.PID > 0 {
		cmd := ps.ProcessCommand
		if cmd == "" && cfg != nil {
			if p, ok := cfg.Proxies[name]; ok {
				cmd = commandForOwnership(p)
			}
		}
		if !ownsProcess(st.PID, cmd) {
			st.PID = 0
			st.Managed = false
			st.External = false
			if st.LastError == "" {
				st.LastError = "pid не принадлежит прокси"
			}
			if st.State != StateError {
				st.State = StateStopped
			}
		}
	}
	return st
}

func statusFromState(name string, ps persistedState) Status {
	st := Status{
		Name:           name,
		State:          StateStopped,
		PID:            ps.PID,
		ProcessCommand: ps.ProcessCommand,
		Since:          ps.StartedAt,
		Restarts:       ps.Restarts,
		Desired:        ps.Desired,
		LastError:      ps.LastError,
		LastOK:         ps.LastOK,
		Managed:        ps.Managed,
		External:       ps.External,
		ManagedBy:      ps.ManagedBy,
		Failures:       ps.Failures,
		NextRetryAt:    ps.NextRetryAt,
	}
	switch {
	case ps.PID > 0 && (ps.ManagedBy == "manual" || ps.ManagedBy == "launchd"):
		st.State = StateRunning
	case ps.PID > 0 && ps.Managed:
		st.State = StateRunning
	case ps.External:
		st.State = StateExternal
	case ps.PID > 0 && !ps.Managed:
		st.State = StateExternal
	case ps.Desired == "error":
		st.State = StateError
	case ps.Desired == "running" && ps.PID == 0:
		st.State = StateStopped
	}
	return st
}

func boundBackends(cfg *config.Config, name string, p config.ProxyConfig) []string {
	return config.ProxyBoundBackends(cfg, name, p)
}

func healthURL(cfg *config.Config, name string, p config.ProxyConfig) (string, error) {
	return config.ProxyHealthURL(name, p)
}
