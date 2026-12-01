package pins

import "strings"

// PrincipalKind — кто вызывает пин.
type PrincipalKind string

const (
	PrincipalOwner    PrincipalKind = "owner"
	PrincipalHook     PrincipalKind = "hook"
	PrincipalAddon    PrincipalKind = "addon"
	PrincipalExternal PrincipalKind = "external"
)

// Principal — субъект вызова. Caller определяется сервером из
// credentials, а не из тела запроса.
type Principal struct {
	Kind     PrincipalKind `json:"kind"`
	ID       string        `json:"id,omitempty"`
	Projects []string      `json:"projects,omitempty"` // пусто = все (owner)
	Pins     []string      `json:"pins,omitempty"`     // пусто = все (owner)
}

// String — каноническое имя: owner, hook, addon:<id>, external:<id>.
func (p Principal) String() string {
	if p.ID == "" {
		return string(p.Kind)
	}
	return string(p.Kind) + ":" + p.ID
}

// IsOwner сообщает, что субъект — владелец (полное доверие).
func (p Principal) IsOwner() bool {
	return p.Kind == PrincipalOwner
}

// AllowsPin проверяет скоуп внешнего токена/аддона. Owner и hook
// проходят всегда; для addon/external пустой список = все пины.
func (p Principal) AllowsPin(pin string) bool {
	if p.Kind == PrincipalOwner || p.Kind == PrincipalHook {
		return true
	}
	if len(p.Pins) == 0 {
		return true
	}
	for _, allowed := range p.Pins {
		if allowed == pin || allowed == "*" || strings.HasSuffix(allowed, ".*") &&
			strings.HasPrefix(pin, strings.TrimSuffix(allowed, "*")) {
			return true
		}
	}
	return false
}

// AllowsProject проверяет проект в скоупе.
func (p Principal) AllowsProject(project string) bool {
	if p.Kind == PrincipalOwner || p.Kind == PrincipalHook {
		return true
	}
	if len(p.Projects) == 0 || project == "" {
		return len(p.Projects) == 0
	}
	for _, allowed := range p.Projects {
		if allowed == project || allowed == "*" {
			return true
		}
	}
	return false
}

// AuthRequest — контекст решения политики: кто, что, где.
// Project/Session нужны для порядка session → project → defaults.
type AuthRequest struct {
	Principal  Principal
	Descriptor Descriptor
	Action     Action
	Project    string
	Session    string
}

// Authorizer — политика доступа к пину. Реализация
// подключается снаружи; шина лишь спрашивает.
type Authorizer interface {
	Authorize(req AuthRequest) error
}

// AuthorizerFunc адаптирует функцию к Authorizer (тесты/вайринг).
type AuthorizerFunc func(req AuthRequest) error

// Authorize вызывает f.
func (f AuthorizerFunc) Authorize(req AuthRequest) error { return f(req) }

// AllowAll — политика для тестов и Ф0 до подключения.
type AllowAll struct{}

// Authorize разрешает всё.
func (AllowAll) Authorize(AuthRequest) error { return nil }

// DenyDangerous — минимальная политика: опасные пины запрещены всем,
// кроме владельца; скоупы external/addon проверяются.
type DenyDangerous struct {
	Dangerous map[string]bool // pin id -> true
}

// Authorize проверяет опасные пины и скоупы субъекта.
func (a DenyDangerous) Authorize(req AuthRequest) error {
	if a.Dangerous[req.Descriptor.ID] && !req.Principal.IsOwner() {
		return ErrForbidden
	}
	if req.Action == ActionCall && !req.Principal.AllowsPin(req.Descriptor.ID) {
		return ErrForbidden
	}
	return nil
}
