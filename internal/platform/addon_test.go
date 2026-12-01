package platform

// addon_test.go — сервис воркера аддона:
// рендер plist, install/remove через мок launchd (живой launchd не
// трогается — fakeLaunchd из ensure_test.go). System-домен —
// на подменной FS LaunchDaemons (GODPACK_LAUNCH_DAEMONS): настоящий
// /Library/LaunchDaemons в тестах не трогается вовсе.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddonLabelAndPlistPath(t *testing.T) {
	if got := AddonLabel("esllimits"); got != "com.godpack.addon.esllimits" {
		t.Fatalf("label = %q", got)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	want := filepath.Join(home, "Library", "LaunchAgents", "com.godpack.addon.demo.plist")
	if got := AddonPlistPath("demo"); got != want {
		t.Fatalf("plist = %q, want %q", got, want)
	}
}

func TestRenderAddonPlist(t *testing.T) {
	p := RenderAddonPlist(AddonJobSpec{
		ID:      "esllimits",
		Binary:  "/opt/w/esllimits-worker",
		Args:    []string{"-ui", "http://127.0.0.1:8080"},
		Env:     map[string]string{"GODPACK_UI_PORT": "8080", "AAA": "1"},
		LogPath: "/tmp/esl.log",
	})
	for _, want := range []string{
		"<string>com.godpack.addon.esllimits</string>",
		"<string>/opt/w/esllimits-worker</string>",
		"<string>-ui</string>",
		"<string>http://127.0.0.1:8080</string>",
		"<key>RunAtLoad</key>",
		"<key>KeepAlive</key>",
		"<key>EnvironmentVariables</key>",
		"<key>GODPACK_UI_PORT</key>",
		"<string>8080</string>",
		"<key>StandardOutPath</key>",
		"<string>/tmp/esl.log</string>",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("plist без %q:\n%s", want, p)
		}
	}
	// env-ключи отсортированы (детерминированный рендер).
	if strings.Index(p, "<key>AAA</key>") > strings.Index(p, "<key>GODPACK_UI_PORT</key>") {
		t.Fatalf("env не отсортирован:\n%s", p)
	}
	// Минимальная форма: без args/env/log.
	min := RenderAddonPlist(AddonJobSpec{ID: "x", Binary: "/b"})
	if strings.Contains(min, "EnvironmentVariables") || strings.Contains(min, "StandardOutPath") {
		t.Fatalf("минимальный plist с лишними ключами:\n%s", min)
	}
}

func TestInstallRemoveAddonJob(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.with(t)

	home, _ := os.UserHomeDir()
	spec := AddonJobSpec{
		ID:      "demo",
		Binary:  filepath.Join(home, "worker-bin"),
		Env:     map[string]string{"GODPACK_UI_PORT": "8080"},
		LogPath: filepath.Join(home, "demo.log"),
	}
	if err := InstallAddonJob(spec); err != nil {
		t.Fatalf("InstallAddonJob: %v", err)
	}
	label := AddonLabel("demo")
	target := fmt.Sprintf("gui/%d/%s", os.Getuid(), label)
	plistPath := AddonPlistPath("demo")
	if f.jobs[target] != plistPath {
		t.Fatalf("job не загружен: %v", f.jobs)
	}
	// plist записан на диск с нужным содержимым.
	data, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("plist не записан: %v", err)
	}
	for _, want := range []string{label, spec.Binary, "KeepAlive", "GODPACK_UI_PORT"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("plist без %q", want)
		}
	}
	if !hasCall(f.calls, "kickstart "+target) {
		t.Fatalf("нет kickstart: %v", f.calls)
	}

	// Повторная установка — рестарт (bootout → bootstrap), новый binary.
	spec.Binary = filepath.Join(home, "worker-bin-v2")
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	if err := InstallAddonJob(spec); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	var sawBootout, sawBootstrap bool
	for _, c := range f.calls {
		sawBootout = sawBootout || strings.HasPrefix(c, "bootout")
		sawBootstrap = sawBootstrap || strings.HasPrefix(c, "bootstrap")
	}
	if !sawBootout || !sawBootstrap {
		t.Fatalf("reinstall без рестарта: %v", f.calls)
	}
	data, _ = os.ReadFile(plistPath)
	if !strings.Contains(string(data), "worker-bin-v2") {
		t.Fatal("plist не обновлён при reinstall")
	}

	// Remove — job выгружен, plist удалён.
	if err := RemoveAddonJob("demo"); err != nil {
		t.Fatalf("RemoveAddonJob: %v", err)
	}
	if _, ok := f.jobs[target]; ok {
		t.Fatalf("job не выгружен: %v", f.jobs)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("plist не удалён: %v", err)
	}
	// Повторный remove — no-op.
	if err := RemoveAddonJob("demo"); err != nil {
		t.Fatalf("повторный remove: %v", err)
	}
}

