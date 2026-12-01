package proxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
)

func TestMain(m *testing.M) {
	if os.Getenv("GODPACK_PROXY_HELPER") == "1" {
		helperMain()
		return
	}
	os.Exit(m.Run())
}

// helperMain — тестовый upstream: health-сервер на порту из env.
func helperMain() {
	port := os.Getenv("GODPACK_PROXY_HELPER_PORT")
	if port == "" {
		os.Exit(2)
	}
	if marker := os.Getenv("GODPACK_PROXY_HELPER_MARKER"); marker != "" {
		f, err := os.OpenFile(marker, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			_, _ = f.WriteString("start\n")
			_ = f.Close()
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health/liveliness", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	srv := &http.Server{Addr: "127.0.0.1:" + port, Handler: mux}
	_ = srv.ListenAndServe()
	os.Exit(0)
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()
	return port
}

func testConfig(port string) *config.Config {
	return &config.Config{
		Proxies: map[string]config.ProxyConfig{
			"testproxy": {
				Command:       os.Args[0],
				Args:          []string{"-test.run=TestProxyHelperProcess"},
				Env:           map[string]string{"GODPACK_PROXY_HELPER": "1", "GODPACK_PROXY_HELPER_PORT": port},
				HealthURL:     "http://127.0.0.1:" + port + "/health/liveliness",
				Start:         "lazy",
				StartTimeoutS: 5,
				StopTimeoutS:  2,
			},
		},
		Backends: map[string]map[string]string{
			"test": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:" + port},
		},
	}
}

func newTestManager(cfg *config.Config) *Manager {
	return New(func() *config.Config { return cfg })
}

func waitHealth(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if HTTPProbe(context.Background(), url) == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("health not ready: %s", url)
}

func waitDead(pid int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return !processAlive(pid)
}

func TestProxyForBackendByOrigin(t *testing.T) {
	cfg := testConfig("4000")
	name, mode := ProxyForBackendMode(cfg, "test")
	if mode != ModeGateway || name != "testproxy" {
		t.Fatalf("ProxyForBackendMode = %q,%v, want testproxy,gateway", name, mode)
	}
	cfg.Backends["test"]["ANTHROPIC_BASE_URL"] = "https://api.example.com"
	if _, mode := ProxyForBackendMode(cfg, "test"); mode != ModeDirect {
		t.Fatalf("unexpected mode for different origin: %v", mode)
	}
}

func TestEnsureAdoptStop(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	m := newTestManager(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer m.Stop("testproxy", true)

	st, err := m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if st.State != StateRunning || st.PID <= 0 {
		t.Fatalf("status = %+v, want running with pid", st)
	}
	pid := st.PID
	if _, err := os.Stat(statePath("testproxy")); err != nil {
		t.Fatalf("state file: %v", err)
	}

	m2 := newTestManager(cfg)
	st2, err := m2.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatalf("adopt Ensure: %v", err)
	}
	if st2.PID != pid || st2.State != StateRunning {
		t.Fatalf("adopt status = %+v, want same pid %d", st2, pid)
	}

	if err := m.Stop("testproxy", false); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !waitDead(pid) {
		t.Fatalf("process %d still alive after stop", pid)
	}
	if got := m.Status("testproxy"); got.State != StateStopped || got.PID != 0 {
		t.Fatalf("status after stop = %+v", got)
	}
	// Stop уважается надзором: tick не должен воскресить процесс.
	m2.tick(ctx)
	if got := m2.Status("testproxy"); got.PID != 0 {
		t.Fatalf("supervisor resurrected after stop: %+v", got)
	}
}

func startHelper(t *testing.T, port string) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestProxyHelperProcess")
	cmd.Env = append(os.Environ(),
		"GODPACK_PROXY_HELPER=1", "GODPACK_PROXY_HELPER_PORT="+port)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { killGroup(cmd.Process.Pid, syscall.SIGKILL) })
	return cmd.Process.Pid
}

func TestForeignPortNotAdopted(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port) // start=lazy
	startHelper(t, port)
	waitHealth(t, cfg.Proxies["testproxy"].HealthURL)

	m := newTestManager(cfg)
	if _, err := m.Ensure(context.Background(), "testproxy"); err == nil {
		t.Fatal("Ensure adopted a foreign process without owner confirmation")
	}
}

