package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func TestInstanceCrossSessionForCwd(t *testing.T) {
	mother := t.TempDir()
	if got := instanceCrossSessionForCwd(mother); got != instances.CrossSessionOn {
		t.Fatalf("mother policy = %q, want on", got)
	}
	child := t.TempDir()
	write := func(v string) {
		if err := os.WriteFile(filepath.Join(child, ".tgtmux-instance.json"), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"cross_session":"on"}`)
	if got := instanceCrossSessionForCwd(child); got != instances.CrossSessionOn {
		t.Fatalf("on = %q", got)
	}
	write(`{"cross_session":"inbound"}`)
	if got := instanceCrossSessionForCwd(child); got != instances.CrossSessionInbound {
		t.Fatalf("inbound = %q", got)
	}
	write(`{}`)
	if got := instanceCrossSessionForCwd(child); got != instances.CrossSessionOff {
		t.Fatalf("legacy default = %q, want off", got)
	}
}

func TestConfigCrossSessionDefaultOff(t *testing.T) {
	if got := (&Config{}).InstanceCrossSession(); got != "off" {
		t.Fatalf("default = %q, want off", got)
	}
	if got := (&Config{Instance: InstanceConfig{CrossSession: "on"}}).InstanceCrossSession(); got != "on" {
		t.Fatalf("on = %q", got)
	}
	if got := (&Config{Instance: InstanceConfig{CrossSession: "bogus"}}).InstanceCrossSession(); got != "off" {
		t.Fatalf("bogus = %q", got)
	}
}
