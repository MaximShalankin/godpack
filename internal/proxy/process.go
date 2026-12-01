package proxy

// process.go — state, flock, spawn/adopt/stop, health и ownership-check
// для локальных API-шлюзов. R1–R18 P1-review учтены:
// валидация имён, per-proxy locks, strict adopt, stop/wait helper,
// process_command, managed_by, NO_PROXY, redaction.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	logRotateBytes = 5 << 20
	maxLastError   = 400

	managedByGodpack = "godpack"
	managedByManual  = "manual"
	managedByLaunchd = "launchd"
)

// persistedState — содержимое ~/.godpack-logs/proxies/<name>.json.
// Секретов нет: env в state не пишется.
type persistedState struct {
	PID            int       `json:"pid,omitempty"`
	StartedAt      time.Time `json:"started_at,omitempty"`
	Desired        string    `json:"desired,omitempty"` // running|stopped|error
	ConfigHash     string    `json:"config_hash,omitempty"`
	Managed        bool      `json:"managed,omitempty"`
	External       bool      `json:"external,omitempty"`
	ManagedBy      string    `json:"managed_by,omitempty"`
	ProcessCommand string    `json:"process_command,omitempty"`
	Restarts       int       `json:"restarts,omitempty"`
	Failures       int       `json:"failures,omitempty"`
	NextRetryAt    time.Time `json:"next_retry_at,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	LastOK         time.Time `json:"last_ok,omitempty"`
}

func statePath(name string) string {
	if !config.ValidProxyName(name) {
		return ""
	}
	return paths.LogsJoin("proxies", name+".json")
}

func lockPath(name string) string {
	if !config.ValidProxyName(name) {
		return ""
	}
	return filepath.Join(paths.RunDir(), "proxies", name+".lock")
}

func logPath(name string, p config.ProxyConfig) string {
	if !config.ValidProxyName(name) {
		return ""
	}
	if strings.TrimSpace(p.Log) != "" {
		lp := config.ExpandPath(strings.TrimSpace(p.Log))
		if filepath.IsAbs(lp) {
			return lp
		}
		return filepath.Join(paths.Home(), lp)
	}
	return paths.LogsJoin("proxies", name+".log")
}

func launchdLogPath(name string) string {
	if !config.ValidProxyName(name) {
		return ""
	}
	return paths.LogsJoin(name + "-launchd.log")
}

func ensureProxyDirs() error {
	if err := os.MkdirAll(paths.LogsJoin("proxies"), 0700); err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(paths.RunDir(), "proxies"), 0700)
}

func stateNames() []string {
	entries, err := os.ReadDir(paths.LogsJoin("proxies"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		if config.ValidProxyName(name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func readState(name string) persistedState {
	var ps persistedState
	path := statePath(name)
	if path == "" {
		return ps
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ps
	}
	_ = json.Unmarshal(data, &ps)
	return ps
}

func writeState(name string, ps persistedState) error {
	path := statePath(name)
	if path == "" {
		return fmt.Errorf("недопустимое имя прокси %q", name)
	}
	if err := ensureProxyDirs(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func withLock(name string, fn func() error) error {
	lp := lockPath(name)
	if lp == "" {
		return fmt.Errorf("недопустимое имя прокси %q", name)
	}
	if err := ensureProxyDirs(); err != nil {
		return err
	}
	f, err := os.OpenFile(lp, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// configHash — только поля, влияющие на процесс; пути резолвятся, чтобы
// ~/bin/x и /Users/.../x не давали разный hash.
func configHash(name string, p config.ProxyConfig) string {
	type input struct {
		Command   string            `json:"command"`
		Args      []string          `json:"args,omitempty"`
		Env       map[string]string `json:"env,omitempty"`
		Dir       string            `json:"dir,omitempty"`
		HealthURL string            `json:"health_url,omitempty"`
		Log       string            `json:"log,omitempty"`
	}
	cmd := config.ExpandPath(p.Command)
	args := make([]string, len(p.Args))
	for i, a := range p.Args {
		args[i] = config.ExpandPath(a)
	}
	log := ""
	if strings.TrimSpace(p.Log) != "" {
		log = logPath(name, p)
	}
	data, _ := json.Marshal(input{
		Command: cmd, Args: args, Env: p.Env,
		Dir: config.ExpandPath(p.Dir), HealthURL: strings.TrimSpace(p.HealthURL), Log: log,
	})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HTTPProbe — health-проба: GET, 2xx.
func HTTPProbe(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("health: HTTP %d", resp.StatusCode)
	}
	return nil
}

func (m *Manager) ensureLocked(ctx context.Context, name string) (Status, error) {
	cfg := m.config()
	if cfg == nil {
		return Status{Name: name}, fmt.Errorf("конфиг не загружен")
	}
	if !config.ValidProxyName(name) {
		return Status{Name: name}, fmt.Errorf("недопустимое имя прокси %q", name)
	}
	p, ok := cfg.Proxies[name]
	if !ok {
		return Status{Name: name}, fmt.Errorf("proxy %q не настроен", name)
	}
	var runErr error
	lockErr := withLock(name, func() error {
		if c := m.config(); c != nil {
			cfg = c
			if pp, ok := c.Proxies[name]; ok {
				p = pp
			}
		}
		hurl, err := healthURL(cfg, name, p)
		if err != nil {
			runErr = err
			m.recordError(name, p, err)
			return err
		}
		if err := m.probe(ctx, hurl); err == nil {
			ps := readState(name)
			// Чужого владельца (manual/launchd) не рестартим: только помечаем.
			if ps.ConfigHash != "" && ps.ConfigHash != configHash(name, p) &&
				p.RestartOnConfigChange && ps.ManagedBy != managedByManual && ps.ManagedBy != managedByLaunchd {
				if err := stopProcess(ps.PID, ps.ProcessCommand, p); err != nil {
					runErr = err
					m.recordError(name, p, err)
					return err
				}
				runErr = m.spawnLocked(ctx, name, p, hurl)
				return runErr
			}
			runErr = m.adoptLocked(name, p)
			return runErr
		}
		if dialOK(hurl) {
			// Порт отвечает, но health нет. Если это наш же экземпляр
			// (state знает pid и команда подтверждена) — он завис/медленный:
			// перезапускаем, а не отказываемся навсегда «порт занят»
			// (bookworm, b0cec742). Чужого владельца
			// (manual/launchd) не трогаем.
			if ps := readState(name); ps.PID > 0 &&
				ps.ManagedBy != managedByManual && ps.ManagedBy != managedByLaunchd {
				cmd := ps.ProcessCommand
				if cmd == "" {
					cmd = commandForOwnership(p)
				}
				if ownsProcess(ps.PID, cmd) {
					if err := stopProcess(ps.PID, cmd, p); err != nil {
						runErr = fmt.Errorf("proxy %q: health не отвечает, зависший процесс не остановлен: %w", name, err)
						m.recordError(name, p, runErr)
						return runErr
					}
					ps.Desired = "running"
					ps.Managed = true
					ps.ManagedBy = managedByGodpack
					if err := writeState(name, ps); err != nil {
						runErr = err
						return err
					}
					m.markSeen(name)
					runErr = m.spawnLocked(ctx, name, p, hurl)
					return runErr
				}
			}
			runErr = fmt.Errorf("proxy %q: порт занят, health не отвечает (%s)", name, hurl)
			m.recordError(name, p, runErr)
			return runErr
		}
		if p.EffectiveStart() == "manual" {
			runErr = fmt.Errorf("proxy %q: start=manual — поднимите вручную", name)
			m.recordError(name, p, runErr)
			return runErr
		}
		ps := readState(name)
		ps.Desired = "running"
		// Managed-намерение помечаем ДО спавна: иначе при падении на
		// pre-start шагах (buildCommand/openLog/PreSpawn) state остаётся
		// Managed=false и supervisor по guard'у «!ps.Managed» никогда не
		// ретраит упавший первый спавн (bookworm, e09bb371).
		ps.Managed = true
		ps.ManagedBy = managedByGodpack
		if err := writeState(name, ps); err != nil {
			runErr = err
			return err
		}
		// Попытку видели в этой жизни listener'а: при падении спавна
		// supervisor должен ретраить eager/lazy с backoff.
		m.markSeen(name)
		runErr = m.spawnLocked(ctx, name, p, hurl)
		return runErr
	})
	if runErr == nil && lockErr != nil {
		runErr = lockErr
	}
	if runErr != nil {
		m.logf("proxy %s: %v", name, runErr)
	} else {
		m.markSeen(name)
	}
	return m.statusLocked(name), runErr
}

func (m *Manager) adoptLocked(name string, p config.ProxyConfig) error {
	ps := readState(name)
	ps.Desired = "running"
	ps.LastOK = m.now()
	ps.Failures = 0
	ps.NextRetryAt = time.Time{}
	cmd := ps.ProcessCommand
	if cmd == "" {
		cmd = commandForOwnership(p)
	}

	owned := ps.PID > 0 && ownsProcess(ps.PID, cmd)
	switch {
	case owned:
		ps.ProcessCommand = cmd
		ps.External = false
		if ps.ManagedBy == "" {
			ps.ManagedBy = managedByGodpack
		}
		ps.Managed = ps.ManagedBy == managedByGodpack
	case p.EffectiveStart() == "manual":
		ps.PID = 0
		ps.Managed = false
		ps.External = true
		ps.ManagedBy = managedByManual
	case ps.ManagedBy == managedByLaunchd:
		// launchd-процесс может быть обёрткой; доверяем state/launchd.
		ps.Managed = false
		ps.External = true
	default:
		// Health отвечает, но процесс не наш — не подбираем чужой сервис.
		if ps.PID > 0 {
			return fmt.Errorf("proxy %q: порт обслуживает чужой процесс (pid %d), не прокси", name, ps.PID)
		}
		return fmt.Errorf("proxy %q: порт обслуживает чужой процесс (pid неизвестен)", name)
	}

	if ps.ConfigHash != "" && ps.ConfigHash != configHash(name, p) {
		ps.LastError = "config changed: restart needed"
	} else {
		ps.ConfigHash = configHash(name, p)
		ps.LastError = ""
	}
	return writeState(name, ps)
}

func (m *Manager) spawnLocked(ctx context.Context, name string, p config.ProxyConfig, hurl string) error {
	if m.PreSpawn != nil {
		if err := m.PreSpawn(name, p); err != nil {
			m.recordError(name, p, err)
			return err
		}
	}
	cmdPath, args, dir, err := buildCommand(p)
	if err != nil {
		m.recordError(name, p, err)
		return err
	}
	logFile, err := openLog(name, p)
	if err != nil {
		m.recordError(name, p, err)
		return err
	}
	defer logFile.Close()

	ps := readState(name)
	ps.PID = 0
	ps.StartedAt = m.now()
	ps.Managed = true
	ps.External = false
	ps.ManagedBy = managedByGodpack
	ps.ProcessCommand = cmdPath
	ps.ConfigHash = configHash(name, p)
	ps.LastError = ""
	ps.Desired = "running"
	if err := writeState(name, ps); err != nil {
		return err
	}

	cmd := exec.Command(cmdPath, args...)
	cmd.Dir = dir
	cmd.Env = proxyEnv(p)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		m.recordError(name, p, fmt.Errorf("spawn %s: %w", cmdPath, err))
		return err
	}
	pid := cmd.Process.Pid
	// Reap the child when it exits: Release leaves a zombie for a
	// long-lived listener, and kill(pid, 0) would keep reporting alive.
	go func() { _ = cmd.Wait() }()

	ps.PID = pid
	ps.StartedAt = m.now()
	if err := writeState(name, ps); err != nil {
		_ = stopProcessFn(pid, cmdPath, p)
		return err
	}

	deadline := time.Now().Add(p.EffectiveStartTimeout())
	for {
		if err := m.probe(ctx, hurl); err == nil {
			ps.LastOK = m.now()
			ps.LastError = ""
			ps.Failures = 0
			ps.NextRetryAt = time.Time{}
			return writeState(name, ps)
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			stopErr := stopProcessFn(pid, cmdPath, p)
			tail := redact(tailFile(logPath(name, p), maxLastError), p.Env)
			err := fmt.Errorf("proxy %q: health не поднялся за %s%s", name, p.EffectiveStartTimeout(), suffix(tail))
			if stopErr != nil {
				err = fmt.Errorf("%v; процесс не остановлен: %v", err, stopErr)
				ps.LastError = redact(clip(err.Error(), maxLastError), p.Env)
				ps.Desired = "error"
				// Failure учитываем так же, как в recordError: иначе
				// эта ветка обходит счётчик/backoff (bookworm,
				// 046fdfb9).
				ps.Failures++
				ps.NextRetryAt = m.now().Add(backoffDelay(ps.Failures))
				_ = writeState(name, ps)
				return err
			}
			m.recordError(name, p, err)
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Швы RunForeground для тестов: syscall.Exec заменяет процесс и в тестах
// недопустим; chdir отделён, чтобы не менять cwd тестового процесса.
var (
	execForeground  = syscall.Exec
	chdirForeground = os.Chdir
	// stopProcessFn — шов остановки в spawnLocked (: ветка
	// «health не поднялся + stop не удался» иначе недостижима в тестах).
	stopProcessFn = stopProcess
)

// RunForeground — режим launchd (P5): записать state как launchd-процесс
// и exec'нуть команду. PID сохраняется, launchd KeepAlive следит за ним.
func (m *Manager) RunForeground(name string) error {
	cfg := m.config()
	if cfg == nil {
		return fmt.Errorf("конфиг не загружен")
	}
	if !config.ValidProxyName(name) {
		return fmt.Errorf("недопустимое имя прокси %q", name)
	}
	p, ok := cfg.Proxies[name]
	if !ok {
		return fmt.Errorf("proxy %q не настроен", name)
	}
	if m.PreSpawn != nil {
		if err := m.PreSpawn(name, p); err != nil {
			m.recordError(name, p, err)
			return err
		}
	}
	cmdPath, args, dir, err := buildCommand(p)
	if err != nil {
		return err
	}
	env := proxyEnv(p)
	ps := readState(name)
	ps.PID = os.Getpid()
	ps.StartedAt = m.now()
	ps.Desired = "running"
	ps.Managed = false
	ps.External = false
	ps.ManagedBy = managedByLaunchd
	ps.ProcessCommand = cmdPath
	ps.ConfigHash = configHash(name, p)
	ps.LastError = ""
	ps.Failures = 0
	ps.NextRetryAt = time.Time{}
	if err := writeState(name, ps); err != nil {
		return err
	}
	if err := chdirForeground(dir); err != nil {
		return fmt.Errorf("chdir %q: %w", dir, err)
	}
	if err := execForeground(cmdPath, append([]string{cmdPath}, args...), env); err != nil {
		return fmt.Errorf("exec %s: %w", cmdPath, err)
	}
	return nil
}

// Stop — погасить прокси. Внешний/неизвестный процесс требует force и
// ownership-check; «успешный no-op» для живого внешнего запрещён.
func (m *Manager) Stop(name string, force bool) error {
	if !config.ValidProxyName(name) {
		return fmt.Errorf("недопустимое имя прокси %q", name)
	}
	l := m.proxyLock(name)
	l.Lock()
	defer l.Unlock()

	cfg := m.config()
	var p config.ProxyConfig
	configured := false
	if cfg != nil {
		p, configured = cfg.Proxies[name]
	}
	ps := readState(name)
	if !configured && ps.PID == 0 {
		return fmt.Errorf("proxy %q не настроен и state пуст", name)
	}
	cmd := ps.ProcessCommand
	if cmd == "" && configured {
		cmd = commandForOwnership(p)
	}
	return withLock(name, func() error {
		ps := readState(name)
		cmd := ps.ProcessCommand
		if cmd == "" && configured {
			cmd = commandForOwnership(p)
		}
		if ps.PID <= 0 {
			if ps.External {
				return fmt.Errorf("proxy %q: внешний процесс, pid неизвестен — остановите вручную", name)
			}
			ps.Desired = "stopped"
			ps.Managed = false
			ps.External = false
			ps.ManagedBy = ""
			ps.ConfigHash = ""
			ps.LastError = ""
			return writeState(name, ps)
		}
		if ps.ManagedBy == managedByLaunchd && !force {
			// kickstart -k РЕСТАРТИТ, а не останавливает — неверный совет
			// (bookworm, 6f80df77). Проверка после PID<=0:
			// мёртвый launchd-state чистится выше без отказа.
			return fmt.Errorf("proxy %q управляется launchd; остановка — launchctl bootout gui/$UID/com.godpack.%s (или --force: процесс будет остановлен, но KeepAlive может поднять его снова)", name, name)
		}
		if ps.ManagedBy == managedByLaunchd {
			m.logf("proxy %s: --force по launchd-процессу %d; KeepAlive может поднять его снова", name, ps.PID)
		}
		if (ps.External || !ps.Managed) && !force {
			return fmt.Errorf("proxy %q: внешний процесс (pid %d), нужен --force", name, ps.PID)
		}
		if !ownsProcess(ps.PID, cmd) {
			return fmt.Errorf("proxy %q: pid %d не подтверждён как процесс прокси; сигналы не посланы", name, ps.PID)
		}
		ps.Desired = "stopped"
		if err := writeState(name, ps); err != nil {
			return err
		}
		if err := stopProcess(ps.PID, cmd, p); err != nil {
			ps.LastError = redact(clip(err.Error(), maxLastError), p.Env)
			_ = writeState(name, ps)
			return err
		}
		ps.PID = 0
		ps.Managed = false
		ps.External = false
		ps.ManagedBy = ""
		ps.ConfigHash = ""
		ps.LastError = ""
		return writeState(name, ps)
	})
}

// stopProcess — SIGTERM → wait stop_timeout → SIGKILL → verify.
func stopProcess(pid int, command string, p config.ProxyConfig) error {
	if pid <= 0 || !processAlive(pid) {
		return nil // уже мёртв — остановка успешна
	}
	if command != "" && !ownsProcess(pid, command) {
		return fmt.Errorf("pid %d не принадлежит прокси", pid)
	}
	killGroup(pid, syscall.SIGTERM)
	deadline := time.Now().Add(p.EffectiveStopTimeout())
	for processAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if processAlive(pid) {
		killGroup(pid, syscall.SIGKILL)
		deadline = time.Now().Add(2 * time.Second)
		for processAlive(pid) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if processAlive(pid) {
		return fmt.Errorf("процесс %d не умер после SIGKILL", pid)
	}
	return nil
}

func (m *Manager) recordError(name string, p config.ProxyConfig, err error) {
	if err == nil {
		return
	}
	ps := readState(name)
	ps.LastError = redact(clip(err.Error(), maxLastError), p.Env)
	if ps.Desired == "" {
		ps.Desired = "error"
	}
	ps.Failures++
	ps.NextRetryAt = m.now().Add(backoffDelay(ps.Failures))
	if werr := writeState(name, ps); werr != nil {
		m.logf("proxy %s: state write: %v", name, werr)
	}
}

func (m *Manager) logf(format string, args ...any) {
	if m.Logf != nil {
		m.Logf(format, args...)
	}
}

// --- spawn helpers ---

func commandForOwnership(p config.ProxyConfig) string {
	if cmd, _, _, err := buildCommand(p); err == nil {
		return cmd
	}
	return config.ExpandPath(p.Command)
}

func buildCommand(p config.ProxyConfig) (string, []string, string, error) {
	dir := config.ExpandPath(p.Dir)
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = home
	}
	cmdPath := config.ExpandPath(p.Command)
	if strings.ContainsRune(cmdPath, os.PathSeparator) {
		if !filepath.IsAbs(cmdPath) {
			cmdPath = filepath.Join(dir, cmdPath)
		}
		if _, err := os.Stat(cmdPath); err != nil {
			return "", nil, "", fmt.Errorf("command %q: %w", cmdPath, err)
		}
	} else {
		path, err := exec.LookPath(cmdPath)
		if err != nil {
			return "", nil, "", fmt.Errorf("command %q не найден в PATH", cmdPath)
		}
		cmdPath = path
	}
	args := make([]string, len(p.Args))
	for i, a := range p.Args {
		args[i] = config.ExpandPath(a)
	}
	return cmdPath, args, dir, nil
}

func proxyEnv(p config.ProxyConfig) []string {
	allow := []string{
		"HOME", "PATH", "TMPDIR", "LANG", "LC_ALL",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE",
		"SSL_CERT_DIR", "REQUESTS_CA_BUNDLE",
	}
	vals := map[string]string{}
	for _, k := range allow {
		if v, ok := os.LookupEnv(k); ok {
			vals[k] = v
		}
	}
	if vals["PATH"] == "" {
		vals["PATH"] = "/usr/bin:/bin:/usr/sbin:/sbin"
	}
	noProxy := vals["NO_PROXY"]
	for _, h := range []string{"127.0.0.1", "localhost", "::1"} {
		if !strings.Contains(noProxy, h) {
			if noProxy != "" {
				noProxy += ","
			}
			noProxy += h
		}
	}
	vals["NO_PROXY"] = noProxy
	vals["no_proxy"] = noProxy
	for k, v := range p.Env {
		vals[k] = v
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"="+vals[k])
	}
	return env
}

func openLog(name string, p config.ProxyConfig) (*os.File, error) {
	path := logPath(name, p)
	if path == "" {
		return nil, fmt.Errorf("недопустимое имя прокси %q", name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	rotateLog(path)
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
}

func rotateLog(path string) {
	st, err := os.Stat(path)
	if err != nil || st.Size() < logRotateBytes {
		return
	}
	_ = os.Remove(path + ".1")
	_ = os.Rename(path, path+".1")
}

func tailFile(path string, n int) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	start := st.Size() - int64(n)
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, 0); err != nil {
		return ""
	}
	buf := make([]byte, st.Size()-start)
	_, _ = f.Read(buf)
	return string(buf)
}

func clip(s string, n int) string {
	s = strings.NewReplacer("\n", " ", "\r", " ").Replace(strings.TrimSpace(s))
	if len(s) > n {
		s = "…" + s[len(s)-n:]
	}
	return s
}

func suffix(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return " (" + s + ")"
}

// redact маскирует значения секретов из env прокси.
func redact(s string, env map[string]string) string {
	vals := make([]string, 0, len(env))
	for _, v := range env {
		if len(v) >= 4 {
			vals = append(vals, v)
		}
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	for _, v := range vals {
		s = strings.ReplaceAll(s, v, "***")
	}
	return s
}

func dialOK(rawurl string) bool {
	u, err := url.Parse(rawurl)
	if err != nil || u.Host == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", u.Host, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err != nil && err != syscall.EPERM {
		return false
	}
	// Zombie (ещё не reap'нутый child) не считается живым.
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "stat=").Output()
	if err == nil && strings.Contains(strings.ToUpper(string(out)), "Z") {
		return false
	}
	return true
}

// ownsProcess — pid живой и его command-line содержит точный путь
// команды (ps -ww, без substring). Для shebang-скриптов путь стоит
// argv[1] (argv[0] — интерпретатор), поэтому проверяем любой токен.
// Для относительной команды — basename argv[0] + pgid==pid.
func ownsProcess(pid int, command string) bool {
	if pid <= 0 || !processAlive(pid) {
		return false
	}
	out, err := exec.Command("ps", "-ww", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return false
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return false
	}
	wantPath := config.ExpandPath(command)
	if filepath.IsAbs(wantPath) {
		for _, tok := range fields {
			if tok == wantPath {
				return true
			}
		}
		return false
	}
	if filepath.Base(fields[0]) == wantPath {
		pgid, err := syscall.Getpgid(pid)
		return err == nil && pgid == pid
	}
	return false
}

func killGroup(pid int, sig syscall.Signal) {
	if pid <= 0 {
		return
	}
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		_ = syscall.Kill(-pid, sig)
		return
	}
	_ = syscall.Kill(pid, sig)
}
