package main

// instance_policy_test.go — P2.3 live-гэп: container-child наследует
// access-политику mother-проекта в filtered config (gated не должен
// превращаться в bypass внутри контейнера ребёнка).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestInstanceBaseName(t *testing.T) {
	cases := map[string]string{
		"proj--i001":   "proj",
		"proj":         "",
		"--i001":       "",
		"proj--iX":     "",
		"proj--i":      "",
		"proj--i001x":  "",
		"a--b--i12":    "a--b",
		"proj--I001":   "",
		"proj--i001-2": "",
	}
	for in, want := range cases {
		if got := instanceBaseName(in); got != want {
			t.Errorf("instanceBaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func writeChildFiltered(t *testing.T, cfg *Config, child string) tconfig.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "filtered.json")
	if err := writeContainerConfig(cfg, child, path); err != nil {
		t.Fatalf("writeContainerConfig: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var filtered tconfig.Config
	if err := json.Unmarshal(data, &filtered); err != nil {
		t.Fatalf("filtered config: %v", err)
	}
	return filtered
}

func TestChildInheritsProjectPolicy(t *testing.T) {
	var cfg Config
	raw := `{
	  "sessions":{
	    "proj":{"path":"/p/proj","container":true},
	    "proj--i001":{"path":"/p/proj--i001","container":true}
	  },
	  "permissions":{
	    "owner":"maxim",
	    "projects":{
	      "proj":{
	        "agent":{"autonomy":"gated","timeout_s":60},
	        "pins":{"deny":["danger-x"],"dangerous":["ok-y"]},
	        "sessions":{"proj":{"agent":{"autonomy":"gated"}}}
	      }
	    }
	  }
	}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}

	filtered := writeChildFiltered(t, &cfg, "proj--i001")
	pp, ok := filtered.Permissions.Projects["proj--i001"]
	if !ok {
		t.Fatalf("child policy missing: %+v", filtered.Permissions.Projects)
	}
	if pp.Agent.Autonomy != "gated" || pp.Agent.TimeoutS != 60 {
		t.Fatalf("agent policy = %+v", pp.Agent)
	}
	if !reflect.DeepEqual(pp.Pins.Deny, []string{"danger-x"}) ||
		!reflect.DeepEqual(pp.Pins.Dangerous, []string{"ok-y"}) {
		t.Fatalf("pins policy = %+v", pp.Pins)
	}
	sp, ok := pp.Sessions["proj--i001"]
	if !ok || sp.Agent.Autonomy != "gated" {
		t.Fatalf("session override not inherited: %+v", pp.Sessions)
	}
	if len(filtered.Permissions.Projects) != 1 {
		t.Fatalf("filtered projects = %+v", filtered.Permissions.Projects)
	}

	// Live-конфиг не мутирован наследованием.
	if _, ok := cfg.Permissions.Projects["proj--i001"]; ok {
		t.Fatal("live config mutated: child project added")
	}
	if _, ok := cfg.Permissions.Projects["proj"].Sessions["proj--i001"]; ok {
		t.Fatal("live config mutated: child session override added")
	}
}

func TestChildOwnPolicyWins(t *testing.T) {
	var cfg Config
	raw := `{
	  "sessions":{
	    "proj":{"path":"/p/proj","container":true},
	    "proj--i001":{"path":"/p/proj--i001","container":true}
	  },
	  "permissions":{
	    "owner":"maxim",
	    "projects":{
	      "proj":{"agent":{"autonomy":"gated"}},
	      "proj--i001":{"agent":{"autonomy":"full"}}
	    }
	  }
	}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	filtered := writeChildFiltered(t, &cfg, "proj--i001")
	pp := filtered.Permissions.Projects["proj--i001"]
	if pp.Agent.Autonomy != "full" {
		t.Fatalf("own child policy must win: %+v", pp.Agent)
	}
}
