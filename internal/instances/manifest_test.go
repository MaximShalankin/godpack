package instances

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadManifestPrefersNew(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, LegacyManifestName), []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte("current"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "current" {
		t.Fatalf("manifest = %q, want current", data)
	}
}

func TestReadManifestLegacyFallback(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, LegacyManifestName), []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "legacy" {
		t.Fatalf("manifest = %q, want legacy", data)
	}
}

func TestReadManifestMissing(t *testing.T) {
	if _, err := ReadManifest(t.TempDir()); !os.IsNotExist(err) {
		t.Fatalf("want not-exist, got %v", err)
	}
}
