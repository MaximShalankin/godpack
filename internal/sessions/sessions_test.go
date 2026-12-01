package sessions

import (
	"os"
	"path/filepath"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
)

func TestFindSessionByCwd(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "demo")
	sub := filepath.Join(proj, "data", "warehouse")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	config := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"demo":  {TopicID: 101747, Path: proj},
		"other": {TopicID: 222, Path: filepath.Join(dir, "other")},
	}}

	cases := []struct {
		name string
		cwd  string
		want bool
	}{
		{"exact match", proj, true},
		{"subdirectory prefix match", sub, true},
		{"unrelated cwd", dir, false},
	}
	for _, tc := range cases {
		name, topicID, found := FindByCwd(config, tc.cwd)
		if found != tc.want {
			t.Errorf("%s: FindByCwd(%q) found=%v, want %v", tc.name, tc.cwd, found, tc.want)
			continue
		}
		if found && (name != "demo" || topicID != 101747) {
			t.Errorf("%s: got name=%q topicID=%d, want demo/101747", tc.name, name, topicID)
		}
	}
}

// A config path stored as a symlink must match the resolved cwd (and vice
// versa) — hooks report the real path after Claude cd's into subdirectories.
func TestFindSessionByCwdSymlink(t *testing.T) {
	dir := t.TempDir()
	realProj := filepath.Join(dir, "KINGSTON", "demo")
	sub := filepath.Join(realProj, "data", "warehouse")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	linkProj := filepath.Join(dir, "SCIENCE", "demo")
	if err := os.MkdirAll(filepath.Dir(linkProj), 0o755); err != nil {
		t.Fatalf("MkdirAll parent: %v", err)
	}
	if err := os.Symlink(realProj, linkProj); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	config := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"demo": {TopicID: 101747, Path: linkProj},
	}}

	cases := []struct {
		name string
		cwd  string
		want bool
	}{
		{"cwd real root", realProj, true},
		{"cwd real subdir", sub, true},
		{"cwd symlink root", linkProj, true},
		{"cwd symlink subdir", filepath.Join(linkProj, "data"), true},
		{"unrelated cwd", filepath.Join(dir, "KINGSTON"), false},
	}
	for _, tc := range cases {
		name, topicID, found := FindByCwd(config, tc.cwd)
		if found != tc.want {
			t.Errorf("%s: FindByCwd(%q) found=%v, want %v", tc.name, tc.cwd, found, tc.want)
			continue
		}
		if found && (name != "demo" || topicID != 101747) {
			t.Errorf("%s: got name=%q topicID=%d, want demo/101747", tc.name, name, topicID)
		}
	}
}

// : сессия, зарегистрированная на $HOME, не должна перехватывать
// незарегистрированные подкаталоги — иначе события чужого проекта уходят
// в топик домашней сессии, и управлять им нельзя.
func TestFindByCwdHomeNeverPrefixMatches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := filepath.Join(home, "Desktop", "SCIENCE", "some_project")
	if err := os.MkdirAll(filepath.Join(proj, "data"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"maxim": {TopicID: 70753, Path: home},
	}}

	if name, topicID, found := FindByCwd(cfg, home); !found || name != "maxim" || topicID != 70753 {
		t.Fatalf("exact $HOME match = (%q,%d,%v), want maxim/70753/true", name, topicID, found)
	}
	if name, topicID, found := FindByCwd(cfg, proj); found {
		t.Fatalf("unregistered project under $HOME matched %q/%d, want not found", name, topicID)
	}
}

