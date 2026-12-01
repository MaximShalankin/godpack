package main

// p3_sugar_test.go — `/new docker:NAME`, `godpack start --docker` sugar и
// generic-в-контейнере.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/harness/generic"
)

func TestParseNewArgs(t *testing.T) {
	cases := []struct {
		in      string
		rest    string
		docker  bool
		harness string
	}{
		{"proj", "proj", false, "claudecode"},
		{"docker:proj", "proj", true, "claudecode"},
		{"gen:codex", "codex", false, "generic"},
		{"oc:agent", "agent", false, "opencode"},
		{"docker:gen:codex", "codex", true, "generic"},
		{"docker:oc:agent", "agent", true, "opencode"},
		{" docker:proj ", "proj", true, "claudecode"},
	}
	for _, c := range cases {
		rest, docker, harness := parseNewArgs(c.in)
		if rest != c.rest || docker != c.docker || harness != c.harness {
			t.Errorf("parseNewArgs(%q) = (%q,%v,%q), want (%q,%v,%q)",
				c.in, rest, docker, harness, c.rest, c.docker, c.harness)
		}
	}
}

func TestParseStartArgs(t *testing.T) {
	docker, rest := parseStartArgs([]string{"--docker", "p", "/w", "hello"})
	if !docker || len(rest) != 3 || rest[0] != "p" {
		t.Fatalf("--docker parse = %v %v", docker, rest)
	}
	docker, rest = parseStartArgs([]string{"p", "/w", "hello"})
	if docker || len(rest) != 3 {
		t.Fatalf("plain parse = %v %v", docker, rest)
	}
}

func TestPreconfigureContainerSession(t *testing.T) {
	home := isolateHome(t)
	raw := `{"bot_token":"x","sessions":{"proj":{"path":"/p"},"proj2":{"path":"/p2"}}}`
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initConfigStore(); err != nil {
		t.Fatalf("initConfigStore: %v", err)
	}
	old := containerAvailableFn
	t.Cleanup(func() { containerAvailableFn = old })

	// Docker недоступен → ошибка до изменения конфига.
	containerAvailableFn = func() error { return fmt.Errorf("docker down") }
	if err := preconfigureContainerSession("proj"); err == nil || !strings.Contains(err.Error(), "docker down") {
		t.Fatalf("want docker error, got %v", err)
	}
	if cfg := currentConfig(); cfg.Sessions["proj"] == nil || cfg.Sessions["proj"].Container != nil {
		t.Fatalf("config mutated on docker error: %+v", cfg.Sessions["proj"])
	}

	// Docker есть → профиль включён.
	containerAvailableFn = func() error { return nil }
	if err := preconfigureContainerSession("proj2"); err != nil {
		t.Fatalf("preconfigure: %v", err)
	}
	if cfg := currentConfig(); cfg.Sessions["proj2"] == nil || !cfg.Sessions["proj2"].ContainerEnabled() {
		t.Fatalf("container flag not set: %+v", cfg.Sessions["proj2"])
	}
	if err := preconfigureContainerSession(""); err == nil {
		t.Fatal("empty name must fail")
	}
}

