package main

// version_test.go —: формат --version и semver дефолта.

import (
	"regexp"
	"testing"
)

func TestVersionStringUsesInjectedValues(t *testing.T) {
	oldV, oldB := version, buildHash
	t.Cleanup(func() { version, buildHash = oldV, oldB })
	version = "0.1.0"
	buildHash = "abc1234"
	if got, want := versionString(), "godpack version 0.1.0 (build abc1234)"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestDefaultVersionIsSemver(t *testing.T) {
	re := regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	if !re.MatchString(version) {
		t.Fatalf("default version %q is not semver", version)
	}
}