func TestInstallAddonJobValidation(t *testing.T) {
	if err := InstallAddonJob(AddonJobSpec{ID: "x"}); err == nil {
		t.Fatal("ожидалась ошибка без Binary")
	}
	if err := InstallAddonJob(AddonJobSpec{Binary: "/b"}); err == nil {
		t.Fatal("ожидалась ошибка без ID")
	}
}

func TestInstallAddonJobIsolatedRefused(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", "/tmp/scratch-addon-svc")
	t.Setenv("GODPACK_LAUNCHCTL", "")
	f := newFakeLaunchd()
	f.with(t)
	err := InstallAddonJob(AddonJobSpec{ID: "demo", Binary: "/tmp/b"})
	if err == nil || !strings.Contains(err.Error(), "изолиров") {
		t.Fatalf("ожидался отказ изолированного прогона, got %v", err)
	}
}

// ---: system-домен (LaunchDaemon для headless-хостов) -----------

func TestAddonDaemonPlistPathAndSystemLog(t *testing.T) {
	t.Setenv(launchDaemonsDirEnv, "")
	if got := AddonDaemonPlistPath("demo"); got != "/Library/LaunchDaemons/com.godpack.addon.demo.plist" {
		t.Fatalf("daemon plist = %q", got)
	}
	dir := t.TempDir()
	t.Setenv(launchDaemonsDirEnv, dir)
	if got := AddonDaemonPlistPath("demo"); got != filepath.Join(dir, "com.godpack.addon.demo.plist") {
		t.Fatalf("daemon plist (подмена) = %q", got)
	}
	if got := AddonSystemLogPath("demo"); got != "/var/log/godpack-addon-demo.log" {
		t.Fatalf("system log = %q", got)
	}
}

// withFakeSystemLaunchd — fakeLaunchd под sudo-обёрткой: system-домен
// ходит через `sudo -n launchctl` (GODPACK_LAUNCHCTL пуст — runLaunchd
// оставляет префикс), мок снимает префикс и считает sudo-вызовы.
func withFakeSystemLaunchd(t *testing.T, f *fakeLaunchd) *int {
	t.Helper()
	sudoCalls := 0
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		if name == "sudo" && len(args) > 2 && args[0] == "-n" {
			sudoCalls++
			return f.run(args[1], args[2:]...)
		}
		return f.run(name, args...)
	})
	oldSleep := sleepFn
	sleepFn = func(time.Duration) {}
	t.Cleanup(func() { sleepFn = oldSleep })
	return &sudoCalls
}