func TestManualAdoptAndStopRefuses(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	p := cfg.Proxies["testproxy"]
	p.Start = "manual"
	cfg.Proxies["testproxy"] = p
	startHelper(t, port)
	waitHealth(t, cfg.Proxies["testproxy"].HealthURL)

	m := newTestManager(cfg)
	st, err := m.Ensure(context.Background(), "testproxy")
	if err != nil {
		t.Fatalf("Ensure manual: %v", err)
	}
	if st.PID != 0 || st.ManagedBy != managedByManual || !st.External {
		t.Fatalf("status = %+v, want manual/external pid=0", st)
	}
	if err := m.Stop("testproxy", false); err == nil {
		t.Fatal("Stop manual/external without force should fail")
	}
}

func TestPIDReuseDoesNotSignal(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = sleep.Process.Kill()
		_, _ = sleep.Process.Wait()
	}()
	pid := sleep.Process.Pid
	if err := writeState("testproxy", persistedState{
		PID: pid, Managed: true, Desired: "running",
	}); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"testproxy": {Command: "sleep"},
	}}
	m := newTestManager(cfg)
	err := m.Stop("testproxy", false)
	if err == nil {
		t.Fatal("Stop must refuse a pid it cannot confirm")
	}
	if !contains(err.Error(), "не подтверждён") && !contains(err.Error(), "не принадлежит") {
		t.Fatalf("unexpected Stop error: %v", err)
	}
	if !processAlive(pid) {
		t.Fatal("foreign pid was killed")
	}
}

func TestDirectModeNoProxy(t *testing.T) {
	cfg := &config.Config{Backends: map[string]map[string]string{
		"direct": {"ANTHROPIC_BASE_URL": "https://api.example.com"},
	}}
	if name, mode := ProxyForBackendMode(cfg, "direct"); mode != ModeDirect || name != "" {
		t.Fatalf("unexpected mode %q/%q", name, mode)
	}
	m := newTestManager(cfg)
	if _, mode, err := m.EnsureBackend(context.Background(), "direct"); mode != ModeDirect || err != nil {
		t.Fatalf("EnsureBackend direct = mode=%v err=%v", mode, err)
	}
}

func TestConcurrentEnsureOneProcess(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	marker := filepath.Join(t.TempDir(), "spawns.log")
	p := cfg.Proxies["testproxy"]
	p.Env["GODPACK_PROXY_HELPER_MARKER"] = marker
	cfg.Proxies["testproxy"] = p
	m1 := newTestManager(cfg)
	m2 := newTestManager(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer m1.Stop("testproxy", true)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, m := range []*Manager{m1, m2} {
		wg.Add(1)
		go func(m *Manager) {
			defer wg.Done()
			_, err := m.Ensure(ctx, "testproxy")
			errs <- err
		}(m)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Ensure: %v", err)
		}
	}
	st := m1.Status("testproxy")
	if st.State != StateRunning || st.PID <= 0 {
		t.Fatalf("status = %+v", st)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("spawn marker: %v", err)
	}
	if n := strings.Count(string(data), "start\n"); n != 1 {
		t.Fatalf("spawn count = %d, want exactly 1", n)
	}
}

func TestStopVsSupervisorNoRespawn(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	m := newTestManager(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer m.Stop("testproxy", true)

	st, err := m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatal(err)
	}
	pid := st.PID
	done := make(chan struct{})
	go func() {
		m.tick(ctx)
		close(done)
	}()
	if err := m.Stop("testproxy", false); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	<-done
	m.tick(ctx)
	if got := m.Status("testproxy"); got.PID != 0 || got.State != StateStopped {
		t.Fatalf("resurrected after stop: %+v (old pid %d)", got, pid)
	}
}

func TestStaleLazyStateDoesNotSpawn(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	if err := writeState("testproxy", persistedState{
		PID: 999999, Managed: true, Desired: "running",
	}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(cfg)
	m.StartEager(context.Background()) // lazy — не трогаем
	m.tick(context.Background())       // stale state не должен воскрешать lazy
	st := m.Status("testproxy")
	if st.PID != 0 || st.State != StateStopped {
		t.Fatalf("stale lazy state = %+v, want stopped pid=0", st)
	}
}

func TestConfigChangeManualRestart(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	m := newTestManager(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	defer m.Stop("testproxy", true)

	st, err := m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatal(err)
	}
	pid1 := st.PID

	p := cfg.Proxies["testproxy"]
	p.Env = map[string]string{"GODPACK_PROXY_HELPER": "1", "GODPACK_PROXY_HELPER_PORT": port, "X": "1"}
	cfg.Proxies["testproxy"] = p
	if got := m.Status("testproxy"); !got.RestartNeeded {
		t.Fatalf("restart_needed = false after config change: %+v", got)
	}
	st, err = m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatal(err)
	}
	if st.PID != pid1 {
		t.Fatalf("manual restart changed pid %d -> %d", pid1, st.PID)
	}
	if !contains(st.LastError, "restart needed") {
		t.Fatalf("last_error = %q", st.LastError)
	}

	p.RestartOnConfigChange = true
	cfg.Proxies["testproxy"] = p
	st, err = m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatal(err)
	}
	if st.PID == pid1 {
		t.Fatalf("auto restart kept old pid %d", pid1)
	}
}

