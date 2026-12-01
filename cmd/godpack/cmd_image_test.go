package main

import (
	"reflect"
	"testing"
)

func TestBuildImageArgs(t *testing.T) {
	got := buildImageArgs("images/agent/Dockerfile", "godpack-agent:test", "9.9.9", "1.24.10", true)
	want := []string{
		"build",
		"-f", "images/agent/Dockerfile",
		"-t", "godpack-agent:test",
		"--build-arg", "CLAUDE_CLI_VERSION=9.9.9",
		"--build-arg", "GO_VERSION=1.24.10",
		"--no-cache",
		"images/agent",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildImageArgs = %#v, want %#v", got, want)
	}
}

func TestBuildImageArgsDefaultsNoCacheOff(t *testing.T) {
	got := buildImageArgs("Dockerfile", "tag", "1.0", "1.24.10", false)
	for _, a := range got {
		if a == "--no-cache" {
			t.Fatalf("unexpected --no-cache: %#v", got)
		}
	}
	if got[len(got)-1] != "." {
		t.Fatalf("context = %q, want .", got[len(got)-1])
	}
}

func TestBuildEgressImageArgs(t *testing.T) {
	got := buildEgressImageArgs("images/egress/Dockerfile", "godpack-egress:test", "6.6-24.04_beta", true)
	want := []string{
		"build",
		"-f", "images/egress/Dockerfile",
		"-t", "godpack-egress:test",
		"--build-arg", "SQUID_TAG=6.6-24.04_beta",
		"--no-cache",
		"images/egress",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildEgressImageArgs = %#v, want %#v", got, want)
	}
}