func TestInstallRemoveSystemAddonJob(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	daemons := filepath.Join(t.TempDir(), "LaunchDaemons")
	t.Setenv(launchDaemonsDirEnv, daemons)
	f := newFakeLaunchd()
	sudoCalls := withFakeSystemLaunchd(t, f)

	label := AddonLabel("demo")
	plistPath := filepath.Join(daemons, label+".plist")
	spec := AddonJobSpec{
		ID: "demo", Binary: "/tmp/demo-worker", System: true,
		Env:     map[string]string{"GODPACK_HOME": "/Users/x", "GODPACK_UI_PORT": "8999"},
		LogPath: AddonSystemLogPath("demo"),
	}
	if err := InstallAddonJob(spec); err != nil {
		t.Fatalf("InstallAddonJob system: %v", err)
	}
	// job в system-домене, хирургия — через sudo -n.
	if f.jobs["system/"+label] != plistPath {
		t.Fatalf("system job не загружен: %v", f.jobs)
	}
	if *sudoCalls == 0 {
		t.Fatalf("system-домен без sudo-префикса: %v", f.calls)
	}
	if !hasCall(f.calls, "kickstart system/"+label) {
		t.Fatalf("нет kickstart в system-домен: %v", f.calls)
	}
	// plist — в подменной FS LaunchDaemons, 0644, с содержимым.
	st, err := os.Stat(plistPath)
	if err != nil {
		t.Fatalf("daemon plist не записан: %v", err)
	}
	if st.Mode().Perm() != 0644 {
		t.Fatalf("daemon plist perm = %v, want 644", st.Mode().Perm())
	}
	data, _ := os.ReadFile(plistPath)
	for _, want := range []string{label, "/tmp/demo-worker", "KeepAlive", "RunAtLoad",
		"GODPACK_HOME", "/var/log/godpack-addon-demo.log"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("daemon plist без %q:\n%s", want, data)
		}
	}

	// Повторная установка — рестарт (bootout → bootstrap), новый binary.
	spec.Binary = "/tmp/demo-worker-v2"
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	if err := InstallAddonJob(spec); err != nil {
		t.Fatalf("reinstall system: %v", err)
	}
	var sawBootout, sawBootstrap bool
	for _, c := range f.calls {
		sawBootout = sawBootout || strings.HasPrefix(c, "bootout system/"+label)
		sawBootstrap = sawBootstrap || strings.HasPrefix(c, "bootstrap system ")
	}
	if !sawBootout || !sawBootstrap {
		t.Fatalf("reinstall без рестарта в system-домене: %v", f.calls)
	}
	data, _ = os.ReadFile(plistPath)
	if !strings.Contains(string(data), "demo-worker-v2") {
		t.Fatal("daemon plist не обновлён при reinstall")
	}

	// Remove — домен «угадан» по daemon-plist: выгрузка system, plist
	// удалён; user-домена хирургия не касается вовсе.
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	if err := RemoveAddonJob("demo"); err != nil {
		t.Fatalf("RemoveAddonJob system: %v", err)
	}
	if _, ok := f.jobs["system/"+label]; ok {
		t.Fatalf("system job не выгружен: %v", f.jobs)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("daemon plist не удалён: %v", err)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "gui/") || strings.Contains(c, "user/") {
			t.Fatalf("remove тянулся в user-домен: %s", c)
		}
	}
	// Повторный remove — no-op.
	if err := RemoveAddonJob("demo"); err != nil {
		t.Fatalf("повторный remove system: %v", err)
	}
}

// Переходный кейс: существуют оба plist'а (agent + daemon),
// job'ы загружены в обоих доменах — remove пробует оба и убирает всё.
func TestRemoveAddonJobBothDomains(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	daemons := t.TempDir()
	t.Setenv(launchDaemonsDirEnv, daemons)
	f := newFakeLaunchd()
	withFakeSystemLaunchd(t, f)

	label := AddonLabel("demo")
	agentPlist := AddonPlistPath("demo")
	daemonPlist := filepath.Join(daemons, label+".plist")
	if err := os.MkdirAll(filepath.Dir(agentPlist), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentPlist, []byte("<plist/>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemonPlist, []byte("<plist/>"), 0644); err != nil {
		t.Fatal(err)
	}
	agentTarget := fmt.Sprintf("gui/%d/%s", os.Getuid(), label)
	f.jobs[agentTarget] = agentPlist
	f.jobs["system/"+label] = daemonPlist

	if err := RemoveAddonJob("demo"); err != nil {
		t.Fatalf("RemoveAddonJob (оба домена): %v", err)
	}
	if _, ok := f.jobs[agentTarget]; ok {
		t.Fatalf("user job не выгружен: %v", f.jobs)
	}
	if _, ok := f.jobs["system/"+label]; ok {
		t.Fatalf("system job не выгружен: %v", f.jobs)
	}
	if _, err := os.Stat(agentPlist); !os.IsNotExist(err) {
		t.Fatalf("agent plist не удалён: %v", err)
	}
	if _, err := os.Stat(daemonPlist); !os.IsNotExist(err) {
		t.Fatalf("daemon plist не удалён: %v", err)
	}
}

// Боевой путь записи (подмены FS нет, runCmd мокирован целиком): plist
// ставится `sudo -n install` с каноническими владельцем/правами в
// настоящий /Library/LaunchDaemons — и ни один файл там не создаётся
// самим тестом.
func TestInstallSystemAddonJobSudoInstall(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	t.Setenv(launchDaemonsDirEnv, "")
	f := newFakeLaunchd()
	var installArgs []string
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		if name == "sudo" && len(args) > 2 && args[0] == "-n" && args[1] == "install" {
			installArgs = args
			return nil, nil
		}
		if name == "sudo" && len(args) > 2 && args[0] == "-n" {
			return f.run(args[1], args[2:]...)
		}
		return f.run(name, args...)
	})
	oldSleep := sleepFn
	sleepFn = func(time.Duration) {}
	t.Cleanup(func() { sleepFn = oldSleep })

	spec := AddonJobSpec{ID: "demo", Binary: "/tmp/demo-worker", System: true,
		LogPath: AddonSystemLogPath("demo")}
	if err := InstallAddonJob(spec); err != nil {
		t.Fatalf("InstallAddonJob system (боевой путь): %v", err)
	}
	joined := strings.Join(installArgs, " ")
	for _, want := range []string{
		"-o root", "-g wheel", "-m 644",
		"/Library/LaunchDaemons/com.godpack.addon.demo.plist",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("sudo install без %q: %s", want, joined)
		}
	}
	if f.jobs["system/com.godpack.addon.demo"] != "/Library/LaunchDaemons/com.godpack.addon.demo.plist" {
		t.Fatalf("system job не загружен: %v", f.jobs)
	}
}

