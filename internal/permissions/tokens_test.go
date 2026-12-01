package permissions

// tokens_test.go — внешние токены: выпуск, хранение
// хеша секрета, резолв principal, отзыв, валидация скоупов.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestTokenStoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	store := NewTokenStore(dir)
	tok, raw, err := store.Create("slack", "Slack bridge", Scopes{
		Projects: []string{"demo"},
		Pins:     []string{"in.agent.event", "out.notify.text"},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if tok.ID != "slack" || !strings.HasPrefix(raw, "slack.") {
		t.Fatalf("token=%+v raw=%q", tok, raw)
	}
	secret := strings.TrimPrefix(raw, "slack.")
	if secret == "" || strings.Contains(tok.SecretSHA, secret) {
		t.Fatal("секрет не должен храниться в открытом виде")
	}

	fi, err := os.Stat(filepath.Join(dir, "slack.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("perms=%o, want 600", fi.Mode().Perm())
	}
	rawFile, _ := os.ReadFile(filepath.Join(dir, "slack.json"))
	if strings.Contains(string(rawFile), secret) {
		t.Fatal("секрет найден в файле")
	}

	prim, ok := store.Resolve(raw)
	if !ok || prim.Kind != pins.PrincipalExternal || prim.ID != "slack" {
		t.Fatalf("resolve: %+v ok=%v", prim, ok)
	}
	if len(prim.Projects) != 1 || prim.Projects[0] != "demo" ||
		len(prim.Pins) != 2 || prim.Pins[0] != "in.agent.event" {
		t.Fatalf("scopes: %+v", prim)
	}

	if _, ok := store.Resolve("slack.deadbeef"); ok {
		t.Fatal("неверный секрет прошёл")
	}
	if _, ok := store.Resolve("nope.secret"); ok {
		t.Fatal("неизвестный id прошёл")
	}
	if _, ok := store.Resolve(raw + "x"); ok {
		t.Fatal("изменённый секрет прошёл")
	}

	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].ID != "slack" {
		t.Fatalf("list=%+v err=%v", list, err)
	}

	if err := store.Revoke("slack"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "slack.json")); !os.IsNotExist(err) {
		t.Fatal("файл не удалён")
	}
	if _, ok := store.Resolve(raw); ok {
		t.Fatal("отозванный токен резолвится")
	}
	if list, _ := store.List(); len(list) != 0 {
		t.Fatalf("list после revoke: %+v", list)
	}
}

func TestTokenCreateValidation(t *testing.T) {
	store := NewTokenStore(t.TempDir())
	valid := Scopes{Pins: []string{"out.notify.text"}}
	cases := []struct {
		name string
		id   string
		sc   Scopes
	}{
		{"empty id", "", valid},
		{"bad id", "Slack Bridge", valid},
		{"no pins", "slack", Scopes{}},
		{"bad pin", "slack", Scopes{Pins: []string{"notify"}}},
		{"empty project", "slack", Scopes{Projects: []string{" "}, Pins: []string{"out.notify.text"}}},
	}
	for _, tc := range cases {
		if _, _, err := store.Create(tc.id, "", tc.sc, ""); err == nil {
			t.Errorf("%s: ожидалась ошибка", tc.name)
		}
	}

	if _, _, err := store.Create("slack", "", valid, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Create("slack", "", valid, ""); err == nil {
		t.Fatal("дубликат id должен падать")
	}
}

func TestAllowsEmit(t *testing.T) {
	owner := pins.Principal{Kind: pins.PrincipalOwner}
	if !AllowsEmit(owner, "in.agent.event", "demo") {
		t.Fatal("owner")
	}
	ext := pins.Principal{
		Kind: pins.PrincipalExternal, ID: "ext",
		Projects: []string{"demo"}, Pins: []string{"in.custom.event"},
	}
	if !AllowsEmit(ext, "in.custom.event", "demo") {
		t.Fatal("разрешённый пин/проект")
	}
	if AllowsEmit(ext, "in.agent.event", "demo") {
		t.Fatal("пин вне скоупа")
	}
	if AllowsEmit(ext, "in.custom.event", "other") {
		t.Fatal("проект вне скоупа")
	}
	if !AllowsEmit(ext, "in.custom.event", "") {
		t.Fatal("событие без проекта должно проходить")
	}
}

func TestTokenFilePermissionsEnforced(t *testing.T) {
	dir := t.TempDir()
	store := NewTokenStore(dir)
	_, raw, err := store.Create("perm", "", Scopes{Pins: []string{"out.notify.text"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "perm.json")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load("perm"); err == nil {
		t.Fatal("файл 0644 должен отвергаться")
	}
	if _, ok := store.Resolve(raw); ok {
		t.Fatal("токен с небезопасными правами резолвится")
	}
}

// : observer-токен — без пинов, роль читается из файла,
// ResolveToken отдаёт полные метаданные.
func TestObserverToken(t *testing.T) {
	dir := t.TempDir()
	store := NewTokenStore(dir)
	tok, raw, err := store.Create("cdo", "CDO observer", Scopes{}, RoleObserver)
	if err != nil {
		t.Fatal(err)
	}
	if tok.Role != RoleObserver {
		t.Fatalf("role = %q", tok.Role)
	}
	got, ok := store.ResolveToken(raw)
	if !ok {
		t.Fatal("ResolveToken не принял observer-токен")
	}
	if got.Role != RoleObserver || got.ID != "cdo" {
		t.Fatalf("ResolveToken: %+v", got)
	}
	// legacy Resolve (pins principal) продолжает работать и для observer
	if p, ok := store.Resolve(raw); !ok || p.ID != "cdo" {
		t.Fatalf("Resolve: %+v ok=%v", p, ok)
	}
	// неверная роль отклоняется
	if _, _, err := store.Create("bad", "", Scopes{}, "admin"); err == nil {
		t.Fatal("неверная роль должна падать")
	}
	// legacy external без пинов — по-прежнему ошибка
	if _, _, err := store.Create("nopins", "", Scopes{}, RoleExternal); err == nil {
		t.Fatal("external без пинов должен падать")
	}
	// неверный секрет не проходит
	if _, ok := store.ResolveToken("cdo.deadbeef"); ok {
		t.Fatal("неверный секрет принят")
	}
}
