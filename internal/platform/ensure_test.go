package platform

// ensure_test.go — юнит-тесты EnsureJob/StopJob: идемпотентность,
// гонка bootout→bootstrap с ретраями, отказ на чужой job
//, запрет изолированного прогона. launchctl подменён целиком —
// живой launchd не трогается.

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"os"
	"path/filepath"
)

// fakeLaunchd — мок домена: помнит загруженные job'ы и их plist'ы,
// умеет «зависать» при bootout (для теста таймаута) и падать на
// bootstrap N первых раз (гонка). unavailableDomains — домены,
// отвечающие отказом 125 «Domain does not support specified action»
// (headless-хост без gui/<uid>).
type fakeLaunchd struct {
	mu       sync.Mutex
	jobs     map[string]string // target -> plist path
	exitCode map[string]int
	pid      int
	// bootoutStale: target -> сколько вызовов bootout job «игнорирует».
	bootoutStale map[string]int
	// bootstrapFails: сколько первых bootstrap домена падают.
	bootstrapFails int
	// unavailableDomains: домен -> launchd отказывает на любую операцию.
	unavailableDomains map[string]bool
	calls              []string
	printErr           bool // print отвечает ошибкой (job отсутствует)
}

func newFakeLaunchd() *fakeLaunchd {
	return &fakeLaunchd{
		jobs:               map[string]string{},
		exitCode:           map[string]int{},
		bootoutStale:       map[string]int{},
		unavailableDomains: map[string]bool{},
		bootstrapFails:     0,
		pid:                4242,
	}
}

// domainOfArg — домен из аргумента launchctl: «gui/501/com.x» → «gui/501»,
// «user/501» → «user/501», «system» → «system».
func domainOfArg(arg string) string {
	parts := strings.SplitN(arg, "/", 3)
	if len(parts) >= 2 && (parts[0] == "gui" || parts[0] == "user") {
		return parts[0] + "/" + parts[1]
	}
	return arg
}

func (f *fakeLaunchd) with(t *testing.T) {
	t.Helper()
	withRunCmd(t, f.run)
	oldSleep := sleepFn
	sleeps := 0
	sleepFn = func(time.Duration) { sleeps++ }
	t.Cleanup(func() { sleepFn = oldSleep })
	t.Cleanup(func() {
		if sleeps > 200 {
			t.Fatalf("слишком много ожиданий: %d", sleeps)
		}
	})
}

