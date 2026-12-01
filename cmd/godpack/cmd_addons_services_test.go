package main

// cmd_addons_services_test.go — `godpack addons services install|remove`
// (--system) на изолированном HOME/GODPACK_HOME,
// фейковом launchctl (GODPACK_LAUNCHCTL) и подменном каталоге LaunchDaemons
// (GODPACK_LAUNCH_DAEMONS): живой launchd и настоящий
// /Library/LaunchDaemons никогда не трогаются.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/platform"
)

// fakeLaunchctlScript — bash-мок launchctl: состояние (label→plist) в
// файле $FAKE_LAUNCHD_STATE, семантика print/bootstrap/bootout/kickstart
// как у fakeLaunchd в internal/platform.
const fakeLaunchctlScript = `#!/bin/bash
state="$FAKE_LAUNCHD_STATE"
[ -f "$state" ] || : > "$state"
cmd="$1"; shift
case "$cmd" in
  print)
    target="$1"; label="${target##*/}"
    plist=$(awk -F'\t' -v l="$label" '$1==l{print $2}' "$state")
    [ -n "$plist" ] || exit 3
    printf '%s = {\n\tpath = %s\n\tpid = 4321\n\tlast exit code = 0\n}\n' "$target" "$plist"
    ;;
  bootstrap)
    plist="$2"; base="${plist##*/}"; label="${base%.plist}"
    awk -F'\t' -v l="$label" '$1!=l' "$state" > "$state.tmp" && mv "$state.tmp" "$state"
    printf '%s\t%s\n' "$label" "$plist" >> "$state"
    ;;
  bootout)
    if [ -n "$2" ]; then plist="$2"; base="${plist##*/}"; label="${base%.plist}"; else target="$1"; label="${target##*/}"; fi
    awk -F'\t' -v l="$label" '$1!=l' "$state" > "$state.tmp" && mv "$state.tmp" "$state"
    ;;
  kickstart)
    target="$1"; label="${target##*/}"
    plist=$(awk -F'\t' -v l="$label" '$1==l{print $2}' "$state")
    [ -n "$plist" ] || exit 3
    ;;
esac
`

type svcEnv struct {
	home    string
	gh      string
	state   string
	daemons string
}

