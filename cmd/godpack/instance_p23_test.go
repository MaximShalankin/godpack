package main

// instance_p23_test.go — P2.3: container-профиль наследуется child'ом,
// контейнер child'а гасится вместе с tmux.

import (
	"encoding/json"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/container"
)

func TestInheritContainerProfile(t *testing.T) {
	parent := &SessionInfo{Container: &tconfig.ContainerRef{Enabled: true}}
	child := &SessionInfo{}
	inheritContainerProfile(child, parent)
	if !child.ContainerEnabled() {
		t.Fatal("container flag not inherited")
	}
	// Глубокая копия: правка child не меняет parent.
	child.Container.Profile = "child-only"
	if parent.Container.Profile != "" {
		t.Fatalf("parent profile mutated: %+v", parent.Container)
	}

	parentProfile := &SessionInfo{Container: &tconfig.ContainerRef{Enabled: true, Profile: "big"}}
	child2 := &SessionInfo{}
	inheritContainerProfile(child2, parentProfile)
	if !child2.ContainerEnabled() || child2.Container.Profile != "big" {
		t.Fatalf("profile not inherited: %+v", child2.Container)
	}

	// Явный host-профиль ребёнка не перетирается.
	child3 := &SessionInfo{Container: &tconfig.ContainerRef{Enabled: false}}
	inheritContainerProfile(child3, parent)
	if child3.ContainerEnabled() {
		t.Fatal("explicit child profile overridden")
	}

	// Host-parent → host-child.
	child4 := &SessionInfo{}
	inheritContainerProfile(child4, &SessionInfo{})
	if child4.Container != nil {
		t.Fatalf("host parent must not add container: %+v", child4.Container)
	}
}

func TestStopContainerForTmux(t *testing.T) {
	var stopped []string
	old := containerStopFn
	containerStopFn = func(name string) error {
		stopped = append(stopped, name)
		return nil
	}
	t.Cleanup(func() { containerStopFn = old })

	var cfg Config
	raw := `{"sessions":{
	  "child":{"path":"/p/child","container":true},
	  "dotted":{"path":"/p/dotted","container":true},
	  "host":{"path":"/p/host"}
	}}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}

	stopContainerForTmux(sessionName("child"), &cfg)
	if len(stopped) != 1 || stopped[0] != container.SafeName("child") {
		t.Fatalf("stopped = %v", stopped)
	}

	// Host-сессия — контейнер не трогаем.
	stopContainerForTmux(sessionName("host"), &cfg)
	if len(stopped) != 1 {
		t.Fatalf("host session stopped container: %v", stopped)
	}

	// Санитайз имени (dot → underscore) как у ContainerName.
	stopContainerForTmux(sessionName("dotted"), &cfg)
	if len(stopped) != 2 || stopped[1] != container.SafeName("dotted") {
		t.Fatalf("sanitized stop = %v", stopped)
	}
}
