package main

// cmd_platform_test.go — тесты launchd-гейта прокси (п5):
// job отсутствует в домене, last exit code=78, мёртвый health-порт.
// launchctl и пробы подменены швами, живой launchd не трогается.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/platform"
	"github.com/MaximShalankin/godpack/internal/proxy"
)

// withLaunchdProxyFixture — конфиг с launchd-прокси (plist на диске,
// start=manual) + подменённый менеджер/снимок job'а.
func withLaunchdProxyFixture(t *testing.T, info platform.JobInfo, probeErr error) {
	t.Helper()
	home := isolateHome(t)
	oldMgr, oldCfg, oldInfo := proxyMgr, proxyWiringConfig, platformJobInfoFn
	t.Cleanup(func() { proxyMgr, proxyWiringConfig, platformJobInfoFn = oldMgr, oldCfg, oldInfo })

	agents := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "com.godpack.litellm.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := &Config{
		Backends: map[string]map[string]string{
			"glm": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000"},
		},
		Proxies: map[string]config.ProxyConfig{
			"litellm": {
				Command:   "x",
				Start:     "manual",
				HealthURL: "http://127.0.0.1:4000/health/liveliness",
			},
		},
	}
	proxyWiringConfig = func() *Config { return cfg }
	m := proxy.New(func() *config.Config { return cfg })
	m.Probe = func(ctx context.Context, url string) error { return probeErr }
	proxyMgr = m
	platformJobInfoFn = func(label string, o platform.EnsureOptions) platform.JobInfo {
		return info
	}
}

func TestProxyJobProblemsMissingJob(t *testing.T) {
	withLaunchdProxyFixture(t, platform.JobInfo{}, nil)
	problems := proxyJobProblems()
	if len(problems) != 1 || !strings.Contains(problems[0], "отсутствует в домене") {
		t.Fatalf("problems = %v, want missing-domain job", problems)
	}
}

func TestProxyJobProblemsExit78(t *testing.T) {
	withLaunchdProxyFixture(t, platform.JobInfo{Loaded: true, PID: 1, LastExitCode: 78}, nil)
	problems := proxyJobProblems()
	if len(problems) != 1 || !strings.Contains(problems[0], "78") {
		t.Fatalf("problems = %v, want exit-code-78 loop", problems)
	}
}

func TestProxyJobProblemsDeadPort(t *testing.T) {
	withLaunchdProxyFixture(t, platform.JobInfo{Loaded: true, PID: 1}, errors.New("connection refused"))
	problems := proxyJobProblems()
	if len(problems) != 1 || !strings.Contains(problems[0], "health-порт") {
		t.Fatalf("problems = %v, want dead health port", problems)
	}
}

func TestProxyJobProblemsHealthy(t *testing.T) {
	withLaunchdProxyFixture(t, platform.JobInfo{Loaded: true, PID: 1}, nil)
	if problems := proxyJobProblems(); len(problems) != 0 {
		t.Fatalf("problems = %v, want none", problems)
	}
}

func TestDoctorCheckProxiesIncludesLaunchdJobs(t *testing.T) {
	withLaunchdProxyFixture(t, platform.JobInfo{}, nil)
	out := captureStdout(t, func() error {
		if checkProxies() {
			t.Errorf("checkProxies с отсутствующим job'ом должен быть false")
		}
		return nil
	})
	if !strings.Contains(out, "отсутствует в домене") {
		t.Fatalf("doctor output = %q, want missing-domain job", out)
	}
}