func TestStartContainerGenericPane(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t) // proj: container + ds backend
	var ensuredArgs []string
	var gotCtr string
	var gotArgv []string

	oldE, oldS := containerEnsureRunFn, containerGenericSessionFn
	t.Cleanup(func() { containerEnsureRunFn, containerGenericSessionFn = oldE, oldS })
	containerEnsureRunFn = func(args []string) error { ensuredArgs = args; return nil }
	containerGenericSessionFn = func(name, workDir, containerName string, argv []string) error {
		gotCtr, gotArgv = containerName, argv
		return nil
	}

	profile := generic.Profile{Bin: "codex", Args: []string{"--oss", "-m", "qwen"}}
	if err := startContainerGenericPane(cfg, "proj", "/p/proj", profile, "claude-proj"); err != nil {
		t.Fatalf("startContainerGenericPane: %v", err)
	}
	if gotCtr != "godpack-proj" {
		t.Fatalf("container = %q", gotCtr)
	}
	if len(gotArgv) != 4 || gotArgv[0] != "codex" || gotArgv[1] != "--oss" {
		t.Fatalf("argv = %v", gotArgv)
	}
	joined := strings.Join(ensuredArgs, " ")
	if strings.Contains(joined, "/usr/local/bin/godpack") {
		t.Fatalf("generic container must not mount godpack: %v", ensuredArgs)
	}
	if !strings.Contains(joined, "-e GODPACK_CONTAINER=1") {
		t.Fatalf("container env missing: %v", ensuredArgs)
	}
	// filtered config для generic не обязателен, но per-session state создан.
	if _, err := os.Stat(filepath.Join(containerSafeTestHome(t), ".godpack-containers", "proj")); err != nil {
		t.Fatalf("per-session dirs: %v", err)
	}
}

// containerSafeTestHome — GODPACK_HOME текущего теста.
func containerSafeTestHome(t *testing.T) string {
	t.Helper()
	return os.Getenv("GODPACK_HOME")
}

// : generic-путь обязан гейтить egress fail-closed так же, как
// claudecode (startContainerPane): прокси лежит → понятный отказ ДО
// EnsureRunning, а не тихий no-network в internal-сети.
func TestStartContainerGenericPaneEgressFailClosed(t *testing.T) {
	isolateHome(t)
	cfg := testContainerCfg(t)
	cfg.Container.Egress = "proxy"

	oldE, oldS, oldEgress, oldGate := containerEnsureRunFn, containerGenericSessionFn,
		containerEnsureEgressFn, egressSpawnGateFn
	t.Cleanup(func() {
		containerEnsureRunFn, containerGenericSessionFn, containerEnsureEgressFn, egressSpawnGateFn =
			oldE, oldS, oldEgress, oldGate
	})
	//: reconcile-гейт подменяем — иначе тест уйдёт в
	// реальный docker (швы SessionIPs/Apply живут в internal/container).
	egressSpawnGateFn = func(*Config, string) error { return nil }
	ensureCalled := false
	containerEnsureRunFn = func([]string) error { ensureCalled = true; return nil }
	containerGenericSessionFn = func(_, _, _ string, _ []string) error { return nil }

	profile := generic.Profile{Bin: "codex"}

	// Прокси лежит → отказ с понятной ошибкой, контейнер не поднимается.
	containerEnsureEgressFn = func(container.EgressSpec) error {
		return errors.New("squid не отвечает")
	}
	err := startContainerGenericPane(cfg, "proj", "/p/proj", profile, "claude-proj")
	if err == nil || !strings.Contains(err.Error(), "egress-прокси недоступен") {
		t.Fatalf("want fail-closed egress error, got %v", err)
	}
	if ensureCalled {
		t.Fatal("EnsureRunning вызван при лежачем прокси")
	}

	// Прокси жив → спавн идёт дальше.
	containerEnsureEgressFn = func(container.EgressSpec) error { return nil }
	if err := startContainerGenericPane(cfg, "proj", "/p/proj", profile, "claude-proj"); err != nil {
		t.Fatalf("healthy proxy must pass: %v", err)
	}
	if !ensureCalled {
		t.Fatal("EnsureRunning не вызван при живом прокси")
	}

	// Режим off: гейт не вызывается вовсе.
	cfg.Container.Egress = ""
	egressCalls := 0
	containerEnsureEgressFn = func(container.EgressSpec) error { egressCalls++; return nil }
	if err := startContainerGenericPane(cfg, "proj", "/p/proj", profile, "claude-proj"); err != nil {
		t.Fatalf("off mode: %v", err)
	}
	if egressCalls != 0 {
		t.Fatalf("off mode must not call EnsureEgress: %d", egressCalls)
	}
}
