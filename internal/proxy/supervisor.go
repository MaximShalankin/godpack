package proxy

// supervisor.go — надзор за шлюзами: eager-старт и
// периодический health с backoff. Stop/desired=stopped уважается;
// config_hash-рестарт по умолчанию ручной (F20). R1/R2: flock и
// «рестарт только виденного в этой жизни listener'а».

import (
	"context"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
)

// StartEager — поднять все прокси с start=eager. Ошибки логируются,
// listener не падает. manual не трогаем.
func (m *Manager) StartEager(ctx context.Context) {
	cfg := m.config()
	if cfg == nil {
		return
	}
	for _, name := range config.ProxyNames(cfg) {
		p := cfg.Proxies[name]
		if p.EffectiveStart() != "eager" {
			continue
		}
		if !config.ValidProxyName(name) {
			continue
		}
		if _, err := m.Ensure(ctx, name); err != nil {
			m.logf("proxy %s eager: %v", name, err)
		}
	}
}

// Supervise — блокирующий цикл надзора (горутина listener'а).
func (m *Manager) Supervise(ctx context.Context) {
	tick := m.Tick
	if tick <= 0 {
		tick = 5 * time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	m.logf("proxy supervisor started (tick=%s)", tick)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.tick(ctx)
		}
	}
}

func (m *Manager) tick(ctx context.Context) {
	cfg := m.config()
	if cfg == nil {
		return
	}
	for _, name := range config.ProxyNames(cfg) {
		if !config.ValidProxyName(name) {
			continue
		}
		m.tickOne(ctx, name, cfg.Proxies[name])
	}
}

func (m *Manager) tickOne(ctx context.Context, name string, p config.ProxyConfig) {
	l := m.proxyLock(name)
	l.Lock()
	defer l.Unlock()

	// R1: supervisor под тем же межпроцессным flock, что Ensure/Stop.
	if err := withLock(name, func() error {
		return m.tickLocked(ctx, name, p)
	}); err != nil {
		m.logf("proxy %s supervisor: %v", name, err)
	}
}

func (m *Manager) tickLocked(ctx context.Context, name string, p config.ProxyConfig) error {
	ps := readState(name)
	if ps.Desired != "running" || !ps.Managed {
		return nil
	}
	switch ps.ManagedBy {
	case managedByManual, managedByLaunchd:
		return nil // ручной/launchd — только наблюдаем
	}
	cfg := m.config()
	if cfg == nil {
		return nil
	}
	hurl, err := healthURL(cfg, name, p)
	if err != nil {
		return nil
	}
	now := m.now()

	if err := m.probe(ctx, hurl); err == nil {
		m.markSeen(name)
		hashChanged := ps.ConfigHash != "" && ps.ConfigHash != configHash(name, p)
		if hashChanged && p.RestartOnConfigChange {
			if err := stopProcess(ps.PID, ps.ProcessCommand, p); err != nil {
				return err
			}
			return m.spawnLocked(ctx, name, p, hurl)
		}
		if ps.Failures != 0 || !ps.NextRetryAt.IsZero() || ps.LastError != "" || hashChanged {
			ps.Failures = 0
			ps.NextRetryAt = time.Time{}
			ps.LastError = ""
			ps.LastOK = now
			// hash не обновляем: при manual-рестарте статус покажет restart_needed.
			return writeState(name, ps)
		}
		if ps.LastOK.IsZero() || now.Sub(ps.LastOK) > time.Minute {
			ps.LastOK = now
			return writeState(name, ps)
		}
		return nil
	}

	// R2: не воскрешаем stale-state после ребута и не поднимаем lazy.
	if !m.isSeen(name) {
		return nil
	}
	if p.EffectiveRestart() == "never" {
		ps.LastError = "health failed; restart=never"
		return writeState(name, ps)
	}
	if ps.Failures >= 5 {
		ps.Desired = "error"
		ps.LastError = "5 неудачных перезапусков; нужен ручной start"
		return writeState(name, ps)
	}
	if !ps.NextRetryAt.IsZero() && now.Before(ps.NextRetryAt) {
		return nil
	}

	// Не плодим второй процесс: гасим принадлежащий нам экземпляр.
	if ps.PID > 0 {
		if err := stopProcess(ps.PID, ps.ProcessCommand, p); err != nil {
			ps.LastError = redact(clip(err.Error(), maxLastError), p.Env)
			ps.Failures++
			ps.NextRetryAt = now.Add(backoffDelay(ps.Failures))
			if ps.Failures >= 5 {
				ps.Desired = "error"
				ps.LastError = "не удалось остановить процесс 5 раз; нужен ручной разбор"
			}
			return writeState(name, ps)
		}
	}
	ps.Failures++
	ps.Restarts++
	ps.NextRetryAt = now.Add(backoffDelay(ps.Failures))
	if err := writeState(name, ps); err != nil {
		return err
	}
	return m.spawnLocked(ctx, name, p, hurl)
}

// backoffDelay — 1, 2, 5, 30 s по числу подряд неудач.
func backoffDelay(failures int) time.Duration {
	switch {
	case failures <= 1:
		return time.Second
	case failures == 2:
		return 2 * time.Second
	case failures == 3:
		return 5 * time.Second
	default:
		return 30 * time.Second
	}
}