// -гейт: изолированный прогон с подменённым launchctl, но без
// подменной FS LaunchDaemons — отказ до каких-либо внешних команд.
func TestInstallSystemAddonJobGuardIsolated(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", "/tmp/scratch-addon-sys")
	t.Setenv("GODPACK_LAUNCHCTL", "/bin/echo")
	t.Setenv(launchDaemonsDirEnv, "")
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		t.Fatalf("внешняя команда %s %v несмотря на отказ", name, args)
		return nil, nil
	})
	err := InstallAddonJob(AddonJobSpec{ID: "demo", Binary: "/tmp/b", System: true})
	if err == nil || !strings.Contains(err.Error(), "/Library/LaunchDaemons") {
		t.Fatalf("ожидался отказ system-FS, got %v", err)
	}
}

// Тот же гейт без изоляции: подменённый launchctl означает симуляцию —
// настоящий /Library/LaunchDaemons трогать нельзя.
func TestInstallSystemAddonJobGuardMockedLaunchctl(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	t.Setenv("GODPACK_LAUNCHCTL", "/bin/echo")
	t.Setenv(launchDaemonsDirEnv, "")
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		t.Fatalf("внешняя команда %s %v несмотря на отказ", name, args)
		return nil, nil
	})
	err := InstallAddonJob(AddonJobSpec{ID: "demo", Binary: "/tmp/b", System: true})
	if err == nil || !strings.Contains(err.Error(), "/Library/LaunchDaemons") {
		t.Fatalf("ожидался отказ system-FS при моке launchctl, got %v", err)
	}
}

// Remove при существующем daemon-plist в изолированном прогоне без
// env-подмены запрещён — гейт срабатывает до bootout/удаления (шов
// launchDaemonsDir: каталог «настоящий», но в tmp).
func TestRemoveSystemAddonJobGuard(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	daemons := t.TempDir()
	plistPath := filepath.Join(daemons, AddonLabel("demo")+".plist")
	if err := os.WriteFile(plistPath, []byte("<plist/>"), 0644); err != nil {
		t.Fatal(err)
	}
	oldDir := launchDaemonsDir
	launchDaemonsDir = func() string { return daemons }
	t.Cleanup(func() { launchDaemonsDir = oldDir })

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", "/tmp/scratch-addon-sys")
	t.Setenv("GODPACK_LAUNCHCTL", "/bin/echo")
	t.Setenv(launchDaemonsDirEnv, "")
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		t.Fatalf("внешняя команда %s %v несмотря на отказ", name, args)
		return nil, nil
	})
	err := RemoveAddonJob("demo")
	if err == nil || !strings.Contains(err.Error(), "/Library/LaunchDaemons") {
		t.Fatalf("ожидался отказ system-FS при remove, got %v", err)
	}
	// plist не тронут.
	if _, serr := os.Stat(plistPath); serr != nil {
		t.Fatalf("daemon plist удалён несмотря на отказ: %v", serr)
	}
}