// Инстанс с манифестом — авторитетный источник: если реестр о нём не
// знает, подставлять родительскую сессию нельзя (fail closed).
func TestFindByCwdInstanceManifestFailsClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	inst := filepath.Join(home, "Desktop", "SCIENCE", "instances", "proj--i008")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(inst, instances.ManifestName), []byte(`{"name":"proj--i008"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"maxim": {TopicID: 70753, Path: home},
		"proj":  {TopicID: 1, Path: filepath.Join(home, "Desktop", "SCIENCE", "proj")},
	}}

	if name, topicID, found := FindByCwd(cfg, inst); found {
		t.Fatalf("missing instance matched %q/%d, want not found", name, topicID)
	}

	cfg.Sessions["proj--i008"] = &tconfig.SessionInfo{TopicID: 518430, Path: inst}
	name, topicID, found := FindByCwd(cfg, inst)
	if !found || name != "proj--i008" || topicID != 518430 {
		t.Fatalf("registered instance = (%q,%d,%v), want proj--i008/518430/true", name, topicID, found)
	}
}

// : две сессии с одним path (рецепт-сессия и главная) — выбор
// обязан быть детерминированным (лексикографически первый ключ), а не
// случайным из итерации Go-map.
func TestFindByCwdDuplicatePathDeterministic(t *testing.T) {
	dir := t.TempDir()
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"sx-beta":  {TopicID: 2222, Path: dir},
		"sx-alpha": {TopicID: 1111, Path: dir},
	}}
	for i := 0; i < 200; i++ {
		name, topicID, found := FindByCwd(cfg, dir)
		if !found || name != "sx-alpha" || topicID != 1111 {
			t.Fatalf("FindByCwd duplicate path = (%q,%d,%v), want sx-alpha/1111/true (iteration %d)", name, topicID, found, i)
		}
	}
}

// Дубли путей + cwd в подкаталоге: pass 2 (prefix) тоже обязан выбирать
// детерминированно.
func TestFindByCwdDuplicatePathPrefixDeterministic(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"sx-beta":  {TopicID: 2222, Path: dir},
		"sx-alpha": {TopicID: 1111, Path: dir},
	}}
	for i := 0; i < 200; i++ {
		name, topicID, found := FindByCwd(cfg, sub)
		if !found || name != "sx-alpha" || topicID != 1111 {
			t.Fatalf("prefix duplicate = (%q,%d,%v), want sx-alpha/1111/true (iteration %d)", name, topicID, found, i)
		}
	}
}

// Unmounted drive: EvalSymlinks fails, matching falls back to string paths.
func TestFindSessionByCwdSymlinkTargetMissing(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "Volumes", "GONE", "proj")
	config := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"proj": {TopicID: 7, Path: missing},
	}}

	if _, _, found := FindByCwd(config, missing); !found {
		t.Errorf("exact match on non-existent path: found=false, want true")
	}
	if _, _, found := FindByCwd(config, filepath.Join(missing, "sub")); !found {
		t.Errorf("prefix match on non-existent path: found=false, want true")
	}
}

// --- S1: non-recipe предпочтение при дубле path ---

// recipeDuplicateConfig — дубль path, где recipe-ключ лексикографически
// ПЕРВЫЙ (как в живом инциденте: bookworm-воркер < каноническая сессия).
func recipeDuplicateConfig(t *testing.T) (*tconfig.Config, string) {
	t.Helper()
	dir := t.TempDir()
	return &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"aaa-worm": {TopicID: 585625, Path: dir, Recipe: "bookworm-demo"},
		"zzz-main": {TopicID: 101747, Path: dir},
	}}, dir
}

func TestFindByCwdDuplicatePrefersNonRecipeExact(t *testing.T) {
	cfg, dir := recipeDuplicateConfig(t)
	for i := 0; i < 100; i++ {
		m := FindByCwdDetailed(cfg, dir)
		if !m.Found || m.Name != "zzz-main" || m.TopicID != 101747 {
			t.Fatalf("exact dup = %+v, want zzz-main/101747 (iteration %d)", m, i)
		}
		if !m.Ambiguous {
			t.Fatalf("exact dup должен быть Ambiguous (iteration %d)", i)
		}
	}
}

// recipe-ключ лексикографически первый — и в prefix-pass (cwd в
// подкаталоге проекта): non-recipe beats lexical.
func TestFindByCwdDuplicatePrefersNonRecipePrefix(t *testing.T) {
	cfg, dir := recipeDuplicateConfig(t)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		m := FindByCwdDetailed(cfg, sub)
		if !m.Found || m.Name != "zzz-main" {
			t.Fatalf("prefix dup = %+v, want zzz-main (iteration %d)", m, i)
		}
		if !m.Ambiguous {
			t.Fatalf("prefix dup должен быть Ambiguous (iteration %d)", i)
		}
	}
}

// Только recipe-кандидаты на общем path — прежний lexical tie-break.
func TestFindByCwdDuplicateAllRecipeLexical(t *testing.T) {
	dir := t.TempDir()
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"worm-b": {TopicID: 2, Path: dir, Recipe: "r2"},
		"worm-a": {TopicID: 1, Path: dir, Recipe: "r1"},
	}}
	m := FindByCwdDetailed(cfg, dir)
	if !m.Found || m.Name != "worm-a" {
		t.Fatalf("all-recipe dup = %+v, want worm-a (lexical)", m)
	}
	if !m.Ambiguous {
		t.Fatalf("all-recipe dup должен быть Ambiguous")
	}
}

// Одиночный path — не Ambiguous, поведение прежнее.
func TestFindByCwdSingleNotAmbiguous(t *testing.T) {
	dir := t.TempDir()
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"solo": {TopicID: 7, Path: dir, Recipe: "solo-recipe"},
	}}
	m := FindByCwdDetailed(cfg, dir)
	if !m.Found || m.Name != "solo" || m.Ambiguous {
		t.Fatalf("single = %+v, want solo/не Ambiguous", m)
	}
	if _, _, found := FindByCwd(cfg, dir); !found {
		t.Fatal("FindByCwd-обёртка сломалась")
	}
}

// PickNonRecipe не мутирует входной slice (в отличие от старого
// inbox.pickCanonical, сортировавшего in-place).
func TestPickNonRecipeDoesNotMutate(t *testing.T) {
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"b-worm": {Recipe: "r"},
		"a-main": {},
	}}
	in := []string{"b-worm", "a-main"}
	if got := PickNonRecipe(in, cfg); got != "a-main" {
		t.Fatalf("PickNonRecipe = %q, want a-main", got)
	}
	if in[0] != "b-worm" || in[1] != "a-main" {
		t.Fatalf("вход замутирован: %v", in)
	}
	// Все recipe — лексикографически первый.
	all := []string{"y", "x"}
	if got := PickNonRecipe(all, cfg); got != "x" {
		t.Fatalf("PickNonRecipe all-recipe = %q, want x", got)
	}
}