func (f *fakeLaunchd) run(name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "launchctl" {
		return nil, fmt.Errorf("unexpected command %q", name)
	}
	f.calls = append(f.calls, strings.Join(args, " "))
	joined := strings.Join(args, " ")
	if len(args) > 1 && f.unavailableDomains[domainOfArg(args[1])] {
		return []byte(args[0] + " failed: 125: Domain does not support specified action"),
			fmt.Errorf("exit status 125")
	}
	switch args[0] {
	case "print":
		target := args[1]
		path, ok := f.jobs[target]
		if !ok || f.printErr {
			return nil, fmt.Errorf("no such job")
		}
		return []byte(fmt.Sprintf("%s = {\n\tpath = %s\n\tpid = %d\n\tlast exit code = %d\n}\n",
			target, path, f.pid, f.exitCode[target])), nil
	case "bootout":
		target := args[1]
		if n := f.bootoutStale[target]; n > 0 {
			f.bootoutStale[target] = n - 1
			return nil, nil // job «остаётся» в домене
		}
		delete(f.jobs, target)
		return nil, nil
	case "bootstrap":
		if f.bootstrapFails > 0 {
			f.bootstrapFails--
			return nil, fmt.Errorf("Bootstrap failed: 5: Input/output error")
		}
		f.jobs[args[1]+"/"+plistLabel(args[2])] = args[2]
		return nil, nil
	case "kickstart":
		if _, ok := f.jobs[args[1]]; !ok {
			return nil, fmt.Errorf("no such job")
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected launchctl call: %s", joined)
}

// plistLabel — Label из пути plist'а (com.godpack.litellm.plist →
// com.godpack.litellm); фейк не парсит XML.
func plistLabel(plistPath string) string {
	base := plistPath
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	return strings.TrimSuffix(base, ".plist")
}

func unsetIsolationHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", "")
	t.Setenv("GODPACK_LAUNCHCTL", "")
}

func TestEnsureJobNoopWhenLoaded(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.jobs["gui/501/com.godpack.litellm"] = "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist"
	f.with(t)

	if err := EnsureJob("com.godpack.litellm", "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist"); err != nil {
		t.Fatalf("EnsureJob живого job'а: %v", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "bootout") || strings.HasPrefix(c, "bootstrap") || strings.HasPrefix(c, "kickstart") {
			t.Fatalf("живой job тронут: %s", c)
		}
	}
}

func TestEnsureJobBootstrapsMissing(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.with(t)
	plist := "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist"

	if err := EnsureJob("com.godpack.litellm", plist); err != nil {
		t.Fatalf("EnsureJob отсутствующего job'а: %v", err)
	}
	if f.jobs["gui/501/com.godpack.litellm"] != plist {
		t.Fatalf("job не загружен: %v", f.jobs)
	}
	if !hasCall(f.calls, "kickstart gui/501/com.godpack.litellm") {
		t.Fatalf("нет kickstart: %v", f.calls)
	}
}

func hasCall(calls []string, want string) bool {
	for _, c := range calls {
		if c == want {
			return true
		}
	}
	return false
}

func TestEnsureJobRestartWaitsForDomain(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	plist := "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist"
	f.jobs["gui/501/com.godpack.litellm"] = plist
	f.bootoutStale["gui/501/com.godpack.litellm"] = 3 // job «залипает»
	f.with(t)

	if err := EnsureJobOpts("com.godpack.litellm", plist, EnsureOptions{Restart: true}); err != nil {
		t.Fatalf("EnsureJob --restart: %v", err)
	}
	bootouts := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "bootout") {
			bootouts++
		}
	}
	if bootouts < 2 {
		t.Fatalf("ожидались повторные bootout-попытки,_calls=%v", f.calls)
	}
}

func TestEnsureJobBootstrapRetries(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.bootstrapFails = 3 // гонка: первые bootstrap падают
	f.with(t)
	plist := "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist"

	if err := EnsureJob("com.godpack.litellm", plist); err != nil {
		t.Fatalf("EnsureJob с ретраями bootstrap: %v", err)
	}
	boots := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "bootstrap") {
			boots++
		}
	}
	if boots != 4 {
		t.Fatalf("ожидалось 4 bootstrap (3 падения + успех), было %d: %v", boots, f.calls)
	}
}

func TestEnsureJobBootstrapFailsAfterRetries(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.bootstrapFails = 100
	f.with(t)

	err := EnsureJob("com.godpack.litellm", "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist")
	if err == nil || !strings.Contains(err.Error(), "bootstrap") {
		t.Fatalf("ожидалась ошибка bootstrap, got %v", err)
	}
}

func TestEnsureJobRefusesForeignJob(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.jobs["gui/501/com.godpack.litellm"] = "/elsewhere/com.godpack.litellm.plist"
	f.with(t)

	err := EnsureJob("com.godpack.litellm", "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist")
	if err == nil || !strings.Contains(err.Error(), "another contour") {
		t.Fatalf("ожидался отказ, got %v", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "bootout") || strings.HasPrefix(c, "bootstrap") {
			t.Fatalf("чужой job тронут: %s", c)
		}
	}
}

func TestEnsureJobRefusesIsolatedRun(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", "/tmp/scratch")
	t.Setenv("GODPACK_LAUNCHCTL", "")
	f := newFakeLaunchd()
	f.with(t)

	err := EnsureJob("com.godpack.litellm", "/tmp/scratch/com.godpack.litellm.plist")
	if err == nil || !strings.Contains(err.Error(), "изолиров") {
		t.Fatalf("ожидался отказ изолированного прогона, got %v", err)
	}
}

func TestEnsureJobSystemDomainSudo(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		if name != "sudo" || args[0] != "-n" {
			return nil, fmt.Errorf("ожидался sudo -n, got %s %v", name, args)
		}
		argv := append([]string{"launchctl"}, args[2:]...)
		return f.run(argv[0], argv[1:]...)
	})
	oldSleep := sleepFn
	sleepFn = func(time.Duration) {}
	t.Cleanup(func() { sleepFn = oldSleep })
	plist := "/Library/LaunchDaemons/com.godpack.plist"

	if err := EnsureJobOpts("com.godpack", plist, EnsureOptions{Domain: "system", Sudo: true, Restart: true}); err != nil {
		t.Fatalf("EnsureJob system: %v", err)
	}
	if f.jobs["system/com.godpack"] != plist {
		t.Fatalf("system job не загружен: %v", f.jobs)
	}
}