func TestBackoffAndRedact(t *testing.T) {
	if got := backoffDelay(1); got != time.Second {
		t.Fatalf("backoff(1) = %s", got)
	}
	if got := backoffDelay(3); got != 5*time.Second {
		t.Fatalf("backoff(3) = %s", got)
	}
	if got := backoffDelay(10); got != 30*time.Second {
		t.Fatalf("backoff(10) = %s", got)
	}
	got := redact("token=supersecret", map[string]string{"K": "supersecret"})
	if got != "token=***" {
		t.Fatalf("redact = %q", got)
	}
}

func TestProxyNameValidation(t *testing.T) {
	for _, name := range []string{"litellm", "litellm-google", "p_1"} {
		if !config.ValidProxyName(name) {
			t.Errorf("ValidProxyName(%q) = false", name)
		}
	}
	for _, name := range []string{"", "../x", "Bad Name"} {
		if config.ValidProxyName(name) {
			t.Errorf("ValidProxyName(%q) = true", name)
		}
	}
}

func TestModeDirectAndOrphan(t *testing.T) {
	cfg := &config.Config{
		Backends: map[string]map[string]string{
			"direct": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4010"},
			"orphan": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4999"},
			"cloud":  {"ANTHROPIC_BASE_URL": "https://api.example.com"},
		},
		Proxies: map[string]config.ProxyConfig{
			"p": {Command: "x", HealthURL: "http://127.0.0.1:4010/health"},
		},
		ProxyDirect: []string{"direct"},
	}
	if _, mode := ProxyForBackendMode(cfg, "direct"); mode != ModeDirect {
		t.Fatalf("direct mode = %v", mode)
	}
	if name, mode := ProxyForBackendMode(cfg, "cloud"); mode != ModeDirect || name != "" {
		t.Fatalf("cloud mode = %v/%q", mode, name)
	}
	if _, mode := ProxyForBackendMode(cfg, "orphan"); mode != ModeOrphan {
		t.Fatalf("orphan mode = %v", mode)
	}
	m := newTestManager(cfg)
	if _, mode, err := m.EnsureBackend(context.Background(), "orphan"); mode != ModeOrphan || err == nil {
		t.Fatalf("EnsureBackend orphan = %v/%v", mode, err)
	}
}

func TestStopExternalUnknownPID(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"testproxy": {Command: "x", HealthURL: "http://127.0.0.1:1/health"},
	}}
	if err := writeState("testproxy", persistedState{External: true, Desired: "running"}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(cfg)
	if err := m.Stop("testproxy", true); err == nil {
		t.Fatal("Stop external with unknown pid must error, not no-op")
	}
}

func TestCheckHealthError(t *testing.T) {
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"testproxy": {Command: "x", HealthURL: "http://127.0.0.1:1/health"},
	}}
	m := newTestManager(cfg)
	if _, err := m.Check(context.Background(), "testproxy"); err == nil {
		t.Fatal("Check must return health error")
	}
}

// scrubProxyEnv — D2: тесты proxyEnv предполагают чистое proxy-окружение;
// в контейнерном egress (HTTP_PROXY/…) предустановлены переменные.
func scrubProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
}

func TestProxyEnvNoProxy(t *testing.T) {
	scrubProxyEnv(t)
	env := proxyEnv(config.ProxyConfig{Env: map[string]string{"X": "1"}})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "NO_PROXY=127.0.0.1") {
		t.Fatalf("NO_PROXY missing:\n%s", joined)
	}
	if strings.Contains(joined, "ALL_PROXY=") {
		t.Fatalf("ALL_PROXY must not be inherited:\n%s", joined)
	}
	if !strings.Contains(joined, "X=1") {
		t.Fatalf("explicit env missing")
	}
}

