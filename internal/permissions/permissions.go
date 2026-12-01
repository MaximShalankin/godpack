// Package permissions — политика доступа godpack.
//
// Модель: session override → project policy → defaults.
//
//	Пины: safe разрешены по умолчанию, опасные — запрещены;
//
// deny побеждает allow; грант dangerous — явный список.
//
//	Агент: full по умолчанию (обратная совместимость),
//
// gated — явный выбор проекта/сессии.
//
//	Внешние: доступа нет, пока не выдан токен.
package permissions

import (
	"fmt"
	"strings"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/pins"
)

const (
	AutonomyFull  = "full"
	AutonomyGated = "gated"
)

// Decision — вердикт по пину.
type Decision struct {
	Allowed bool
	Reason  string
	Source  string // default | project | session
}

// Policy — вычисление политики по секции permissions.
type Policy struct {
	cfg config.PermissionsConfig
}

// New создаёт политику; nil/пустая секция даёт дефолты.
func New(cfg config.PermissionsConfig) *Policy {
	return &Policy{cfg: cfg}
}

// FromConfig — политика из конфига; nil cfg → дефолты.
func FromConfig(cfg *config.Config) *Policy {
	if cfg == nil {
		return New(config.PermissionsConfig{})
	}
	return New(cfg.Permissions)
}

// Allow — вердикт политики для контекста шины (pins.AuthRequest).
//
//	owner — полное доверие (OS-пользователь);
//	hook — доверенный локальный ingress (эмит событий);
//	addon — доверенный код, но политика проекта/сессии и опасные
//
// пины применяются;
//
//	external — сначала скоупы токена (проект + пины), затем политика.
func Allow(p *Policy, dangerous map[string]bool, req pins.AuthRequest) error {
	if p == nil {
		p = New(config.PermissionsConfig{})
	}
	if req.Principal.IsOwner() || req.Principal.Kind == pins.PrincipalHook {
		return nil
	}
	if !req.Principal.AllowsProject(req.Project) || !req.Principal.AllowsPin(req.Descriptor.ID) {
		return pins.ErrForbidden
	}
	if req.Action != pins.ActionCall {
		return nil // emit/subscribe — отдельная политика
	}
	if !p.AllowPin(req.Project, req.Session, req.Descriptor.ID, dangerous[req.Descriptor.ID]).Allowed {
		return pins.ErrForbidden
	}
	return nil
}

// Autonomy возвращает режим агента и источник (default/project/session).
// Неизвестное непустое значение трактуется как gated (fail closed);
// Validate сообщает об ошибке отдельно, чтобы конфиг можно было починить.
func (p *Policy) Autonomy(project, session string) (string, string) {
	mode, source := AutonomyFull, "default"
	proj, base, ok := p.projectPolicy(project)
	if !ok {
		return mode, source
	}
	if proj.Agent.Autonomy != "" {
		mode, source = normalizeAutonomy(proj.Agent.Autonomy), "project"
	}
	if sp, ok := proj.Sessions[session]; ok && sp.Agent.Autonomy != "" {
		mode, source = normalizeAutonomy(sp.Agent.Autonomy), "session"
	} else if base != "" {
		///P3: host-child наследует session-override mother.
		if sp, ok := proj.Sessions[base]; ok && sp.Agent.Autonomy != "" {
			mode, source = normalizeAutonomy(sp.Agent.Autonomy), "session"
		}
	}
	return mode, source
}

// projectPolicy — политика проекта с наследованием child→mother
// (/P3): `proj--iNNN` берёт политику `proj`, если своей нет.
// Возвращает base ("" если проект найден напрямую).
func (p *Policy) projectPolicy(project string) (config.ProjectPermissions, string, bool) {
	if proj, ok := p.cfg.Projects[project]; ok {
		return proj, "", true
	}
	base := instances.BaseSession(project)
	if base == "" {
		return config.ProjectPermissions{}, "", false
	}
	proj, ok := p.cfg.Projects[base]
	return proj, base, ok
}

