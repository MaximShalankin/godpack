package instances

// claims.go — контракт экземпляров v1:
// claim’ы в общем git-ref refs/godpack/claims. Ref не checked out: все
// worktree’ы видят его через общий object/ref store, рабочие деревья не
// конфликтуют. Запись — CAS-коммит, валидация пересечений write-зон.
// Legacy ref refs/tgtmux/claims читается как fallback.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	ClaimsRef       = "refs/godpack/claims"
	LegacyClaimsRef = "refs/tgtmux/claims"
	ClaimsDir       = ".godpack/claims"
	LegacyClaimsDir = ".tgtmux/claims"
	ContractVersion = 1

	ClaimActive    = "active"
	ClaimFinishing = "finishing"
	ClaimMerged    = "merged"
	ClaimDeleted   = "deleted"
)

// Zones — read/write зоны claim’а. v1: префиксы путей, без globs.
type Zones struct {
	Write        []string `json:"write,omitempty"`
	Read         []string `json:"read,omitempty"`
	Local        []string `json:"local,omitempty"`         // instance-local state: inbox/tickets/memory/...
	Full         bool     `json:"full,omitempty"`          // open/guarded: no light-sparse excludes
	CrossSession string   `json:"cross_session,omitempty"` // off|inbound|on
}

// Claim — единица контракта.
type Claim struct {
	ContractVersion int    `json:"contract_version"`
	Instance        string `json:"instance"`
	Project         string `json:"project"`
	ParentSession   string `json:"parent_session,omitempty"`
	Branch          string `json:"branch,omitempty"`
	Worktree        string `json:"worktree,omitempty"`
	Task            string `json:"task,omitempty"`
	Zones           Zones  `json:"zones"`
	Exclusive       bool   `json:"exclusive"`
	Advisory        bool   `json:"advisory,omitempty"` // open mode: no collision enforcement
	Status          string `json:"status"`
	BaseCommit      string `json:"base_commit,omitempty"`
	CrossSession    string `json:"cross_session,omitempty"`
	Owner           string `json:"owner,omitempty"`
	CreatedAt       string `json:"created_at,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

// DefaultLocalPaths — instance-local state, которое ребёнок не наследует
// от mother и не промотирует.
var DefaultLocalPaths = []string{"inbox", "tickets", "memory", "telegram_out", "vault", "PAPERCUTS.md"}

// DefaultReadPaths — harness/read-only зоны, которые нужны экземпляру,
// если caller не задал read-зоны явно. Существование фильтруется по ref.
var DefaultReadPaths = []string{
	"src", "scripts", ".claude", "stylebooks", "styles", "templates",
	"tests", "test_cases", "web-ui", "mcp-vlm", "assets", "docs",
}

type ClaimStore struct {
	Root string
}

func NewClaimStore(root string) *ClaimStore { return &ClaimStore{Root: root} }

// --- git plumbing -----------------------------------------------------------

func gitOutputEnv(root string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		if s != "" {
			return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, s)
		}
		return "", fmt.Errorf("git %s: %v", strings.Join(args, " "), err)
	}
	return s, nil
}

func gitInput(root string, input []byte, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Stdin = strings.NewReader(string(input))
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, s)
	}
	return s, nil
}

// --- zones ------------------------------------------------------------------

// NormalizeZone приводит зону к каноническому виду (без хвостового /).
// v1: только префиксы; globs, .., абсолютные пути запрещены.
func NormalizeZone(z string) (string, error) {
	z = strings.TrimSpace(z)
	if z == "" {
		return "", nil // корень репо; допустим только для read
	}
	if strings.HasPrefix(z, "/") || strings.Contains(z, "..") {
		return "", fmt.Errorf("zone %q must be relative and without ..", z)
	}
	if strings.ContainsAny(z, "*?[{") {
		return "", fmt.Errorf("zone %q: globs are not supported in contract v1", z)
	}
	z = path.Clean(strings.TrimSuffix(z, "/"))
	if z == "." {
		return "", nil
	}
	return z, nil
}

// ZoneContains — входит ли rel в зону (префикс по сегментам).
func ZoneContains(zone, rel string) bool {
	zone = strings.Trim(strings.TrimSpace(zone), "/")
	rel = strings.Trim(strings.TrimSpace(rel), "/")
	if zone == "" {
		return true
	}
	return rel == zone || strings.HasPrefix(rel, zone+"/")
}

// ZonesOverlap — пересекаются ли две зоны. Пустая зона = весь репозиторий.
func ZonesOverlap(a, b string) bool {
	a = strings.Trim(strings.TrimSpace(a), "/")
	b = strings.Trim(strings.TrimSpace(b), "/")
	if a == "" || b == "" {
		return true
	}
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func normalizeZones(c *Claim) error {
	var write, read []string
	for _, z := range c.Zones.Write {
		n, err := NormalizeZone(z)
		if err != nil {
			return err
		}
		if n == "" {
			return fmt.Errorf("write zone must not be repository root")
		}
		write = append(write, n)
	}
	for _, z := range c.Zones.Read {
		n, err := NormalizeZone(z)
		if err != nil {
			return err
		}
		read = append(read, n)
	}
	var local []string
	for _, z := range c.Zones.Local {
		n, err := NormalizeZone(z)
		if err != nil {
			return err
		}
		if n == "" {
			return fmt.Errorf("local path must not be repository root")
		}
		local = append(local, n)
	}
	c.Zones.Write = uniqueStrings(write)
	c.Zones.Read = uniqueStrings(read)
	c.Zones.Local = uniqueStrings(local)
	return nil
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// ControlPaths — generated control-plane артефакты, которые не должны быть
// tracked. Проверка — на preflight создания экземпляра.
var ControlPaths = []string{"vault/.index", "vault/.kg", ".godpack", ".tgtmux"}

// ValidateNoTrackedControlPaths отказывает, если generated control-артефакт
// уже в git: иначе auto_commit будет стейджить его и commit-гейт заблокирует
// каждый коммит.
func ValidateNoTrackedControlPaths(root, ref string) error {
	for _, p := range ControlPaths {
		out, err := gitOutputEnv(root, nil, "ls-tree", "-r", "--name-only", ref, "--", p)
		if err != nil {
			return err
		}
		if strings.TrimSpace(out) != "" {
			return fmt.Errorf("tracked control path %q in %s; untrack/ignore in mother first", p, ref)
		}
	}
	return nil
}

// ValidateAnchors требует, чтобы у каждой write-зоны был закоммиченный
// путь в ref (файл или каталог с файлами). Это защищает sparse/new deck.
func ValidateAnchors(root, ref string, writeZones []string) error {
	if len(writeZones) == 0 {
		return fmt.Errorf("write zone is required")
	}
	for _, z := range writeZones {
		n, err := NormalizeZone(z)
		if err != nil {
			return err
		}
		if n == "" {
			return fmt.Errorf("write zone must not be repository root")
		}
		out, err := gitOutputEnv(root, nil, "ls-tree", "-r", "--name-only", ref, "--", n)
		if err != nil {
			return err
		}
		if strings.TrimSpace(out) != "" {
			continue
		}
		// Возможно, зона — конкретный файл.
		if _, err := gitOutputEnv(root, nil, "cat-file", "-e", ref+":"+n); err == nil {
			continue
		}
		return fmt.Errorf("zone %q has no committed anchor in %s; create and commit it first", z, ref)
	}
	return nil
}

// --- store ------------------------------------------------------------------

func claimPath(instance string) (string, error) {
	if instance == "" || strings.ContainsAny(instance, "/\\") || strings.Contains(instance, "..") {
		return "", fmt.Errorf("invalid claim instance %q", instance)
	}
	return path.Join(ClaimsDir, instance+".json"), nil
}

// ref returns the current coordination ref hash and whether it came from
// the legacy refs/tgtmux/claims (new ref missing).
func (s *ClaimStore) ref() (string, bool, error) {
	if out, err := gitOutputEnv(s.Root, nil, "rev-parse", "--verify", "--quiet", ClaimsRef); err == nil {
		return strings.TrimSpace(out), false, nil
	}
	if out, err := gitOutputEnv(s.Root, nil, "rev-parse", "--verify", "--quiet", LegacyClaimsRef); err == nil {
		return strings.TrimSpace(out), true, nil
	}
	return "", false, nil
}

func (s *ClaimStore) readAt(ref string) (map[string]Claim, error) {
	outMap := map[string]Claim{}
	if ref == "" {
		return outMap, nil
	}
	out, err := gitOutputEnv(s.Root, nil, "ls-tree", "-r", "--name-only", ref)
	if err != nil {
		return nil, err
	}
	// Legacy paths are read first, current paths second: a claim present
	// in both (mid-migration) resolves to the new one.
	var legacy, current []string
	for _, p := range strings.Split(out, "\n") {
		p = strings.TrimSpace(p)
		if p == "" || !strings.HasSuffix(p, ".json") {
			continue
		}
		switch {
		case strings.HasPrefix(p, LegacyClaimsDir+"/"):
			legacy = append(legacy, p)
		case strings.HasPrefix(p, ClaimsDir+"/"):
			current = append(current, p)
		}
	}
	for _, p := range append(legacy, current...) {
		data, err := gitOutputEnv(s.Root, nil, "show", ref+":"+p)
		if err != nil {
			return nil, err
		}
		var c Claim
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return nil, fmt.Errorf("claim %s: %w", p, err)
		}
		outMap[c.Instance] = c
	}
	return outMap, nil
}

// ReadAll — все claim’ы из coordination ref (или legacy-ref как fallback).
func (s *ClaimStore) ReadAll() (map[string]Claim, error) {
	ref, _, err := s.ref()
	if err != nil {
		return nil, err
	}
	return s.readAt(ref)
}

// Get — claim конкретного экземпляра.
func (s *ClaimStore) Get(instance string) (Claim, bool, error) {
	all, err := s.ReadAll()
	if err != nil {
		return Claim{}, false, err
	}
	c, ok := all[instance]
	return c, ok, nil
}

func validateClaim(c Claim, all map[string]Claim) error {
	if c.Instance == "" || c.Project == "" {
		return fmt.Errorf("claim: instance/project required")
	}
	if c.ContractVersion != ContractVersion {
		return fmt.Errorf("claim: unsupported contract_version %d", c.ContractVersion)
	}
	switch c.Status {
	case ClaimActive, ClaimFinishing, ClaimMerged, ClaimDeleted:
	default:
		return fmt.Errorf("claim: invalid status %q", c.Status)
	}
	if len(c.Zones.Write) > 0 && !c.Exclusive {
		return fmt.Errorf("claim: write zones require exclusive=true in contract v1")
	}
	if _, err := claimPath(c.Instance); err != nil {
		return err
	}
	if c.Status != ClaimActive && c.Status != ClaimFinishing {
		return nil
	}
	if c.Advisory {
		return nil // open mode: claim only describes, does not reserve
	}
	for _, other := range all {
		if other.Instance == c.Instance {
			continue
		}
		if other.Status != ClaimActive && other.Status != ClaimFinishing {
			continue
		}
		for _, a := range c.Zones.Write {
			for _, b := range other.Zones.Write {
				if ZonesOverlap(a, b) {
					return fmt.Errorf("claim collision: zone %q of %s overlaps %q of %s",
						a, c.Instance, b, other.Instance)
				}
			}
		}
	}
	return nil
}

func (s *ClaimStore) commitClaim(c Claim, old string) (string, error) {
	p, err := claimPath(c.Instance)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	blob, err := gitInput(s.Root, append(data, '\n'), "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	idx, err := os.CreateTemp("", "tgtmux-claims-index-*")
	if err != nil {
		return "", err
	}
	idxName := idx.Name()
	idx.Close()
	defer os.Remove(idxName)
	env := []string{"GIT_INDEX_FILE=" + idxName}
	if old != "" {
		if _, err := gitOutputEnv(s.Root, env, "read-tree", old+"^{tree}"); err != nil {
			return "", err
		}
	} else {
		if _, err := gitOutputEnv(s.Root, env, "read-tree", "--empty"); err != nil {
			return "", err
		}
	}
	if _, err := gitOutputEnv(s.Root, env, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+p); err != nil {
		return "", err
	}
	tree, err := gitOutputEnv(s.Root, env, "write-tree")
	if err != nil {
		return "", err
	}
	args := []string{"-c", "user.name=godpack", "-c", "user.email=godpack@localhost",
		"commit-tree", tree, "-m", "claim: " + c.Instance + " " + c.Status}
	if old != "" {
		args = append(args, "-p", old)
	}
	return gitOutputEnv(s.Root, nil, args...)
}

func (s *ClaimStore) updateRef(newRef, old string) error {
	// old всегда передаётся: пустая строка = ref не должен существовать
	// (git update-ref CAS). Без этого два первых claim’а могли оба
	// пройти и второй молча перезаписать первый.
	args := []string{"update-ref", ClaimsRef, newRef, old}
	_, err := gitOutputEnv(s.Root, nil, args...)
	return err
}

// Create/Update — CAS-запись claim’а с валидацией схемы и пересечений.
func (s *ClaimStore) Create(c Claim) error {
	if c.ContractVersion == 0 {
		c.ContractVersion = ContractVersion
	}
	if c.Status == "" {
		c.Status = ClaimActive
	}
	if err := normalizeZones(&c); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if c.CreatedAt == "" {
		c.CreatedAt = now
	}
	c.UpdatedAt = now

	for attempt := 0; attempt < 8; attempt++ {
		old, legacyRef, err := s.ref()
		if err != nil {
			return err
		}
		all, err := s.readAt(old)
		if err != nil {
			return err
		}
		if err := validateClaim(c, all); err != nil {
			return err
		}
		newRef, err := s.commitClaim(c, old)
		if err != nil {
			return err
		}
		// When migrating from the legacy ref, the new ref must not exist
		// yet: CAS expects an empty old value, while the commit parent and
		// tree still come from the legacy ref.
		casOld := old
		if legacyRef {
			casOld = ""
		}
		if err := s.updateRef(newRef, casOld); err == nil {
			return nil
		}
	}
	return fmt.Errorf("claims: CAS retry exhausted")
}

// SetStatus — меняет статус claim’а (retire/merged/deleted), не требуя
// anchor и не проверяя пересечения: зоны освобождаются.
func (s *ClaimStore) SetStatus(instance, status string) error {
	c, ok, err := s.Get(instance)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("claim %q not found", instance)
	}
	c.Status = status
	c.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	// Временно пустые зоны не нужны для retire; Create не валидирует
	// пересечения для не-active статусов.
	return s.Create(c)
}

// Active — активные claim’ы (active/finishing).
func (s *ClaimStore) Active() (map[string]Claim, error) {
	all, err := s.ReadAll()
	if err != nil {
		return nil, err
	}
	out := map[string]Claim{}
	for id, c := range all {
		if c.Status == ClaimActive || c.Status == ClaimFinishing {
			out[id] = c
		}
	}
	return out, nil
}

// ValidatePath — проверка пути на запись по контракту: write-зона или
// instance-local состояние (inbox/tickets/memory/telegram_out/...).
func ValidatePath(c Claim, rel string) error {
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	for _, z := range c.Zones.Write {
		if ZoneContains(z, rel) {
			return nil
		}
	}
	for _, z := range c.Zones.Local {
		if ZoneContains(z, rel) {
			return nil
		}
	}
	return fmt.Errorf("path %q is outside write/local zones of %s", rel, c.Instance)
}