func TestInvalidNameNoFilesystemEscape(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	if err := writeState("../x", persistedState{}); err == nil {
		t.Fatal("writeState with ../x must fail")
	}
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{}}
	m := newTestManager(cfg)
	if got := m.LogPath("../x"); got != "" {
		t.Fatalf("LogPath = %q, want empty", got)
	}
	if got := m.Status("../x"); got.State != StateStopped {
		t.Fatalf("Status = %+v", got)
	}
}

func TestListAllOrphan(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	if err := writeState("orphan", persistedState{Desired: "stopped"}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(&config.Config{})
	list := m.ListAll()
	found := false
	for _, st := range list {
		if st.Name == "orphan" {
			found = true
		}
	}
	if !found {
		t.Fatalf("ListAll = %+v, want orphan", list)
	}
}

func TestOwnsShebangScript(t *testing.T) {
	script := filepath.Join(t.TempDir(), "proxy.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	defer killGroup(cmd.Process.Pid, syscall.SIGKILL)
	time.Sleep(100 * time.Millisecond)
	if !ownsProcess(cmd.Process.Pid, script) {
		t.Fatalf("ownsProcess did not recognize shebang script %s", script)
	}
}

func TestStatusForeignPID(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = sleep.Process.Kill()
		_, _ = sleep.Process.Wait()
	}()
	if err := writeState("testproxy", persistedState{
		PID: sleep.Process.Pid, Managed: true, Desired: "running", ProcessCommand: "sleep",
	}); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"testproxy": {Command: "x", HealthURL: "http://127.0.0.1:1/health"},
	}}
	m := newTestManager(cfg)
	st := m.Status("testproxy")
	if st.PID != 0 || st.State != StateStopped {
		t.Fatalf("Status = %+v, want stopped pid=0", st)
	}
}

func TestLogPathLaunchd(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"testproxy": {Command: "x", HealthURL: "http://127.0.0.1:4010/health"},
	}}
	if err := writeState("testproxy", persistedState{PID: 123, Desired: "running", ManagedBy: managedByLaunchd}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(cfg)
	if got := m.LogPath("testproxy"); !strings.HasSuffix(got, "testproxy-launchd.log") {
		t.Fatalf("LogPath = %q, want launchd log", got)
	}
}

func TestStopForceExternal(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	pid := startHelper(t, port)
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"testproxy": {Command: os.Args[0], HealthURL: "http://127.0.0.1:" + port + "/health/liveliness"},
	}}
	if err := writeState("testproxy", persistedState{
		PID: pid, External: true, Desired: "running", ProcessCommand: os.Args[0],
	}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(cfg)
	if err := m.Stop("testproxy", true); err != nil {
		t.Fatalf("force stop external: %v", err)
	}
	if !waitDead(pid) {
		t.Fatalf("external pid %d alive", pid)
	}
}

func TestStopProcessDeadPIDIsSuccess(t *testing.T) {
	if err := stopProcess(999999, "x", config.ProxyConfig{}); err != nil {
		t.Fatalf("dead pid stop = %v, want nil", err)
	}
}

