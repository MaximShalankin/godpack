package permissions

// tokens.go — внешние токены.
//
// Файл на токен: <dir>/<id>.json (0600) со scopes {projects, pins} и
// SHA-256 секрета. Клиент предъявляет `id.secret` в X-Godpack-Token;
// сервер резолвит principal external:<id>. Секрет печатается один раз
// при создании и в открытом виде не хранится.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
)

var tokenIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Slug — kebab-case id из человеческого имени (ASCII; для CLI/web).
func Slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// Scopes — скоупы внешнего токена: проекты и пины ("" = все, поэтому
// для external токенов список пинов обязателен — см. Create).
type Scopes struct {
	Projects []string `json:"projects,omitempty"`
	Pins     []string `json:"pins,omitempty"`
}

// Роли токена. Пустая — legacy external (pins-only, только
// /api/pins*); RoleObserver — read-only доступ к web UI (GET/HEAD).
const (
	RoleExternal = "" // legacy: pins-scope обязателен
	RoleObserver = "observer"
)

// Token — метаданные токена. Секрет в открытом виде не хранится.
type Token struct {
	ID        string    `json:"id"`
	Label     string    `json:"label,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	SecretSHA string    `json:"secret_sha256"`
	Scopes    Scopes    `json:"scopes"`
	// Role — "" (external pins-only) или "observer".
	Role string `json:"role,omitempty"`
}

// TokenStore — каталог токенов (обычно ~/.godpack/tokens).
type TokenStore struct {
	Dir string
}

// NewTokenStore создаёт хранилище в dir.
func NewTokenStore(dir string) *TokenStore {
	return &TokenStore{Dir: dir}
}

// Create выпускает токен и возвращает его метаданные и готовую строку
// `id.secret` (показывается клиенту один раз). Для legacy external
// (role="") требуется хотя бы один пин: пустой список в Principal
// означает «все пины» — для внешнего токена это недопустимо. Observer
// пинов не требует: его скоуп — read-only web UI.
func (s *TokenStore) Create(id, label string, scopes Scopes, role string) (Token, string, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !tokenIDRe.MatchString(id) {
		return Token{}, "", fmt.Errorf("tokens: неверный id %q (kebab-case)", id)
	}
	switch role {
	case RoleExternal, RoleObserver:
	default:
		return Token{}, "", fmt.Errorf("tokens: неверная роль %q (\"\"|observer)", role)
	}
	if role == RoleExternal && len(scopes.Pins) == 0 {
		return Token{}, "", fmt.Errorf("tokens: нужен хотя бы один --pin (пустой скоуп = все пины)")
	}
	for _, p := range scopes.Projects {
		if strings.TrimSpace(p) == "" {
			return Token{}, "", fmt.Errorf("tokens: пустой проект в скоупе")
		}
	}
	for _, p := range scopes.Pins {
		if !pins.ValidID(p) {
			return Token{}, "", fmt.Errorf("tokens: неверный пин %q", p)
		}
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return Token{}, "", err
	}
	path := s.path(id)
	if _, err := os.Stat(path); err == nil {
		return Token{}, "", fmt.Errorf("tokens: %s уже существует", id)
	}
	secret, err := randomSecret()
	if err != nil {
		return Token{}, "", err
	}
	sum := sha256.Sum256([]byte(secret))
	tok := Token{
		ID:        id,
		Label:     label,
		CreatedAt: time.Now().UTC(),
		SecretSHA: hex.EncodeToString(sum[:]),
		Scopes:    scopes,
		Role:      role,
	}
	raw, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return Token{}, "", err
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return Token{}, "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return Token{}, "", err
	}
	return tok, id + "." + secret, nil
}

// List — все токены, отсортированные по id.
func (s *TokenStore) List() ([]Token, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]Token, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		tok, err := s.Load(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			continue // битый файл не роняет список
		}
		out = append(out, tok)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Load читает токен по id.
func (s *TokenStore) Load(id string) (Token, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !tokenIDRe.MatchString(id) {
		return Token{}, fmt.Errorf("tokens: неверный id %q", id)
	}
	path := s.path(id)
	fi, err := os.Stat(path)
	if err != nil {
		return Token{}, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return Token{}, fmt.Errorf("tokens: %s: права %04o (нужно 0600)", id, fi.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Token{}, err
	}
	var tok Token
	if err := json.Unmarshal(raw, &tok); err != nil {
		return Token{}, err
	}
	if tok.ID != id || tok.SecretSHA == "" {
		return Token{}, fmt.Errorf("tokens: битые метаданные %s", id)
	}
	return tok, nil
}

// Revoke удаляет токен.
func (s *TokenStore) Revoke(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if !tokenIDRe.MatchString(id) {
		return fmt.Errorf("tokens: неверный id %q", id)
	}
	return os.Remove(s.path(id))
}

// ResolveToken проверяет строку `id.secret` и возвращает полные
// метаданные токена (включая Role —).
func (s *TokenStore) ResolveToken(raw string) (Token, bool) {
	id, secret, ok := strings.Cut(strings.TrimSpace(raw), ".")
	if !ok || id == "" || secret == "" {
		return Token{}, false
	}
	tok, err := s.Load(id)
	if err != nil {
		return Token{}, false
	}
	got := sha256.Sum256([]byte(secret))
	want, err := hex.DecodeString(tok.SecretSHA)
	if err != nil || len(want) != len(got) {
		return Token{}, false
	}
	if subtle.ConstantTimeCompare(got[:], want) != 1 {
		return Token{}, false
	}
	return tok, true
}

// Resolve проверяет строку `id.secret` и возвращает principal external.
func (s *TokenStore) Resolve(raw string) (pins.Principal, bool) {
	tok, ok := s.ResolveToken(raw)
	if !ok {
		return pins.Principal{}, false
	}
	return pins.Principal{
		Kind:     pins.PrincipalExternal,
		ID:       tok.ID,
		Projects: append([]string(nil), tok.Scopes.Projects...),
		Pins:     append([]string(nil), tok.Scopes.Pins...),
	}, true
}

func (s *TokenStore) path(id string) string {
	return filepath.Join(s.Dir, id+".json")
}

func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// AllowsEmit — скоуп внешнего продюсера: пин обязателен; проект
// проверяется, только если он указан в событии.
func AllowsEmit(p pins.Principal, pinID, project string) bool {
	if p.IsOwner() || p.Kind == pins.PrincipalHook {
		return true
	}
	if !p.AllowsPin(pinID) {
		return false
	}
	if project == "" {
		return true
	}
	return p.AllowsProject(project)
}
