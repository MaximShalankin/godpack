package permissions

// manage.go — изменения политики доступа.
//
// Единый путь для CLI (`godpack access set|grant|revoke|deny|allow`) и
// web UI: Apply меняет секцию permissions, затем Validate. Запись в
// конфиг — снаружи (withConfigUpdate), audit — AppendAccessAudit.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// Действия Apply.
const (
	ActionSetAgent = "set_agent"
	ActionGrant    = "grant"
	ActionRevoke   = "revoke"
	ActionDeny     = "deny"
	ActionAllow    = "allow"
)

// Apply выполняет именованное изменение политики.
//
//	set_agent — autonomy (full|gated) и timeout_s для проекта/сессии;
//	grant — опасный пин разрешён (убирается из deny);
//	revoke — пин убран из грантов и deny;
//	deny — пин запрещён (убирается из грантов);
//	allow — пин убран из deny (гранты не трогаем).
func Apply(cfg *config.PermissionsConfig, action, project, session, pin, autonomy string, timeoutS int) error {
	project = strings.TrimSpace(project)
	session = strings.TrimSpace(session)
	if project == "" {
		return fmt.Errorf("permissions: project обязателен")
	}
	switch action {
	case ActionSetAgent:
		if autonomy != AutonomyFull && autonomy != AutonomyGated {
			return fmt.Errorf("permissions: agent=%q (ожидается full|gated)", autonomy)
		}
		if timeoutS < 0 {
			return fmt.Errorf("permissions: timeout_s не может быть отрицательным")
		}
		if session == "" {
			p := projectOf(cfg, project)
			p.Agent.Autonomy = autonomy
			p.Agent.TimeoutS = timeoutS
			setProject(cfg, project, p)
		} else {
			p := projectOf(cfg, project)
			s := sessionOf(p, session)
			s.Agent.Autonomy = autonomy
			s.Agent.TimeoutS = timeoutS
			setSession(&p, session, s)
			setProject(cfg, project, p)
		}
	case ActionGrant, ActionRevoke, ActionDeny, ActionAllow:
		if !pins.ValidID(pin) {
			return fmt.Errorf("permissions: неверный пин %q", pin)
		}
		if session == "" {
			p := projectOf(cfg, project)
			p.Pins = applyPinAction(p.Pins, action, pin)
			setProject(cfg, project, p)
		} else {
			p := projectOf(cfg, project)
			s := sessionOf(p, session)
			s.Pins = applyPinAction(s.Pins, action, pin)
			setSession(&p, session, s)
			setProject(cfg, project, p)
		}
	default:
		return fmt.Errorf("permissions: неизвестное действие %q", action)
	}
	return Validate(*cfg)
}

func applyPinAction(p config.PinPermissions, action, pin string) config.PinPermissions {
	switch action {
	case ActionGrant:
		p.Deny = removePin(p.Deny, pin)
		p.Dangerous = addPin(p.Dangerous, pin)
	case ActionRevoke:
		p.Deny = removePin(p.Deny, pin)
		p.Dangerous = removePin(p.Dangerous, pin)
	case ActionDeny:
		p.Dangerous = removePin(p.Dangerous, pin)
		p.Deny = addPin(p.Deny, pin)
	case ActionAllow:
		p.Deny = removePin(p.Deny, pin)
	}
	return p
}

func projectOf(cfg *config.PermissionsConfig, name string) config.ProjectPermissions {
	if cfg.Projects == nil {
		cfg.Projects = map[string]config.ProjectPermissions{}
	}
	return cfg.Projects[name]
}

func setProject(cfg *config.PermissionsConfig, name string, p config.ProjectPermissions) {
	if cfg.Projects == nil {
		cfg.Projects = map[string]config.ProjectPermissions{}
	}
	cfg.Projects[name] = p
}

func sessionOf(p config.ProjectPermissions, name string) config.SessionPermissions {
	if p.Sessions == nil {
		p.Sessions = map[string]config.SessionPermissions{}
	}
	return p.Sessions[name]
}

func setSession(p *config.ProjectPermissions, name string, s config.SessionPermissions) {
	if p.Sessions == nil {
		p.Sessions = map[string]config.SessionPermissions{}
	}
	p.Sessions[name] = s
}

func addPin(list []string, pin string) []string {
	for _, v := range list {
		if v == pin {
			return list
		}
	}
	list = append(list, pin)
	sort.Strings(list)
	return list
}

func removePin(list []string, pin string) []string {
	out := list[:0]
	for _, v := range list {
		if v != pin {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// AccessRecord — строка audit изменений политики.
type AccessRecord struct {
	TS      time.Time `json:"ts"`
	Actor   string    `json:"actor"` // cli|ui|test
	Action  string    `json:"action"`
	Project string    `json:"project,omitempty"`
	Session string    `json:"session,omitempty"`
	Pin     string    `json:"pin,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	OK      bool      `json:"ok"`
	Error   string    `json:"error,omitempty"`
}

// AppendAccessAudit пишет JSONL-строку в ~/.godpack-logs/access.jsonl.
func AppendAccessAudit(path string, rec AccessRecord) error {
	if path == "" {
		return nil
	}
	if rec.TS.IsZero() {
		rec.TS = time.Now().UTC()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	return err
}
