package main

// container_session_test.go — P1.3: фильтрованный конфиг, план контейнера,
// сидинг HOME и doctor-сверка. Docker не требуется.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func containerHarnessCfg(t *testing.T, harness string) *Config {
	t.Helper()
	raw := fmt.Sprintf(`{"sessions":{"proj":{"path":%q,"container":true,"harness":%q}}}`,
		t.TempDir(), harness)
	var cfg Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return &cfg
}

func TestContainerHarnessError(t *testing.T) {
	cases := []struct {
		name string
		cfg  *Config
		want bool
	}{
		{"container+generic", containerHarnessCfg(t, "generic"), false}, // P3: поддержан
		{"container+opencode", containerHarnessCfg(t, "opencode"), true},
		{"container+claudecode", containerHarnessCfg(t, "claudecode"), false},
	}
	for _, c := range cases {
		err := containerHarnessError(c.cfg.Sessions["proj"])
		if (err != nil) != c.want {
			t.Errorf("%s: err=%v want=%v", c.name, err, c.want)
		}
		if err != nil && !strings.Contains(err.Error(), "opencode") {
			t.Errorf("%s: unclear error: %v", c.name, err)
		}
	}
	var host Config
	json.Unmarshal([]byte(`{"sessions":{"p":{"path":"/p","harness":"generic"}}}`), &host)
	if err := containerHarnessError(host.Sessions["p"]); err != nil {
		t.Errorf("host generic must be allowed: %v", err)
	}
	if err := containerHarnessError(nil); err != nil {
		t.Errorf("nil info: %v", err)
	}
}

func TestContainerHarnessErrorForRequested(t *testing.T) {
	cfg := containerHarnessCfg(t, "claudecode")
	info := cfg.Sessions["proj"]
	if err := containerHarnessErrorFor(info, "generic"); err != nil {
		t.Errorf("requested generic must be allowed (P3): %v", err)
	}
	if err := containerHarnessErrorFor(info, "opencode"); err == nil {
		t.Error("requested opencode must be rejected")
	}
	if err := containerHarnessErrorFor(info, "claudecode"); err != nil {
		t.Errorf("requested claudecode: %v", err)
	}
	if err := containerHarnessErrorFor(info, ""); err != nil {
		t.Errorf("empty requested must use session harness: %v", err)
	}
}

func TestSpawnRejectsContainerExplicitOpencode(t *testing.T) {
	isolateHome(t)
	cfg := containerHarnessCfg(t, "claudecode")
	if _, err := spawnSessionImpl(cfg, SpawnRequest{Session: "proj", Harness: "opencode"}); err == nil || !strings.Contains(err.Error(), "opencode") {
		t.Fatalf("spawn must reject explicit opencode, got %v", err)
	}
}

func TestStartDetachedRejectsContainerExplicitOpencode(t *testing.T) {
	home := isolateHome(t)
	raw := fmt.Sprintf(`{"bot_token":"x","chat_id":1,"sessions":{"proj":{"path":%q,"container":true}}}`, home)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initConfigStore(); err != nil {
		t.Fatalf("initConfigStore: %v", err)
	}
	if err := startDetachedHarness("proj", home, "", "opencode"); err == nil || !strings.Contains(err.Error(), "opencode") {
		t.Fatalf("startDetached must reject explicit opencode, got %v", err)
	}
}

func TestDeliverRejectsContainerOpencode(t *testing.T) {
	isolateHome(t)
	cfg := containerHarnessCfg(t, "opencode")
	if _, err := deliverUserTextImpl(cfg, "proj", "hi", eventlog.SourceTelegram, nil); err == nil || !strings.Contains(err.Error(), "opencode") {
		t.Fatalf("deliver must reject container+opencode, got %v", err)
	}
}

func TestRestartRejectsContainerOpencode(t *testing.T) {
	isolateHome(t)
	cfg := containerHarnessCfg(t, "opencode")
	if err := restartSessionCore(cfg, "proj"); err == nil || !strings.Contains(err.Error(), "opencode") {
		t.Fatalf("restart must reject container+opencode, got %v", err)
	}
}