func TestStopJob(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	plist := "/Users/x/Library/LaunchAgents/com.godpack.litellm.plist"
	f.jobs["gui/501/com.godpack.litellm"] = plist
	f.with(t)

	if err := StopJob("com.godpack.litellm", plist, EnsureOptions{}); err != nil {
		t.Fatalf("StopJob: %v", err)
	}
	if _, ok := f.jobs["gui/501/com.godpack.litellm"]; ok {
		t.Fatalf("job не выгружен: %v", f.jobs)
	}
	// повторный StopJob — no-op
	if err := StopJob("com.godpack.litellm", plist, EnsureOptions{}); err != nil {
		t.Fatalf("StopJob отсутствующего: %v", err)
	}
}

func TestJobInfoParsesPrint(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.jobs["gui/501/com.godpack.litellm"] = "/Users/x/p.plist"
	f.exitCode["gui/501/com.godpack.litellm"] = 78
	f.with(t)

	info := JobInfoOf("com.godpack.litellm", EnsureOptions{})
	if !info.Loaded || info.PID != 4242 || info.LastExitCode != 78 || info.PlistPath != "/Users/x/p.plist" {
		t.Fatalf("JobInfo: %+v", info)
	}
}

// TestScriptsNoInlineLaunchSurgery — grep-критерий: в
// scripts/*.sh нет прямой launchd-хирургии (bootout/bootstrap) — только
// через CLI-шов `godpack platform ensure-job|stop-job`. Комментарии и
// scripts/tests/ не считаются.
func TestScriptsNoInlineLaunchSurgery(t *testing.T) {
	root := "../../scripts"
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Skipf("scripts/ недоступен: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sh") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.Contains(line, "bootout") || strings.Contains(line, " bootstrap ") {
				t.Errorf("%s:%d: inline launchd-хирургия: %s",
					e.Name(), i+1, trimmed)
			}
		}
	}
}

// ---: headless-хост, gui/<uid>-домена нет ---------------------------

func headlessFake(t *testing.T) *fakeLaunchd {
	t.Helper()
	unsetIsolationHome(t)
	f := newFakeLaunchd()
	f.unavailableDomains[fmt.Sprintf("gui/%d", os.Getuid())] = true
	f.with(t)
	return f
}

func userTarget(label string) string {
	return fmt.Sprintf("user/%d/%s", os.Getuid(), label)
}

// Контракт: фейк отказывает на gui/<uid> и принимает
// user/<uid> → job установлен (plist-логика не меняется).
func TestEnsureJobHeadlessFallsBackToUserDomain(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	f := headlessFake(t)
	label := "com.godpack.addon.esllimits"
	plist := "/Users/x/Library/LaunchAgents/" + label + ".plist"

	if err := EnsureJob(label, plist); err != nil {
		t.Fatalf("EnsureJob на headless-хосте: %v", err)
	}
	if f.jobs[userTarget(label)] != plist {
		t.Fatalf("job не загружен в user-домен: %v", f.jobs)
	}
	if !hasCall(f.calls, "kickstart "+userTarget(label)) {
		t.Fatalf("нет kickstart в user-домен: %v", f.calls)
	}
	// gui-домен недоступен — ретраи в него бессмысленны: ровно одна попытка.
	guiBoots := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "bootstrap gui/") {
			guiBoots++
		}
	}
	if guiBoots != 1 {
		t.Fatalf("ожидался 1 bootstrap gui (домен недоступен), было %d: %v", guiBoots, f.calls)
	}
}

