package claudecode

// install_test.go — чистый HOME и идемпотентность хуков:
// install/uninstall должны работать, когда settings.json ещё нет
// (контейнер, новый проект).

import (
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

var testHookTable = []HookSpec{{Event: "Stop", Command: "hook"}}

func TestInstallHooksFreshHome(t *testing.T) {
	testHome(t)
	if err := InstallHooks("/usr/local/bin/godpack", testHookTable); err != nil {
		t.Fatalf("InstallHooks on fresh HOME: %v", err)
	}
	data, err := os.ReadFile(SettingsPath())
	if err != nil {
		t.Fatalf("settings.json not created: %v", err)
	}
	if !strings.Contains(string(data), "/usr/local/bin/godpack hook") {
		t.Fatalf("godpack hook not installed: %s", data)
	}
	//: godpack-inbox в enabledMcpjsonServers (без approval —
	// CONNECT_TIMEOUT на старте сессии нового проекта).
	if !strings.Contains(string(data), `"godpack-inbox"`) {
		t.Fatalf("enabledMcpjsonServers без godpack-inbox: %s", data)
	}
	var settings map[string]interface{}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatalf("settings.json invalid: %v", err)
	}
}

// : существующие enabledMcpjsonServers не затираются, дублей нет.
func TestInstallHooksKeepsEnabledMcpServers(t *testing.T) {
	testHome(t)
	existing := `{"enabledMcpjsonServers":["vault"]}`
	if err := os.MkdirAll(filepath.Dir(SettingsPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SettingsPath(), []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := InstallHooks("/usr/local/bin/godpack", testHookTable); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(SettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.Contains(s, `"vault"`) {
		t.Fatalf("vault потерян: %s", s)
	}
	if got := strings.Count(s, `"godpack-inbox"`); got != 1 {
		t.Fatalf("godpack-inbox entries = %d, want 1: %s", got, s)
	}
}

func TestInstallHooksIdempotent(t *testing.T) {
	testHome(t)
	for i := 0; i < 2; i++ {
		if err := InstallHooks("/usr/local/bin/godpack", testHookTable); err != nil {
			t.Fatalf("install #%d: %v", i, err)
		}
	}
	data, err := os.ReadFile(SettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	// Один hook-entry на событие, а не два после повторной установки.
	if got := strings.Count(string(data), "/usr/local/bin/godpack hook"); got != 1 {
		t.Fatalf("own hook entries = %d, want 1", got)
	}
}

func TestUninstallHooksFreshHome(t *testing.T) {
	testHome(t)
	found, err := UninstallHooks()
	if err != nil {
		t.Fatalf("UninstallHooks on fresh HOME: %v", err)
	}
	if found {
		t.Fatal("found=true on empty HOME")
	}
	if _, err := os.Stat(SettingsPath()); !os.IsNotExist(err) {
		t.Fatalf("uninstall created settings.json: %v", err)
	}
}

func TestInstallCreatesPrivateClaudeDir(t *testing.T) {
	home := testHome(t)
	if err := InstallHooks("/usr/local/bin/godpack", testHookTable); err != nil {
		t.Fatalf("InstallHooks: %v", err)
	}
	fi, err := os.Stat(filepath.Join(home, ".claude"))
	if err != nil {
		t.Fatalf("~/.claude missing: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0700 {
		t.Fatalf("~/.claude perm = %o, want 700", perm)
	}
}

func TestInstallKeepsForeignHooks(t *testing.T) {
	home := testHome(t)
	dir := home + "/.claude"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	foreign := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo foreign"}],"matcher":""}]}}`
	if err := os.WriteFile(SettingsPath(), []byte(foreign), 0600); err != nil {
		t.Fatal(err)
	}
	if err := InstallHooks("/usr/local/bin/godpack", testHookTable); err != nil {
		t.Fatalf("install: %v", err)
	}
	data, err := os.ReadFile(SettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "echo foreign") {
		t.Fatalf("foreign hook lost: %s", data)
	}
	if !strings.Contains(string(data), "/usr/local/bin/godpack hook") {
		t.Fatalf("own hook missing: %s", data)
	}
}

// : частичная изоляция (GODPACK_HOME задан, HOME = домашний
// каталог пользователя) — install-пути уходят в $GODPACK_HOME/.claude,
// реальный ~/.claude не трогается. Пишущих вызовов нет: проверяем
// резолвинг, реальный HOME только читаем (user.Current).
func TestInstallPathPartialIsolationRedirects(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Skip("user.Current недоступен")
	}
	t.Setenv("HOME", u.HomeDir)
	iso := t.TempDir()
	t.Setenv("GODPACK_HOME", iso)
	t.Setenv("TGTMUX_HOME", "")

	if got, want := SettingsPath(), filepath.Join(iso, ".claude", "settings.json"); got != want {
		t.Fatalf("SettingsPath = %s, want %s", got, want)
	}
	if got, want := SkillsDir(), filepath.Join(iso, ".claude", "skills"); got != want {
		t.Fatalf("SkillsDir = %s, want %s", got, want)
	}
}

// , контейнерный случай: GODPACK_HOME задан, но HOME осознанно
// подменён (installContainerHooks → per-session HOME) — выигрывает HOME:
// claude этой сессии читает .claude именно там.
func TestInstallHooksHomeOverrideWins(t *testing.T) {
	sessionHome := t.TempDir()
	t.Setenv("HOME", sessionHome)
	iso := t.TempDir()
	t.Setenv("GODPACK_HOME", iso)
	t.Setenv("TGTMUX_HOME", "")
	if u, err := user.Current(); err == nil && u.HomeDir == sessionHome {
		t.Skip("HOME совпал с реальным — кейс неотличим от частичной изоляции")
	}

	if got, want := SettingsPath(), filepath.Join(sessionHome, ".claude", "settings.json"); got != want {
		t.Fatalf("SettingsPath = %s, want %s", got, want)
	}
	if err := InstallHooks("/usr/local/bin/godpack", testHookTable); err != nil {
		t.Fatalf("InstallHooks: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sessionHome, ".claude", "settings.json")); err != nil {
		t.Fatalf("settings.json не в per-session HOME: %v", err)
	}
	if _, err := os.Stat(filepath.Join(iso, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("$GODPACK_HOME/.claude создан при подменённом HOME: %v", err)
	}
}
