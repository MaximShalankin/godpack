package container

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func withDockerSeams(t *testing.T, fn func(args ...string) ([]byte, error), look func(string) (string, error)) *[]string {
	t.Helper()
	oldD, oldL := dockerCmd, lookPath
	var calls []string
	dockerCmd = func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return fn(args...)
	}
	lookPath = look
	t.Cleanup(func() { dockerCmd, lookPath = oldD, oldL })
	return &calls
}

func okLook(string) (string, error) { return "/usr/bin/docker", nil }

func TestAvailableOK(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("28.0.4\n"), nil
	}, okLook)
	if err := Available(); err != nil {
		t.Fatalf("Available: %v", err)
	}
}

func TestDockerExecutableOverride(t *testing.T) {
	t.Setenv("GODPACK_DOCKER_BIN", "/bin/sh")
	if p, ok := dockerExecutable(); !ok || p != "/bin/sh" {
		t.Fatalf("dockerExecutable = %q, %v", p, ok)
	}
}

func TestAvailableNoCLI(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return nil, nil
	}, func(string) (string, error) { return "", errors.New("not found") })
	err := Available()
	if err == nil || !strings.Contains(err.Error(), "CLI") {
		t.Fatalf("want CLI error, got %v", err)
	}
}

func TestAvailableDaemonDown(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("Cannot connect to the Docker daemon"), errors.New("exit 1")
	}, okLook)
	err := Available()
	if err == nil || !strings.Contains(err.Error(), "daemon") {
		t.Fatalf("want daemon error, got %v", err)
	}
}

func TestEnsureRunningCreates(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		if args[0] == "inspect" {
			return []byte("Error: No such object: gp"), errors.New("exit 1")
		}
		return nil, nil
	}, okLook)
	runArgs := []string{"--name", "gp", "image", "sleep", "infinity"}
	if err := EnsureRunning(runArgs); err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
}

func TestEnsureRunningStartsStopped(t *testing.T) {
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch args[0] {
		case "inspect":
			return []byte("false\n"), nil
		case "start":
			return nil, nil
		}
		return nil, nil
	}, okLook)
	if err := EnsureRunning([]string{"--name", "gp", "img"}); err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	found := false
	for _, c := range *calls {
		if strings.HasPrefix(c, "start godpack-") || c == "start gp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("docker start not called: %v", *calls)
	}
}

func TestEnsureRunningRunning(t *testing.T) {
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("true\n"), nil
	}, okLook)
	if err := EnsureRunning([]string{"--name", "gp", "img"}); err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "run ") || strings.HasPrefix(c, "start ") {
			t.Fatalf("unexpected docker call: %v", *calls)
		}
	}
}

func TestEnsureRunningInspectError(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("permission denied"), errors.New("exit 1")
	}, okLook)
	if err := EnsureRunning([]string{"--name", "gp", "img"}); err == nil {
		t.Fatal("want inspect error")
	}
}

// Стоп-стабы повторяют РЕАЛЬНЫЕ ответы демона: ps -a с
// фильтром по имени на отсутствующий контейнер — пустой вывод и rc=0;
// присутствующий — строка с именем; rm -f живого — rc=0.
func TestStopIdempotent(t *testing.T) {
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		return nil, nil // ps: контейнера нет — пусто без ошибки
	}, okLook)
	if err := Stop("x"); err != nil {
		t.Fatalf("Stop absent: %v", err)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "rm ") {
			t.Fatalf("rm на отсутствующий контейнер: %v", *calls)
		}
	}
}

func TestStopRemovesAndVerifies(t *testing.T) {
	alive := true
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch {
		case strings.HasPrefix(strings.Join(args, " "), "ps "):
			if alive {
				return []byte("godpack-x\n"), nil
			}
			return nil, nil
		case strings.HasPrefix(strings.Join(args, " "), "rm "):
			alive = false
			return []byte("godpack-x\n"), nil
		}
		return nil, nil
	}, okLook)
	if err := Stop("x"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if alive {
		t.Fatal("rm не вызван")
	}
	_ = calls
}

func TestStopSurvives(t *testing.T) {
	// rm отработал, но контейнер остался — orphan: явная ошибка.
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("godpack-x\n"), nil // ps всегда видит контейнер
	}, okLook)
	if err := Stop("x"); err == nil {
		t.Fatal("want error: контейнер пережил rm -f")
	}
}

func TestStopError(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("boom"), errors.New("exit 1")
	}, okLook)
	if err := Stop("x"); err == nil {
		t.Fatal("want error")
	}
}

func TestListSessions(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		if len(args) == 0 || args[0] != "ps" {
			t.Fatalf("args = %v", args)
		}
		for _, a := range args {
			if a == "-a" || a == "--all" {
				t.Fatalf("doctor must not list stopped containers: %v", args)
			}
		}
		return []byte("b\na\n\n"), nil
	}, okLook)
	got, err := ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("ListSessions = %v", got)
	}
}

func TestContainerNetworks(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("bridge godpack-agents \n"), nil
	}, okLook)
	got, err := ContainerNetworks("godpack-proj")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"bridge", "godpack-agents"}) {
		t.Fatalf("ContainerNetworks = %v", got)
	}
}

func TestClassify(t *testing.T) {
	orphans, missing := Classify([]string{"a", "b", "z"}, []string{"a", "b", "m"})
	if !reflect.DeepEqual(orphans, []string{"z"}) {
		t.Fatalf("orphans = %v", orphans)
	}
	if !reflect.DeepEqual(missing, []string{"m"}) {
		t.Fatalf("missing = %v", missing)
	}
}