// setupSvcEnv — изолированный стенд: HOME, GODPACK_HOME, конфиг с
// ui.port=8999, фейковый launchctl. LaunchDaemons — подменный каталог
// (: настоящий /Library/LaunchDaemons тесты не
// трогают даже stat'ом — remove угадывает домен по наличию plist'а).
func setupSvcEnv(t *testing.T) svcEnv {
	t.Helper()
	home := t.TempDir()
	gh := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", gh)
	t.Setenv("TGTMUX_HOME", "")
	if err := os.WriteFile(filepath.Join(gh, ".godpack.json"),
		[]byte(`{"ui":{"port":8999}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(home, "fake-launchctl.sh")
	if err := os.WriteFile(script, []byte(fakeLaunchctlScript), 0o755); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "launchd-state.tsv")
	t.Setenv("FAKE_LAUNCHD_STATE", state)
	t.Setenv("GODPACK_LAUNCHCTL", script)
	daemons := filepath.Join(home, "LaunchDaemons")
	t.Setenv("GODPACK_LAUNCH_DAEMONS", daemons)
	// Хук webui в CLI-тестах должен быть снят (прямой скан каталога).
	oldHook := scanExternalAddonsHook
	scanExternalAddonsHook = nil
	t.Cleanup(func() {
		scanExternalAddonsHook = oldHook
		addons.SyncExternal(nil)
	})
	return svcEnv{home: home, gh: gh, state: state, daemons: daemons}
}

// writeDiskAddon — манифест дискового аддона в $GODPACK_HOME/.godpack-addons/<id>/.
func writeDiskAddon(t *testing.T, env svcEnv, id, manifest string) string {
	t.Helper()
	dir := filepath.Join(env.gh, ".godpack-addons", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

const workerManifest = `{
  "title": "Worker demo",
  "version": "1",
  "capabilities": ["worker"],
  "pins": { "provides": ["out.wdemo.ping"] },
  "worker": { "binary": "worker/wdemo", "args": ["-v"] }
}`

const plainManifest = `{
  "title": "Plain panel",
  "version": "1",
  "panels": [{ "slot": "overview", "title": "x", "entry": "panel.js" }]
}`

func TestServicesInstallRejects(t *testing.T) {
	env := setupSvcEnv(t)
	writeDiskAddon(t, env, "plain", plainManifest)

	// Не установлен.
	err := addonsServicesInstall([]string{"ghost"})
	if err == nil || !strings.Contains(err.Error(), "не установлен") {
		t.Fatalf("ghost: %v", err)
	}
	// Без capability worker.
	err = addonsServicesInstall([]string{"plain"})
	if err == nil || !strings.Contains(err.Error(), "worker") {
		t.Fatalf("plain: %v", err)
	}
	// Worker объявлен, но binary не существует (инсталлер бинарники не копирует).
	writeDiskAddon(t, env, "wdemo", workerManifest)
	err = addonsServicesInstall([]string{"wdemo"})
	if err == nil || !strings.Contains(err.Error(), "не найден") {
		t.Fatalf("missing binary: %v", err)
	}
	// Plist при отказе не создаётся.
	if _, serr := os.Stat(platform.AddonPlistPath("wdemo")); serr == nil {
		t.Fatal("plist создан при отказе")
	}
}

func TestServicesInstallRemove(t *testing.T) {
	env := setupSvcEnv(t)
	writeDiskAddon(t, env, "wdemo", workerManifest)
	bin := filepath.Join(env.home, "wdemo-worker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := addonsServicesInstall([]string{"wdemo", "--bin", bin}); err != nil {
		t.Fatalf("install: %v", err)
	}
	// Job «загружен» в фейковом домене.
	data, err := os.ReadFile(env.state)
	if err != nil {
		t.Fatal(err)
	}
	plistPath := platform.AddonPlistPath("wdemo")
	if want := "com.godpack.addon.wdemo\t" + plistPath; !strings.Contains(string(data), want) {
		t.Fatalf("state = %q, want %q", data, want)
	}
	// plist: binary, аргументы манифеста, env (UI-порт из конфига +
	// GODPACK_HOME изолированного контура), KeepAlive/RunAtLoad.
	pl, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<string>" + bin + "</string>",
		"<string>-v</string>",
		"<key>GODPACK_UI_PORT</key>", "<string>8999</string>",
		"<key>GODPACK_HOME</key>", "<string>" + env.gh + "</string>",
		"<key>KeepAlive</key>", "<key>RunAtLoad</key>",
		".godpack-addon-wdemo.log",
	} {
		if !strings.Contains(string(pl), want) {
			t.Fatalf("plist без %q:\n%s", want, pl)
		}
	}

	// Remove — job выгружен, plist удалён.
	if err := addonsServicesRemove([]string{"wdemo"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	data, _ = os.ReadFile(env.state)
	if strings.Contains(string(data), "com.godpack.addon.wdemo") {
		t.Fatalf("job не выгружен: %q", data)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("plist не удалён: %v", err)
	}
	// Повторный remove — no-op.
	if err := addonsServicesRemove([]string{"wdemo"}); err != nil {
		t.Fatalf("повторный remove: %v", err)
	}
}

func TestServicesInstallRelativeBinFromAddonDir(t *testing.T) {
	env := setupSvcEnv(t)
	dir := writeDiskAddon(t, env, "wdemo", workerManifest)
	// worker.binary из манифеста — относительно каталога аддона.
	if err := os.MkdirAll(filepath.Join(dir, "worker"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "worker", "wdemo")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := addonsServicesInstall([]string{"wdemo"}); err != nil {
		t.Fatalf("install: %v", err)
	}
	pl, err := os.ReadFile(platform.AddonPlistPath("wdemo"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pl), "<string>"+bin+"</string>") {
		t.Fatalf("binary не разрешён от каталога аддона:\n%s", pl)
	}
}

func TestServicesInstallIsolatedWithoutMockRefused(t *testing.T) {
	env := setupSvcEnv(t)
	writeDiskAddon(t, env, "wdemo", workerManifest)
	bin := filepath.Join(env.home, "wdemo-worker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// GODPACK_HOME изолирован, мок снят — хирургия запрещена.
	t.Setenv("GODPACK_LAUNCHCTL", "")
	err := addonsServicesInstall([]string{"wdemo", "--bin", bin})
	if err == nil || !strings.Contains(err.Error(), "изолиров") {
		t.Fatalf("ожидался отказ изолированного прогона: %v", err)
	}
}

func TestServicesUsageErrors(t *testing.T) {
	setupSvcEnv(t)
	if err := addonsServices(nil); err == nil {
		t.Fatal("ожидалась ошибка usage")
	}
	if err := addonsServices([]string{"nope"}); err == nil {
		t.Fatal("ожидалась ошибка неизвестной подкоманды")
	}
	if err := addonsServicesInstall([]string{}); err == nil {
		t.Fatal("install без id")
	}
	if err := addonsServicesRemove([]string{"Bad_ID"}); err == nil {
		t.Fatal("remove с невалидным id")
	}
	if err := addonsServices([]string{"help"}); err != nil {
		t.Fatalf("help: %v", err)
	}
}

// ---: --system (LaunchDaemon для headless-хостов) ---------------

func TestServicesInstallSystemRemove(t *testing.T) {
	env := setupSvcEnv(t)
	writeDiskAddon(t, env, "wdemo", workerManifest)
	bin := filepath.Join(env.home, "wdemo-worker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := addonsServicesInstall([]string{"wdemo", "--bin", bin, "--system"}); err != nil {
		t.Fatalf("install --system: %v", err)
	}
	// plist — в подменном каталоге LaunchDaemons (не в LaunchAgents).
	daemonPlist := filepath.Join(env.daemons, "com.godpack.addon.wdemo.plist")
	pl, err := os.ReadFile(daemonPlist)
	if err != nil {
		t.Fatalf("daemon plist не создан: %v", err)
	}
	if _, err := os.Stat(platform.AddonPlistPath("wdemo")); err == nil {
		t.Fatal("в system-режиме создан LaunchAgent plist")
	}
	// Содержимое: binary, args манифеста, порт из конфига, GODPACK_HOME
	// (обязателен для root-демона), лог в /var/log, RunAtLoad/KeepAlive.
	for _, want := range []string{
		"<string>com.godpack.addon.wdemo</string>",
		"<string>" + bin + "</string>",
		"<string>-v</string>",
		"<key>GODPACK_UI_PORT</key>", "<string>8999</string>",
		"<key>GODPACK_HOME</key>", "<string>" + env.gh + "</string>",
		"<key>KeepAlive</key>", "<key>RunAtLoad</key>",
		"<string>/var/log/godpack-addon-wdemo.log</string>",
	} {
		if !strings.Contains(string(pl), want) {
			t.Fatalf("daemon plist без %q:\n%s", want, pl)
		}
	}
	// job загружен в system-домен (state фейкового launchctl).
	data, err := os.ReadFile(env.state)
	if err != nil {
		t.Fatal(err)
	}
	if want := "com.godpack.addon.wdemo\t" + daemonPlist; !strings.Contains(string(data), want) {
		t.Fatalf("state = %q, want %q", data, want)
	}

	// Remove — домен угадан: job выгружен, daemon plist удалён.
	if err := addonsServicesRemove([]string{"wdemo"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	data, _ = os.ReadFile(env.state)
	if strings.Contains(string(data), "com.godpack.addon.wdemo") {
		t.Fatalf("job не выгружен: %q", data)
	}
	if _, err := os.Stat(daemonPlist); !os.IsNotExist(err) {
		t.Fatalf("daemon plist не удалён: %v", err)
	}
	// Повторный remove — no-op.
	if err := addonsServicesRemove([]string{"wdemo"}); err != nil {
		t.Fatalf("повторный remove: %v", err)
	}
}

// Изолированный прогон без подменной FS LaunchDaemons — отказ:
// настоящий /Library/LaunchDaemons трогать нельзя.
func TestServicesInstallSystemRefusedWithoutFakeFS(t *testing.T) {
	env := setupSvcEnv(t)
	writeDiskAddon(t, env, "wdemo", workerManifest)
	bin := filepath.Join(env.home, "wdemo-worker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GODPACK_LAUNCH_DAEMONS", "")
	err := addonsServicesInstall([]string{"wdemo", "--bin", bin, "--system"})
	if err == nil || !strings.Contains(err.Error(), "/Library/LaunchDaemons") {
		t.Fatalf("ожидался отказ system-FS: %v", err)
	}
	// Ничего не создано и в LaunchAgents.
	if _, serr := os.Stat(platform.AddonPlistPath("wdemo")); serr == nil {
		t.Fatal("plist создан при отказе")
	}
}