func TestStopOrphanByState(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	pid := startHelper(t, port)
	if err := writeState("orphan", persistedState{
		PID: pid, Managed: true, Desired: "running", ProcessCommand: os.Args[0],
	}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(&config.Config{})
	if err := m.Stop("orphan", true); err != nil {
		t.Fatalf("Stop orphan: %v", err)
	}
	if !waitDead(pid) {
		t.Fatalf("orphan %d still alive", pid)
	}
}

func TestRecordErrorBackoff(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	p := config.ProxyConfig{Command: "x", HealthURL: "http://127.0.0.1:1/health"}
	m := newTestManager(&config.Config{Proxies: map[string]config.ProxyConfig{"p": p}})
	m.recordError("p", p, fmt.Errorf("boom"))
	ps := readState("p")
	if ps.Failures != 1 || ps.NextRetryAt.IsZero() {
		t.Fatalf("state = %+v, want failures=1/next_retry", ps)
	}
}

func TestConfigHashResolved(t *testing.T) {
	t.Setenv("HOME", "/home/test")
	a := config.ProxyConfig{Command: "~/bin/x", Env: map[string]string{"K": "v"}}
	b := config.ProxyConfig{Command: "/home/test/bin/x", Env: map[string]string{"K": "v"}}
	if configHash("p", a) != configHash("p", b) {
		t.Fatal("~ and absolute command must hash equal")
	}
	b.Start = "eager"
	b.StartTimeoutS = 99
	if configHash("p", a) != configHash("p", b) {
		t.Fatal("start/timeout must not affect process hash")
	}
	b.Env = map[string]string{"K": "other"}
	if configHash("p", a) == configHash("p", b) {
		t.Fatal("env change must change hash")
	}
}

func TestRunForegroundWritesStateAndExecs(t *testing.T) {
	scrubProxyEnv(t)
	t.Setenv("GODPACK_HOME", t.TempDir())
	dir := t.TempDir()
	p := config.ProxyConfig{
		Command:   "/bin/echo",
		Args:      []string{"hello"},
		Dir:       dir,
		Env:       map[string]string{"FG_SECRET": "secret-value"},
		HealthURL: "http://127.0.0.1:1/health",
	}
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{"p": p}}
	m := newTestManager(cfg)

	oldExec, oldChdir := execForeground, chdirForeground
	defer func() { execForeground, chdirForeground = oldExec, oldChdir }()
	var gotPath, gotDir string
	var gotArgv, gotEnv []string
	chdirForeground = func(d string) error { gotDir = d; return nil }
	execForeground = func(path string, argv []string, env []string) error {
		gotPath, gotArgv, gotEnv = path, argv, env
		return nil
	}
	if err := m.RunForeground("p"); err != nil {
		t.Fatalf("RunForeground: %v", err)
	}
	if gotPath != "/bin/echo" || gotDir != dir {
		t.Fatalf("exec path/dir = %q/%q", gotPath, gotDir)
	}
	if len(gotArgv) != 2 || gotArgv[0] != "/bin/echo" || gotArgv[1] != "hello" {
		t.Fatalf("argv = %v", gotArgv)
	}
	joined := strings.Join(gotEnv, "\n")
	if !strings.Contains(joined, "FG_SECRET=secret-value") || !strings.Contains(joined, "NO_PROXY=127.0.0.1") {
		t.Fatalf("env = %v", gotEnv)
	}
	ps := readState("p")
	if ps.PID != os.Getpid() || ps.ManagedBy != managedByLaunchd || ps.Managed || ps.External {
		t.Fatalf("state = %+v", ps)
	}
	if ps.Desired != "running" || ps.ProcessCommand != "/bin/echo" {
		t.Fatalf("state desired/process = %q/%q", ps.Desired, ps.ProcessCommand)
	}
}

func TestRunForegroundErrors(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	m := newTestManager(&config.Config{})
	if err := m.RunForeground("nope"); err == nil {
		t.Fatal("RunForeground unknown proxy must error")
	}
	if err := m.RunForeground("../x"); err == nil {
		t.Fatal("RunForeground invalid name must error")
	}
}

// TestRunForegroundPreSpawnGate —: launchd-путь (RunForeground)
// тоже проходит через PreSpawn, иначе ensure БД не выполняется в проде.
func TestRunForegroundPreSpawnGate(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	p := config.ProxyConfig{
		Command:   "/bin/echo",
		HealthURL: "http://127.0.0.1:1/health",
	}
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{"p": p}}
	m := newTestManager(cfg)
	called := 0
	m.PreSpawn = func(name string, got config.ProxyConfig) error {
		called++
		if name != "p" || got.Command != p.Command {
			t.Fatalf("PreSpawn args = %q %+v", name, got)
		}
		return fmt.Errorf("litellm-db down")
	}

	oldExec, oldChdir := execForeground, chdirForeground
	defer func() { execForeground, chdirForeground = oldExec, oldChdir }()
	executed := false
	chdirForeground = func(string) error { return nil }
	execForeground = func(string, []string, []string) error { executed = true; return nil }

	if err := m.RunForeground("p"); err == nil || !strings.Contains(err.Error(), "litellm-db down") {
		t.Fatalf("RunForeground = %v, want gate error", err)
	}
	if called != 1 {
		t.Fatalf("PreSpawn calls = %d, want 1", called)
	}
	if executed {
		t.Fatal("exec happened despite PreSpawn error")
	}
	if ps := readState("p"); ps.LastError == "" {
		t.Fatalf("PreSpawn error not recorded: %+v", ps)
	}
}

func tickConfig(name string) (*config.Config, config.ProxyConfig) {
	p := config.ProxyConfig{
		Command:   "/bin/echo",
		HealthURL: "http://127.0.0.1:1/health/liveliness",
	}
	return &config.Config{Proxies: map[string]config.ProxyConfig{name: p}}, p
}