func testContainerCfg(t *testing.T) *Config {
	t.Helper()
	var cfg Config
	raw := `{
	  "bot_token":"BOT",
	  "chat_id":1,
	  "group_id":-100,
	  "enabled":false,
	  "default_backend":"glm",
	  "backends":{
	    "ds":{"ANTHROPIC_AUTH_TOKEN":"DSTOKEN","ANTHROPIC_BASE_URL":"https://ds"},
	    "kimi":{"ANTHROPIC_AUTH_TOKEN":"KIMITOKEN"},
	    "glm":{"ANTHROPIC_BASE_URL":"https://glm"}
	  },
	  "sessions":{
	    "proj":{"path":"/p/proj","backend":"ds","container":true},
	    "other":{"path":"/p/other","backend":"kimi"}
	  },
	  "permissions":{
	    "owner":"maxim",
	    "projects":{
	      "proj":{"agent":{"autonomy":"gated"}},
	      "other":{"agent":{"autonomy":"full"}}
	    }
	  }
	}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return &cfg
}

func TestWriteContainerConfigFilters(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := writeContainerConfig(cfg, "proj", path); err != nil {
		t.Fatalf("writeContainerConfig: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "KIMITOKEN") || strings.Contains(text, "other") {
		t.Fatalf("filtered config leaks other session/backend: %s", text)
	}
	//: боевой bot-токен не покидает host — ни значения, ни ключа.
	if strings.Contains(text, "BOT") || strings.Contains(text, "bot_token") {
		t.Fatalf("filtered config leaks bot token: %s", text)
	}
	if !strings.Contains(text, "DSTOKEN") || !strings.Contains(text, "\"proj\"") {
		t.Fatalf("filtered config missing own backend/session: %s", text)
	}
	if !strings.Contains(text, `"autonomy": "gated"`) {
		t.Fatalf("filtered config must keep own project autonomy (gated): %s", text)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0600 {
		t.Fatalf("config perm = %o, want 600", fi.Mode().Perm())
	}

	// (parent 41db811): политика доступа своей сессии
	// доезжает до контейнера, чужие проекты — нет.
	var filtered Config
	if err := json.Unmarshal(data, &filtered); err != nil {
		t.Fatalf("filtered config: %v", err)
	}
	if filtered.Permissions.Owner != "maxim" {
		t.Fatalf("owner = %q", filtered.Permissions.Owner)
	}
	pp, ok := filtered.Permissions.Projects["proj"]
	if !ok || pp.Agent.Autonomy != "gated" {
		t.Fatalf("own permissions = %+v", filtered.Permissions.Projects)
	}
	if _, ok := filtered.Permissions.Projects["other"]; ok {
		t.Fatalf("foreign project permissions leaked: %+v", filtered.Permissions.Projects)
	}
}

func TestContainerSpecFor(t *testing.T) {
	home := isolateHome(t)
	cfg := testContainerCfg(t)
	spec, err := containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatalf("containerSpecFor: %v", err)
	}
	if spec.Image != container.DefaultImage {
		t.Fatalf("image = %q, want default", spec.Image)
	}
	if !strings.HasPrefix(spec.GodpackHome, filepath.Join(home, ".godpack-containers", "proj")) {
		t.Fatalf("gp home = %q", spec.GodpackHome)
	}
	if spec.SessionHome != filepath.Join(spec.GodpackHome, "..", "home") &&
		!strings.Contains(spec.SessionHome, ".godpack-containers/proj/home") {
		t.Fatalf("session home = %q", spec.SessionHome)
	}
	cfg.Container.Image = "godpack-agent:test"
	spec2, _ := containerSpecFor(cfg, "proj", "/p/proj")
	if spec2.Image != "godpack-agent:test" {
		t.Fatalf("image override = %q", spec2.Image)
	}
	if _, err := containerSpecFor(cfg, "other", "/p/other"); err == nil {
		t.Fatal("want error for host session")
	}
}

func TestContainerSpecForMapsLimits(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	// Пусто — дефолты на стороне Spec.RunArgs (пустые поля в Spec).
	spec, err := containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatalf("containerSpecFor: %v", err)
	}
	if spec.Memory != "" || spec.CPUs != "" || spec.PidsLimit != 0 {
		t.Fatalf("empty config limits must stay empty (defaults in RunArgs): %+v", spec)
	}
	cfg.Container.Limits = config.ContainerLimits{Memory: "8g", CPUs: "4", Pids: 1024}
	spec, err = containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatalf("containerSpecFor: %v", err)
	}
	if spec.Memory != "8g" || spec.CPUs != "4" || spec.PidsLimit != 1024 {
		t.Fatalf("limits not mapped: %+v", spec)
	}
}

func TestLinuxGodpackPath(t *testing.T) {
	old := godpackPath
	godpackPath = filepath.Join(t.TempDir(), "godpack")
	t.Cleanup(func() { godpackPath = old })
	got := linuxGodpackPath()
	want := filepath.Join(filepath.Dir(godpackPath), container.LinuxBinaryName(runtime.GOARCH))
	if got != want {
		t.Fatalf("linuxGodpackPath = %q, want %q", got, want)
	}
}

func TestSeedContainerClaudeHome(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(path, []byte(`{"keep":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := seedContainerClaudeHome(home, "/p/proj"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var got map[string]interface{}
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["keep"] != true {
		t.Fatal("existing key lost")
	}
	if got["hasCompletedOnboarding"] != true {
		t.Fatalf("onboarding not seeded: %v", got)
	}
	projects, _ := got["projects"].(map[string]interface{})
	entry, _ := projects["/p/proj"].(map[string]interface{})
	if entry == nil || entry["hasTrustDialogAccepted"] != true {
		t.Fatalf("trust not seeded: %v", got["projects"])
	}
}

func TestPrepareContainerState(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	spec, err := containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareContainerState(cfg, "proj", spec); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	for _, p := range []string{
		spec.GodpackHome,
		spec.SessionHome,
		filepath.Join(spec.GodpackHome, ".godpack.json"),
		filepath.Join(spec.SessionHome, ".claude.json"),
		filepath.Join(spec.SessionHome, ".claude", "settings.json"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("missing %s: %v", p, err)
		}
	}
	hooks, err := os.ReadFile(filepath.Join(spec.SessionHome, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hooks), "/usr/local/bin/godpack hook") {
		t.Fatalf("container hooks missing: %s", hooks)
	}
	if !strings.Contains(string(hooks), `"skipDangerousModePermissionPrompt": true`) {
		t.Fatalf("bypass prompt flag missing: %s", hooks)
	}
	claudeCfg, err := os.ReadFile(filepath.Join(spec.SessionHome, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(claudeCfg), `"bypassPermissionsModeAccepted": true`) {
		t.Fatalf("bypass acceptance missing: %s", claudeCfg)
	}
}

func TestTranscriptPathForContainerSession(t *testing.T) {
	isolateHome(t)
	work := "/tmp/godpack-transcript-project"
	_, _, home := container.SessionDirs(paths.Home(), "gp-e2e")
	dir := filepath.Join(home, ".claude", "projects", claudecode.EncodeProjectPath(work))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(want, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := transcriptPathForSession("gp-e2e", &SessionInfo{Path: work, Container: &config.ContainerRef{Enabled: true}})
	if got != want {
		t.Fatalf("container transcript = %q, want %q", got, want)
	}
}

// C: /last не должен угадывать транскрипт по «самому свежему
// *.jsonl» в общем каталоге проекта — указатель сессии приоритетнее.
func TestTranscriptPathForSessionPrefersPointer(t *testing.T) {
	isolateHome(t)
	work := t.TempDir()
	name := "ptr-session"

	// Отвлекающий «свежий» транскрипт в каталоге проекта.
	dir := filepath.Join(os.Getenv("HOME"), ".claude", "projects", claudecode.EncodeProjectPath(work))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "decoy.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Точный транскрипт сессии (указатель, как от SessionStart-хука).
	target := filepath.Join(t.TempDir(), "real.jsonl")
	if err := os.WriteFile(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := hooks.WriteTranscriptPointer(name, target); err != nil {
		t.Fatal(err)
	}

	if got := transcriptPathForSession(name, &SessionInfo{Path: work}); got != target {
		t.Fatalf("transcriptPathForSession = %q, want pointer target %q", got, target)
	}

	// Без указателя — прежний fallback (свежий *.jsonl).
	if got := transcriptPathForSession("no-pointer", &SessionInfo{Path: work}); got == "" {
		t.Fatalf("fallback findTranscriptPath returned empty")
	}
}

func TestStartClaudePaneRoutes(t *testing.T) {
	cfg := testContainerCfg(t)
	var containerCalls, hostCalls int
	oldC, oldH := startContainerPaneFn, createTmuxSessionFn
	startContainerPaneFn = func(*Config, string, string, bool) error { containerCalls++; return nil }
	createTmuxSessionFn = func(string, string, string, bool) error { hostCalls++; return nil }
	t.Cleanup(func() { startContainerPaneFn, createTmuxSessionFn = oldC, oldH })

	if err := startClaudePane(cfg, "proj", "/p/proj", "claude-proj", false); err != nil {
		t.Fatal(err)
	}
	if containerCalls != 1 || hostCalls != 0 {
		t.Fatalf("container session routed wrong: container=%d host=%d", containerCalls, hostCalls)
	}
	if err := startClaudePane(cfg, "other", "/p/other", "claude-other", false); err != nil {
		t.Fatal(err)
	}
	if hostCalls != 1 {
		t.Fatalf("host session routed wrong: container=%d host=%d", containerCalls, hostCalls)
	}
	if err := startClaudePane(nil, "x", "/w", "claude-x", false); err != nil {
		t.Fatal(err)
	}
	if hostCalls != 2 {
		t.Fatalf("nil config must take host path: host=%d", hostCalls)
	}
}

func TestStartContainerPaneRejectsNonClaudeHarness(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	cfg.Sessions["proj"].Harness = "generic"
	err := startContainerPane(cfg, "proj", "/p/proj", false)
	if err == nil || !strings.Contains(err.Error(), "claudecode") {
		t.Fatalf("want claudecode-only error, got %v", err)
	}
	cfg.Sessions["proj"].Harness = "opencode"
	if err := startContainerPane(cfg, "proj", "/p/proj", false); err == nil {
		t.Fatal("opencode must be rejected")
	}
}

func TestContainerDiagnostics(t *testing.T) {
	cfg := testContainerCfg(t)
	availErr := func() error { return os.ErrPermission }
	if _, ok := containerDiagnostics(cfg, availErr, func() ([]string, error) { return nil, nil }); ok {
		t.Fatal("want not-ok when docker unavailable")
	}

	availOK := func() error { return nil }
	lines, ok := containerDiagnostics(cfg, availOK, func() ([]string, error) { return nil, nil })
	if ok || len(lines) == 0 || !strings.Contains(lines[0], "сессия без контейнера") {
		t.Fatalf("missing container not reported: ok=%v lines=%v", ok, lines)
	}

	lines, ok = containerDiagnostics(cfg, availOK, func() ([]string, error) { return []string{"proj", "ghost"}, nil })
	if ok || len(lines) != 1 || !strings.Contains(lines[0], "ghost") {
		t.Fatalf("orphan not reported: ok=%v lines=%v", ok, lines)
	}

	lines, ok = containerDiagnostics(cfg, availOK, func() ([]string, error) { return []string{"proj"}, nil })
	if !ok || lines != nil {
		t.Fatalf("in-sync should be ok: ok=%v lines=%v", ok, lines)
	}

	var hostOnly Config
	json.Unmarshal([]byte(`{"sessions":{"p":{"path":"/p"}}}`), &hostOnly)
	lines, ok = containerDiagnostics(&hostOnly, availErr, nil)
	if !ok || lines != nil {
		t.Fatalf("host-only must be silent: ok=%v lines=%v", ok, lines)
	}
}

// : doctor-секция egress-прокси.
func TestEgressDiagnostics(t *testing.T) {
	cfg := testContainerCfg(t)
	healthy := container.EgressStatus{NetworkOK: true, Running: true, Healthy: true}
	lines, ok := egressDiagnostics(cfg, func(container.EgressSpec) container.EgressStatus { return healthy })
	if !ok || lines != nil {
		t.Fatalf("healthy egress must be ok: ok=%v lines=%v", ok, lines)
	}

	broken := container.EgressStatus{NetworkOK: true, Running: true, Detail: "squid не отвечает"}
	lines, ok = egressDiagnostics(cfg, func(container.EgressSpec) container.EgressStatus { return broken })
	// B4: вторая строка — предупреждение о ребуте (агенты
	// стартуют мимо гейта, авто-ремедиации нет).
	if ok || len(lines) != 2 || !strings.Contains(lines[0], "squid не отвечает") ||
		!strings.Contains(lines[1], "ребута") {
		t.Fatalf("unhealthy egress must be reported: ok=%v lines=%v", ok, lines)
	}
}

func TestEgressSpecFor(t *testing.T) {
	isolateHome(t)
	var cfg Config
	if err := json.Unmarshal([]byte(`{"container":{"egress_image":"img:t","egress_port":3129}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	spec := egressSpecFor(&cfg)
	if spec.Image != "img:t" || spec.Port != 3129 {
		t.Fatalf("egressSpecFor = %+v", spec)
	}
	// Имя/сеть не настраиваются — константы пакета (WithDefaults на вызове).
	if spec.Name != "" || spec.Network != "" {
		t.Fatalf("name/network must stay defaultable: %+v", spec)
	}
	// P5: access.log всегда на хосте (watcher/doctor читают его с хоста).
	wantLog := filepath.Join(paths.Home(), ".godpack-logs", "egress")
	if spec.LogDir != wantLog {
		t.Fatalf("LogDir = %q, want %q", spec.LogDir, wantLog)
	}
	// nil-конфиг — дефолты пакета + тот же LogDir.
	if got := egressSpecFor(nil); got.Image != "" || got.LogDir != wantLog {
		t.Fatalf("nil cfg spec = %+v", got)
	}
}

// : network-mismatch — контейнеры на старом bridge видит
// doctor (миграция ручная, EnsureRunning не пересоздаёт живые).
func TestContainerNetworkMismatches(t *testing.T) {
	cfg := testContainerCfg(t)
	list := func() ([]string, error) { return []string{"proj", "other"}, nil }
	networks := func(name string) ([]string, error) {
		switch name {
		case "godpack-proj":
			return []string{"bridge"}, nil // до миграции
		case "godpack-other":
			return []string{"godpack-agents"}, nil
		}
		return nil, os.ErrNotExist // пропал между list и inspect — пропуск
	}
	got := containerNetworkMismatches(cfg, list, networks)
	if len(got) != 1 || got[0] != "proj" {
		t.Fatalf("mismatches = %v, want [proj]", got)
	}
	// list упал (docker недоступен) — молча nil.
	if got := containerNetworkMismatches(cfg, func() ([]string, error) { return nil, os.ErrPermission }, networks); got != nil {
		t.Fatalf("docker down must be silent: %v", got)
	}
}

// : containerSpecFor в режиме proxy наполняет Spec.Egress,
// в off — нет (поведение без конфига не меняется).
func TestContainerSpecForEgressModes(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	spec, err := containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Egress != nil {
		t.Fatalf("off mode must not set Egress: %+v", spec.Egress)
	}

	cfg.Container.Egress = "proxy"
	spec, err = containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Egress == nil {
		t.Fatal("proxy mode must set Egress")
	}
	if spec.Egress.Network != "godpack-agents" {
		t.Fatalf("Network = %q", spec.Egress.Network)
	}
	if spec.Egress.ProxyURL != "http://godpack-egress:3128" {
		t.Fatalf("ProxyURL = %q", spec.Egress.ProxyURL)
	}

	// Кастомный порт из конфига доезжает до ProxyURL.
	cfg.Container.EgressPort = 3129
	spec, err = containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Egress.ProxyURL != "http://godpack-egress:3129" {
		t.Fatalf("custom port ProxyURL = %q", spec.Egress.ProxyURL)
	}
}

// : startContainerPane — fail-closed гейт: прокси нездоров →
// spawn отказан до prepare/EnsureRunning; режим off гейт не вызывает.
func TestStartContainerPaneEgressFailClosed(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	cfg.Container.Egress = "proxy"

	oldAvail, oldProxy, oldEgress := containerAvailableFn, proxyEnsureSessionFn, containerEnsureEgressFn
	t.Cleanup(func() {
		containerAvailableFn, proxyEnsureSessionFn, containerEnsureEgressFn = oldAvail, oldProxy, oldEgress
	})
	containerAvailableFn = func() error { return nil }
	proxyEnsureSessionFn = func(*Config, string) error { return nil }

	calls := 0
	containerEnsureEgressFn = func(container.EgressSpec) error {
		calls++
		return errors.New("proxy down")
	}
	err := startContainerPane(cfg, "proj", "/p/proj", false)
	if err == nil || !strings.Contains(err.Error(), "egress-прокси") {
		t.Fatalf("want fail-closed egress error, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("EnsureEgress calls = %d", calls)
	}

	// Режим off: гейт не вызывается, спавн идёт прежним путём (падает
	// позже на CheckBinary — в тесте нет linux-бинаря).
	cfg.Container.Egress = "off"
	calls = 0
	containerEnsureEgressFn = func(container.EgressSpec) error {
		calls++
		return nil
	}
	if err := startContainerPane(cfg, "proj", "/p/proj", false); err == nil {
		t.Fatal("want later-stage error (no linux binary in test env)")
	}
	if calls != 0 {
		t.Fatalf("off mode must not call EnsureEgress: %d", calls)
	}
}

func TestStartContainerPaneGatewayBackendEnsuresProxy(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	cfg.Backends["ds"]["ANTHROPIC_BASE_URL"] = "http://127.0.0.1:4000"
	cfg.Proxies = map[string]config.ProxyConfig{
		"litellm": {Command: "x", HealthURL: "http://127.0.0.1:4000/health/liveliness"},
	}
	//: gateway-backend больше не отказ — прокси поднимается до
	// старта панели, loopback URL переписывается в filtered config.
	var ensured *Config
	var ensuredSession string
	oldEnsure, oldAvail := proxyEnsureSessionFn, containerAvailableFn
	sentinel := fmt.Errorf("docker unavailable sentinel")
	proxyEnsureSessionFn = func(c *Config, session string) error {
		ensured, ensuredSession = c, session
		return nil
	}
	containerAvailableFn = func() error { return sentinel }
	t.Cleanup(func() { proxyEnsureSessionFn, containerAvailableFn = oldEnsure, oldAvail })

	err := startContainerPane(cfg, "proj", "/p/proj", false)
	if ensured == nil || ensuredSession != "proj" {
		t.Fatalf("gateway backend must ensure proxy first: ensured=%v session=%q", ensured, ensuredSession)
	}
	if err == nil || !strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("want failure AFTER proxy ensure (docker check), got %v", err)
	}
}

func TestStartContainerPaneOrphanBackendRejected(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	oldEnsure := proxyEnsureSessionFn
	proxyEnsureSessionFn = func(*Config, string) error {
		return fmt.Errorf(`backend "ds": loopback URL без настроенного прокси (orphan)`)
	}
	t.Cleanup(func() { proxyEnsureSessionFn = oldEnsure })

	err := startContainerPane(cfg, "proj", "/p/proj", false)
	if err == nil || !strings.Contains(err.Error(), "orphan") {
		t.Fatalf("orphan backend must be a clear refusal, got %v", err)
	}
}

func TestRewriteLoopbackEnv(t *testing.T) {
	env := map[string]string{
		"ANTHROPIC_BASE_URL":      "http://127.0.0.1:4000",
		"ANTHROPIC_AUTH_TOKEN":    "sk-secret",
		"OTHER_URL":               "https://api.example.com/v1",
		"LOCALHOST_URL":           "http://localhost:8001/",
		"IPV6_LOOPBACK":           "http://[::1]:9000/path",
		"PLAIN":                   "127.0.0.1", // не URL — не трогаем
		"ANTHROPIC_DEFAULT_MODEL": "glm-5.1",
	}
	out, rewritten := rewriteLoopbackEnv(env)
	want := map[string]string{
		"ANTHROPIC_BASE_URL": "http://" + containerHostGateway + ":4000",
		"LOCALHOST_URL":      "http://" + containerHostGateway + ":8001/",
		"IPV6_LOOPBACK":      "http://" + containerHostGateway + ":9000/path",
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("%s = %q, want %q", k, out[k], v)
		}
	}
	if out["ANTHROPIC_AUTH_TOKEN"] != "sk-secret" || out["OTHER_URL"] != "https://api.example.com/v1" ||
		out["PLAIN"] != "127.0.0.1" {
		t.Errorf("non-loopback values mutated: %v", out)
	}
	if len(rewritten) != 3 {
		t.Errorf("rewritten = %v, want 3 keys", rewritten)
	}
	if env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:4000" {
		t.Error("input env mutated")
	}
}

func TestWriteContainerConfigRewritesLoopback(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	cfg.Backends["ds"]["ANTHROPIC_BASE_URL"] = "http://127.0.0.1:8001"
	path := filepath.Join(t.TempDir(), "config.json")
	if err := writeContainerConfig(cfg, "proj", path); err != nil {
		t.Fatalf("writeContainerConfig: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var filtered Config
	if err := json.Unmarshal(data, &filtered); err != nil {
		t.Fatalf("filtered config: %v", err)
	}
	got := filtered.Backends["ds"]["ANTHROPIC_BASE_URL"]
	if got != "http://"+containerHostGateway+":8001" {
		t.Fatalf("loopback URL not rewritten: %q", got)
	}
	if strings.Contains(string(data), "127.0.0.1") {
		t.Fatalf("loopback URL leaked into filtered config: %s", data)
	}
	// Внешний URL не переписывается.
	cfg.Backends["ds"]["ANTHROPIC_BASE_URL"] = "https://api.ds.example"
	if err := writeContainerConfig(cfg, "proj", path); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	json.Unmarshal(data, &filtered)
	if got := filtered.Backends["ds"]["ANTHROPIC_BASE_URL"]; got != "https://api.ds.example" {
		t.Fatalf("external URL must not be rewritten: %q", got)
	}
}

func TestResolveContainerGitMounts(t *testing.T) {
	isolateHome(t)
	// git rev-parse канонизирует пути (macOS: /var → /private/var) —
	// ожидания сравниваем в том же виде.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(tmp, "mother")
	git := func(dir string, args ...string) {
		t.Helper()
		if _, err := gitOutput(dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	git(root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(root, "-c", "user.email=t@t", "-c", "user.name=t", "add", ".")
	git(root, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")

	// plain repo: .git — каталог внутри WorkDir → mount'ы не нужны.
	gm, err := resolveContainerGitMounts("mother", root)
	if err != nil || gm != nil {
		t.Fatalf("plain repo: gm=%v err=%v, want nil,nil", gm, err)
	}
	// не-git каталог → nil без ошибки.
	if gm, err := resolveContainerGitMounts("x", t.TempDir()); err != nil || gm != nil {
		t.Fatalf("non-git: gm=%v err=%v, want nil,nil", gm, err)
	}

	// worktree: gitfile → mount'ы mother .git.
	dest := filepath.Join(tmp, "instances", "mother--i001")
	git(root, "worktree", "add", "-q", dest, "-b", "inst/i001")
	gm, err = resolveContainerGitMounts("mother--i001", dest)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if gm == nil {
		t.Fatal("worktree must produce git mounts")
	}
	common := filepath.Join(root, ".git")
	if gm.GitDir != filepath.Join(common, "worktrees", "mother--i001") {
		t.Errorf("GitDir = %q", gm.GitDir)
	}
	if gm.CommonDir != common || gm.RefDir != "refs/heads/inst" || gm.RefName != "refs/heads/inst/i001" {
		t.Errorf("unexpected mounts: %+v", gm)
	}
	// rw-каталоги своей ветки и файл reflog созданы на хосте.
	for _, d := range []string{
		filepath.Join(common, "refs", "heads", "inst"),
		filepath.Join(common, "logs", "refs", "heads", "inst"),
	} {
		if !dirExists(d) {
			t.Errorf("rw dir not created: %s", d)
		}
	}
	if !fileExists(filepath.Join(common, "logs", "refs", "heads", "inst", "i001")) {
		t.Error("reflog file not created")
	}
	// Sibling refs не маскируются, пока их нет.
	if len(gm.MaskRefs) != 0 || gm.MaskDir != "" {
		t.Errorf("no siblings expected: %+v", gm)
	}
	// HooksDir подхватывается, когда гейт установлен.
	hooks := filepath.Join(common, "godpack-hooks", "mother--i001")
	if gm.HooksDir != "" {
		t.Errorf("HooksDir must be empty before gate install: %q", gm.HooksDir)
	}
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	gm, err = resolveContainerGitMounts("mother--i001", dest)
	if err != nil {
		t.Fatal(err)
	}
	if gm.HooksDir != hooks {
		t.Errorf("HooksDir = %q, want %q", gm.HooksDir, hooks)
	}
	// Detached HEAD: RefDir пуст (commit упадёт явно, не молча).
	git(dest, "checkout", "-q", "--detach")
	gm, err = resolveContainerGitMounts("mother--i001", dest)
	if err != nil {
		t.Fatal(err)
	}
	if gm.RefDir != "" {
		t.Errorf("detached HEAD must yield empty RefDir: %+v", gm)
	}
}

// : sibling refs маскируются symref-файлами, своя ветка — нет;
// packed-only своя ветка ре-лоосится (packed-refs в контейнер не
// монтируется).
func TestResolveContainerGitMountsMasksSiblingRefs(t *testing.T) {
	isolateHome(t)
	tmp := t.TempDir()
	root := filepath.Join(tmp, "mother")
	git := func(dir string, args ...string) {
		t.Helper()
		if _, err := gitOutput(dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	git(root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(root, "-c", "user.email=t@t", "-c", "user.name=t", "add", ".")
	git(root, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")

	// Двое детей + ветка матери: у i001 sibling i002; main вне refs/heads/inst.
	dest1 := filepath.Join(tmp, "instances", "mother--i001")
	git(root, "worktree", "add", "-q", dest1, "-b", "inst/i001")
	git(root, "worktree", "add", "-q", filepath.Join(tmp, "instances", "mother--i002"), "-b", "inst/i002")

	gm, err := resolveContainerGitMounts("mother--i001", dest1)
	if err != nil {
		t.Fatal(err)
	}
	if len(gm.MaskRefs) != 1 || gm.MaskRefs[0] != "i002" {
		t.Fatalf("MaskRefs = %v, want [i002]", gm.MaskRefs)
	}
	if gm.MaskDir == "" {
		t.Fatal("MaskDir must be set")
	}
	// Маска — dangling symref; enumeration такие молча пропускает.
	body, err := os.ReadFile(filepath.Join(gm.MaskDir, "i002"))
	if err != nil || string(body) != gitRefMaskContent {
		t.Fatalf("mask content = %q, %v", body, err)
	}
	// Повторный резолв не дублирует и не оставляет устаревших масок:
	// удалили ветку i002 → маски пусты.
	git(root, "worktree", "remove", "--force", filepath.Join(tmp, "instances", "mother--i002"))
	git(root, "branch", "-D", "inst/i002")
	gm, err = resolveContainerGitMounts("mother--i001", dest1)
	if err != nil {
		t.Fatal(err)
	}
	if len(gm.MaskRefs) != 0 {
		t.Fatalf("stale masks = %v", gm.MaskRefs)
	}
	if dirExists(gm.MaskDir) {
		t.Error("stale mask dir must be cleaned")
	}

	// packed-refs: своя ветка запакована → резолвер ре-лоосит её
	// (в контейнере packed-refs не монтируется, packed-only ветка была бы
	// невидима).
	git(root, "pack-refs", "--all")
	gm, err = resolveContainerGitMounts("mother--i001", dest1)
	if err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(root, ".git", "refs", "heads", "inst", "i001")) {
		t.Error("own branch must be re-loosened when packed")
	}
	if len(gm.MaskRefs) != 0 {
		t.Fatalf("packed siblings must not be masked (нет loose-файлов): %v", gm.MaskRefs)
	}
}

func TestPrepareContainerStateCreatesHookStub(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	spec, err := containerSpecFor(cfg, "proj", "/p/proj")
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareContainerState(cfg, "proj", spec); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	stub := filepath.Join(spec.SessionHome, "bin", "godpack")
	fi, err := os.Stat(stub)
	if err != nil {
		t.Fatalf("stub missing: %v", err)
	}
	if fi.IsDir() {
		t.Fatal("stub must be a file, not dir")
	}
	// Идемпотентность: повторный prepare не ломает существующий stub.
	if err := os.WriteFile(stub, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepareContainerState(cfg, "proj", spec); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(stub)
	if string(data) != "keep" {
		t.Fatal("prepare must not clobber existing stub")
	}
}

// : doctor показывает уровни egress сессий.
func TestEgressLevelLines(t *testing.T) {
	var cfg Config
	raw := `{
	  "container": {"egress":"proxy","egress_level":"locked"},
	  "sessions":{
	    "a":{"path":"/a","container":true,"egress_level":"none"},
	    "b":{"path":"/b","container":true},
	    "host":{"path":"/h"}
	  }
	}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	lines := egressLevelLines(&cfg)
	if len(lines) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	// Глобальный дефолт + только override'ы контейнерных сессий; host-сессия
	// и сессии без override (наследуют дефолт) не шумят.
	want := "уровни: default=locked; override: a=none"
	if lines[0] != want {
		t.Fatalf("line = %q, want %q", lines[0], want)
	}

	// Дефолтный конфиг: open без override-списка.
	var plain Config
	if err := json.Unmarshal([]byte(`{"sessions":{"a":{"path":"/a","container":true}}}`), &plain); err != nil {
		t.Fatal(err)
	}
	lines = egressLevelLines(&plain)
	if len(lines) != 1 || lines[0] != "уровни: default=open" {
		t.Fatalf("plain lines = %v", lines)
	}
	if egressLevelLines(nil) != nil {
		t.Fatal("nil cfg must be silent")
	}
}