// Оба домена отказали — ошибка перечисляет обе попытки.
func TestEnsureJobHeadlessBothDomainsRefuse(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	f := headlessFake(t)
	f.unavailableDomains[fmt.Sprintf("user/%d", os.Getuid())] = true

	err := EnsureJob("com.godpack.addon.esllimits", "/Users/x/p.plist")
	if err == nil {
		t.Fatal("ожидалась ошибка при недоступных gui и user доменах")
	}
	for _, want := range []string{
		fmt.Sprintf("gui/%d", os.Getuid()),
		fmt.Sprintf("user/%d", os.Getuid()),
		"Domain does not support specified action",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("ошибка без %q: %v", want, err)
		}
	}
}

// JobInfoOf на headless находит job в user/<uid> и запоминает домен.
func TestJobInfoHeadlessUserDomain(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	f := headlessFake(t)
	label := "com.godpack.addon.esllimits"
	plist := "/Users/x/p.plist"
	f.jobs[userTarget(label)] = plist

	info := JobInfoOf(label, EnsureOptions{})
	if !info.Loaded || info.Domain != fmt.Sprintf("user/%d", os.Getuid()) || info.PlistPath != plist {
		t.Fatalf("JobInfo: %+v", info)
	}
}

// Рестарт job'а из user-домена: bootout/bootstrap/kickstart — в user,
// gui-домен не дёргается вовсе (домен «запомнен» по найденному job'у).
func TestEnsureJobHeadlessRestartStaysInUserDomain(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	f := headlessFake(t)
	label := "com.godpack.addon.esllimits"
	// фейк выводит label из имени plist — путь обязан соответствовать.
	plist := "/Users/x/Library/LaunchAgents/" + label + ".plist"
	f.jobs[userTarget(label)] = plist

	err := EnsureJobOpts(label, plist, EnsureOptions{Restart: true})
	if err != nil {
		t.Fatalf("restart на headless: %v", err)
	}
	if f.jobs[userTarget(label)] != plist {
		t.Fatalf("job не перезалит в user-домен: %v", f.jobs)
	}
	if !hasCall(f.calls, "bootout "+userTarget(label)) || !hasCall(f.calls, "kickstart "+userTarget(label)) {
		t.Fatalf("нет bootout/kickstart в user-домен: %v", f.calls)
	}
	for _, c := range f.calls {
		if strings.Contains(c, " gui/") && strings.HasPrefix(c, "bootstrap") {
			t.Fatalf("рестарт тянулся в недоступный gui-домен: %s", c)
		}
	}
}

// StopJob на headless выгружает job из user-домена.
func TestStopJobHeadless(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	f := headlessFake(t)
	label := "com.godpack.addon.esllimits"
	plist := "/Users/x/p.plist"
	f.jobs[userTarget(label)] = plist

	if err := StopJob(label, plist, EnsureOptions{}); err != nil {
		t.Fatalf("StopJob на headless: %v", err)
	}
	if _, ok := f.jobs[userTarget(label)]; ok {
		t.Fatalf("job не выгружен: %v", f.jobs)
	}
}

// : подменённый launchctl означает полную симуляцию launchd —
// sudo-префикс не применяется (scratch-прогоны system-домена работают
// без passwordless sudo). Без подмены — прежний `sudo -n`.
func TestRunLaunchdSkipsSudoWhenMocked(t *testing.T) {
	var gotName string
	var gotArgs []string
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		gotName, gotArgs = name, args
		return nil, nil
	})

	t.Setenv("GODPACK_LAUNCHCTL", "/fake/launchctl")
	runLaunchd(EnsureOptions{Sudo: true}, "print", "system/com.godpack")
	if gotName != "/fake/launchctl" {
		t.Fatalf("с моком ждали launchctl без sudo: %s %v", gotName, gotArgs)
	}

	t.Setenv("GODPACK_LAUNCHCTL", "")
	runLaunchd(EnsureOptions{Sudo: true}, "print", "system/com.godpack")
	if gotName != "sudo" || len(gotArgs) < 3 || gotArgs[0] != "-n" || gotArgs[1] != "launchctl" {
		t.Fatalf("без мока ждали sudo -n launchctl: %s %v", gotName, gotArgs)
	}

	// Без Sudo префикса нет в обоих режимах.
	t.Setenv("GODPACK_LAUNCHCTL", "/fake/launchctl")
	runLaunchd(EnsureOptions{}, "print", "gui/501/com.godpack")
	if gotName != "/fake/launchctl" {
		t.Fatalf("без Sudo ждали launchctl: %s %v", gotName, gotArgs)
	}
}