func TestTickLockedSkipsManualAndLaunchd(t *testing.T) {
	for _, owner := range []string{managedByManual, managedByLaunchd} {
		t.Run(owner, func(t *testing.T) {
			t.Setenv("GODPACK_HOME", t.TempDir())
			cfg, p := tickConfig("p")
			m := newTestManager(cfg)
			m.Probe = func(context.Context, string) error { t.Fatal("probe must not run"); return nil }
			if err := writeState("p", persistedState{
				PID: os.Getpid(), Desired: "running", Managed: true, ManagedBy: owner,
			}); err != nil {
				t.Fatal(err)
			}
			if err := m.tickLocked(context.Background(), "p", p); err != nil {
				t.Fatalf("tickLocked: %v", err)
			}
			if got := readState("p"); got.ManagedBy != owner || got.Desired != "running" {
				t.Fatalf("state changed: %+v", got)
			}
		})
	}
}

func TestTickLockedRestartNever(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	cfg, p := tickConfig("p")
	p.Restart = "never"
	cfg.Proxies["p"] = p
	m := newTestManager(cfg)
	m.Probe = func(context.Context, string) error { return fmt.Errorf("down") }
	m.markSeen("p")
	if err := writeState("p", persistedState{
		Desired: "running", Managed: true, ManagedBy: managedByGodpack,
		ConfigHash: configHash("p", p),
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.tickLocked(context.Background(), "p", p); err != nil {
		t.Fatal(err)
	}
	ps := readState("p")
	if ps.Desired != "running" || !strings.Contains(ps.LastError, "restart=never") {
		t.Fatalf("state = %+v", ps)
	}
}

func TestTickLockedStaleNotSeenDoesNotSpawn(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	cfg, p := tickConfig("p")
	m := newTestManager(cfg)
	m.Probe = func(context.Context, string) error { return fmt.Errorf("down") }
	if err := writeState("p", persistedState{
		PID: 999999, Desired: "running", Managed: true, ManagedBy: managedByGodpack,
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.tickLocked(context.Background(), "p", p); err != nil {
		t.Fatal(err)
	}
	if ps := readState("p"); ps.Failures != 0 || ps.Desired != "running" {
		t.Fatalf("stale state changed: %+v", ps)
	}
}

func TestTickLockedBackoffAndCap(t *testing.T) {
	t.Run("backoff", func(t *testing.T) {
		t.Setenv("GODPACK_HOME", t.TempDir())
		cfg, p := tickConfig("p")
		m := newTestManager(cfg)
		m.Probe = func(context.Context, string) error { return fmt.Errorf("down") }
		m.markSeen("p")
		next := time.Now().Add(time.Minute)
		if err := writeState("p", persistedState{
			Desired: "running", Managed: true, ManagedBy: managedByGodpack,
			Failures: 1, NextRetryAt: next, ConfigHash: configHash("p", p),
		}); err != nil {
			t.Fatal(err)
		}
		if err := m.tickLocked(context.Background(), "p", p); err != nil {
			t.Fatal(err)
		}
		if ps := readState("p"); ps.Failures != 1 {
			t.Fatalf("backoff state = %+v", ps)
		}
	})
	t.Run("cap", func(t *testing.T) {
		t.Setenv("GODPACK_HOME", t.TempDir())
		cfg, p := tickConfig("p")
		m := newTestManager(cfg)
		m.Probe = func(context.Context, string) error { return fmt.Errorf("down") }
		m.markSeen("p")
		if err := writeState("p", persistedState{
			Desired: "running", Managed: true, ManagedBy: managedByGodpack,
			Failures: 5, ConfigHash: configHash("p", p),
		}); err != nil {
			t.Fatal(err)
		}
		if err := m.tickLocked(context.Background(), "p", p); err != nil {
			t.Fatal(err)
		}
		ps := readState("p")
		if ps.Desired != "error" || !strings.Contains(ps.LastError, "5") {
			t.Fatalf("cap state = %+v", ps)
		}
	})
}

func TestTickLockedSuccessResetsFailures(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	cfg, p := tickConfig("p")
	m := newTestManager(cfg)
	m.Probe = func(context.Context, string) error { return nil }
	if err := writeState("p", persistedState{
		Desired: "running", Managed: true, ManagedBy: managedByGodpack,
		Failures: 2, NextRetryAt: time.Now().Add(time.Minute), LastError: "down",
		ConfigHash: configHash("p", p),
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.tickLocked(context.Background(), "p", p); err != nil {
		t.Fatal(err)
	}
	ps := readState("p")
	if ps.Failures != 0 || !ps.NextRetryAt.IsZero() || ps.LastError != "" || ps.LastOK.IsZero() {
		t.Fatalf("success state = %+v", ps)
	}
}

func TestTickLockedStopFailureBacksOff(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	cfg, p := tickConfig("p")
	m := newTestManager(cfg)
	m.Probe = func(context.Context, string) error { return fmt.Errorf("down") }
	m.markSeen("p")
	if err := writeState("p", persistedState{
		PID: os.Getpid(), ProcessCommand: "/definitely/not/our/proxy",
		Desired: "running", Managed: true, ManagedBy: managedByGodpack,
		ConfigHash: configHash("p", p),
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.tickLocked(context.Background(), "p", p); err != nil {
		t.Fatal(err)
	}
	ps := readState("p")
	if ps.Failures != 1 || ps.NextRetryAt.IsZero() || !strings.Contains(ps.LastError, "не принадлежит") {
		t.Fatalf("stop-failure state = %+v", ps)
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0))
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestPreSpawnGateBlocksSpawn —: PreSpawn-шов (ensure БД
// виртуальных ключей) fail-closed: ошибка шва = процесс не спавнится.
func TestPreSpawnGateBlocksSpawn(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	m := newTestManager(cfg)
	called := 0
	m.PreSpawn = func(name string, p config.ProxyConfig) error {
		called++
		return fmt.Errorf("litellm-db down")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.Ensure(ctx, "testproxy"); err == nil ||
		!strings.Contains(err.Error(), "litellm-db down") {
		t.Fatalf("Ensure with failing PreSpawn = %v, want gate error", err)
	}
	if called == 0 {
		t.Fatal("PreSpawn not called")
	}
	if st := m.Status("testproxy"); st.PID != 0 {
		t.Fatalf("process spawned despite PreSpawn error: %+v", st)
	}
}

// TestPreSpawnOKSpawns — шов успешен → обычный спавн.
func TestPreSpawnOKSpawns(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	m := newTestManager(cfg)
	defer m.Stop("testproxy", true)
	m.PreSpawn = func(name string, p config.ProxyConfig) error { return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if st.State != StateRunning || st.PID <= 0 {
		t.Fatalf("status = %+v, want running", st)
	}
}

// ---: фиксы bookworm-пакета (proxy-группа) ---

// e09bb371: падение на pre-start шаге (buildCommand) оставляет
// managed-намерение в state → supervisor ретраит, а не молчит по guard'у
// «!ps.Managed».
func TestPreStartFailureRetriedBySupervisor(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"testproxy": {
			Command:   "/nonexistent/godpack-proxy-test",
			HealthURL: "http://127.0.0.1:1/health",
			Start:     "eager",
		},
	}}
	m := newTestManager(cfg)
	if _, err := m.Ensure(context.Background(), "testproxy"); err == nil {
		t.Fatal("Ensure must fail for missing command")
	}
	ps := readState("testproxy")
	if !ps.Managed || ps.ManagedBy != managedByGodpack || ps.Desired != "running" {
		t.Fatalf("state after pre-start failure = %+v, want managed intent", ps)
	}
	// Снимаем backoff, чтобы tick прошёл сразу; ретрай должен поднять
	// счётчик Failures (раньше guard «!Managed» блокировал ретрай навсегда).
	ps.NextRetryAt = time.Time{}
	if err := writeState("testproxy", ps); err != nil {
		t.Fatal(err)
	}
	m.tick(context.Background())
	if got := readState("testproxy").Failures; got < 2 {
		t.Fatalf("failures = %d, want >=2 (supervisor retry)", got)
	}
}

// b0cec742: порт занят нашим же процессом, health «завис» → рестарт,
// а не fail-closed «порт занят».
func TestEnsureRestartsOwnHungProcess(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	m := newTestManager(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	defer m.Stop("testproxy", true)

	st, err := m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	pid := st.PID

	// Первая проба (проверка в ensureLocked) падает — «health завис»;
	// пробы внутри respawn'а работают.
	probeCalls := 0
	m.Probe = func(pctx context.Context, url string) error {
		probeCalls++
		if probeCalls == 1 {
			return fmt.Errorf("timeout")
		}
		return HTTPProbe(pctx, url)
	}
	st2, err := m.Ensure(ctx, "testproxy")
	if err != nil {
		t.Fatalf("Ensure hung: %v", err)
	}
	if st2.PID == pid {
		t.Fatalf("pid не сменился (%d), want restart", pid)
	}
	if !waitDead(pid) {
		t.Fatalf("старый pid %d жив после рестарта", pid)
	}
}

// b0cec742 (негатив): чужой процесс на порту без state → по-прежнему
// отказ «порт занят», чужой процесс не трогаем.
func TestEnsureForeignBusyPortStillRefused(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	port := freePort(t)
	cfg := testConfig(port)
	startHelper(t, port) // чужой процесс, state отсутствует
	waitHealth(t, cfg.Proxies["testproxy"].HealthURL)
	m := newTestManager(cfg)
	m.Probe = func(context.Context, string) error { return fmt.Errorf("timeout") }
	if _, err := m.Ensure(context.Background(), "testproxy"); err == nil ||
		!contains(err.Error(), "порт занят") {
		t.Fatalf("err = %v, want 'порт занят'", err)
	}
}

// 046fdfb9: health не поднялся и stop не удался → failure учитывается
// (раньше ветка обходила счётчик Failures/backoff).
func TestSpawnHealthTimeoutStopFailureCountsFailure(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	helperPort := freePort(t)
	healthPort := freePort(t) // закрыт: dial не пройдёт → путь спавна
	cfg := testConfig(helperPort)
	p := cfg.Proxies["testproxy"]
	p.HealthURL = "http://127.0.0.1:" + healthPort + "/health/liveliness"
	p.StartTimeoutS = 1
	cfg.Proxies["testproxy"] = p
	m := newTestManager(cfg)
	m.Probe = func(context.Context, string) error { return fmt.Errorf("down") }

	old := stopProcessFn
	stopProcessFn = func(int, string, config.ProxyConfig) error { return fmt.Errorf("kill failed") }
	t.Cleanup(func() { stopProcessFn = old })
	t.Cleanup(func() {
		if ps := readState("testproxy"); ps.PID > 0 {
			killGroup(ps.PID, syscall.SIGKILL)
		}
	})

	_, err := m.Ensure(context.Background(), "testproxy")
	if err == nil || !contains(err.Error(), "процесс не остановлен") {
		t.Fatalf("err = %v, want 'процесс не остановлен'", err)
	}
	ps := readState("testproxy")
	if ps.Failures != 1 || ps.NextRetryAt.IsZero() || ps.Desired != "error" {
		t.Fatalf("state = %+v, want Failures=1 + backoff + Desired=error", ps)
	}
}

// 6f80df77: мёртвый launchd-state (PID=0) чистится без отказа.
func TestStopLaunchdDeadStateCleans(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	if err := writeState("testproxy", persistedState{
		ManagedBy: managedByLaunchd, Desired: "running",
	}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(testConfig("4000"))
	if err := m.Stop("testproxy", false); err != nil {
		t.Fatalf("Stop dead launchd state: %v", err)
	}
	if ps := readState("testproxy"); ps.Desired != "stopped" || ps.ManagedBy != "" {
		t.Fatalf("state = %+v, want stopped/cleared", ps)
	}
}

// 6f80df77: живой launchd-процесс — без force отказ с советом bootout
// (не kickstart), с force процесс останавливается.
func TestStopLaunchdLiveProcess(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	sleep := exec.Command("/bin/sleep", "30")
	sleep.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	pid := sleep.Process.Pid
	t.Cleanup(func() {
		killGroup(pid, syscall.SIGKILL)
		_, _ = sleep.Process.Wait()
	})
	if err := writeState("testproxy", persistedState{
		PID: pid, ManagedBy: managedByLaunchd, Desired: "running",
		ProcessCommand: "/bin/sleep",
	}); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(testConfig("4000"))
	err := m.Stop("testproxy", false)
	if err == nil || !contains(err.Error(), "bootout") {
		t.Fatalf("err = %v, want bootout hint", err)
	}
	if contains(err.Error(), "kickstart") {
		t.Fatalf("err советует kickstart (рестарт, не остановку): %v", err)
	}
	if !processAlive(pid) {
		t.Fatal("launchd-процесс остановлен без force")
	}
	if err := m.Stop("testproxy", true); err != nil {
		t.Fatalf("Stop --force: %v", err)
	}
	if !waitDead(pid) {
		t.Fatalf("pid %d жив после force stop", pid)
	}
}