func normalizeAutonomy(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case AutonomyFull:
		return AutonomyFull
	case AutonomyGated:
		return AutonomyGated
	default:
		return AutonomyGated // опечатка не должна включать full
	}
}

// AllowPin оценивает вызов/подписку на пин для проекта/сессии.
// dangerous=true для пинов из политики опасных (out.http.request и т.п.).
func (p *Policy) AllowPin(project, session, pinID string, dangerous bool) Decision {
	proj, base, ok := p.projectPolicy(project)
	if !ok {
		if dangerous {
			return Decision{Reason: "опасный пин не выдан проекту", Source: "default"}
		}
		return Decision{Allowed: true, Source: "default"}
	}
	sp, ok := proj.Sessions[session]
	if !ok && base != "" {
		sp = proj.Sessions[base] ///P3: host-child наследует override mother
	}
	// deny побеждает allow, сессия приоритетнее проекта.
	if contains(sp.Pins.Deny, pinID) {
		return Decision{Reason: "пин в deny сессии", Source: "session"}
	}
	if contains(proj.Pins.Deny, pinID) {
		return Decision{Reason: "пин в deny проекта", Source: "project"}
	}
	if dangerous {
		if contains(sp.Pins.Dangerous, pinID) {
			return Decision{Allowed: true, Source: "session"}
		}
		if contains(proj.Pins.Dangerous, pinID) {
			return Decision{Allowed: true, Source: "project"}
		}
		return Decision{Reason: "опасный пин не выдан", Source: "default"}
	}
	return Decision{Allowed: true, Source: "project"}
}

// Validate проверяет секцию permissions: enum автономии, формат id пинов,
// непустые ключи проектов/сессий. Сама политика при этом остаётся
// fail-closed (см. Autonomy), конфиг не роняет listener.
func Validate(cfg config.PermissionsConfig) error {
	for name, proj := range cfg.Projects {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("permissions: пустой ключ проекта")
		}
		where := fmt.Sprintf("project %q", name)
		if err := validateAgent(where, proj.Agent); err != nil {
			return err
		}
		if err := validatePins(where, proj.Pins); err != nil {
			return err
		}
		if err := validateTools(where, proj.Tools); err != nil {
			return err
		}
		for sname, sp := range proj.Sessions {
			if strings.TrimSpace(sname) == "" {
				return fmt.Errorf("permissions: %s: пустой ключ сессии", where)
			}
			sessionWhere := fmt.Sprintf("%s/session %q", where, sname)
			if err := validateAgent(sessionWhere, sp.Agent); err != nil {
				return err
			}
			if err := validatePins(sessionWhere, sp.Pins); err != nil {
				return err
			}
			if err := validateTools(sessionWhere, sp.Tools); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateAgent(where string, a config.AgentPermissions) error {
	switch strings.ToLower(strings.TrimSpace(a.Autonomy)) {
	case "", AutonomyFull, AutonomyGated:
	default:
		return fmt.Errorf("permissions: %s: autonomy=%q (ожидается full|gated)", where, a.Autonomy)
	}
	if a.TimeoutS < 0 {
		return fmt.Errorf("permissions: %s: timeout_s не может быть отрицательным", where)
	}
	return nil
}

func validatePins(where string, p config.PinPermissions) error {
	for _, id := range p.Deny {
		if !pins.ValidID(id) {
			return fmt.Errorf("permissions: %s: deny %q — неверный id пина", where, id)
		}
	}
	for _, id := range p.Dangerous {
		if !pins.ValidID(id) {
			return fmt.Errorf("permissions: %s: dangerous %q — неверный id пина", where, id)
		}
	}
	return nil
}

// validateTools — правила инструментов: пустой глобус —
// ошибка конфига (почти наверняка опечатка; молча игнорировать значит
// дать ложное ощущение защиты).
func validateTools(where string, t config.ToolPermissions) error {
	for list, globs := range map[string][]string{"allow": t.Allow, "deny": t.Deny, "warn": t.Warn} {
		for _, g := range globs {
			if strings.TrimSpace(g) == "" {
				return fmt.Errorf("permissions: %s: tools.%s: пустой глобус", where, list)
			}
		}
	}
	return nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
