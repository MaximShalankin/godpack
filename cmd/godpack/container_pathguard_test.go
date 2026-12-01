package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

func TestValidateHostMediaPath(t *testing.T) {
	home := isolateHome(t)
	work := t.TempDir()
	secret := filepath.Join(home, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOPSECRET"), 0600); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(work, "telegram_out", "report.txt")
	if err := os.MkdirAll(filepath.Dir(good), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		Sessions: map[string]*SessionInfo{
			"cont": {Path: work, Container: &config.ContainerRef{Enabled: true}},
			"host": {Path: work},
		},
	}
	// Обычный файл в workdir — ок (контейнер).
	if err := validateHostMediaPath(cfg, "cont", good); err != nil {
		t.Fatalf("good path: %v", err)
	}
	// Произвольный host-файл — отказ.
	if err := validateHostMediaPath(cfg, "cont", secret); err == nil {
		t.Fatal("host secret outside roots must be rejected")
	}
	// Симлинк внутри workdir на host-файл — отказ (CWE-59, суть аудита).
	link := filepath.Join(work, "telegram_out", "leak.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if err := validateHostMediaPath(cfg, "cont", link); err == nil ||
		!strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink must be rejected: %v", err)
	}
	// Симлинк на файл ВНУТРИ корней — тоже отказ (Lstat-правило строго).
	inner := filepath.Join(work, "telegram_out", "inner-link.txt")
	if err := os.Symlink(good, inner); err != nil {
		t.Fatal(err)
	}
	if err := validateHostMediaPath(cfg, "cont", inner); err == nil {
		t.Fatal("any symlink must be rejected")
	}
	// Каталог — отказ.
	if err := validateHostMediaPath(cfg, "cont", work); err == nil {
		t.Fatal("dir must be rejected")
	}
	// Host-сессия — прежняя семантика (гвард не применяется).
	if err := validateHostMediaPath(cfg, "host", secret); err != nil {
		t.Fatalf("host session must skip guard: %v", err)
	}
	// Пустая сессия (web UI/owner) — гвард не применяется.
	if err := validateHostMediaPath(cfg, "", secret); err != nil {
		t.Fatalf("empty session must skip guard: %v", err)
	}
}

func TestRegularFileNoFollow(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(f, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := regularFileNoFollow(f); err != nil {
		t.Fatalf("regular: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(f, link); err != nil {
		t.Fatal(err)
	}
	if err := regularFileNoFollow(link); err == nil {
		t.Fatal("symlink must fail")
	}
	if err := regularFileNoFollow(dir); err == nil {
		t.Fatal("dir must fail")
	}
}

func TestPathWithinRoots(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "a", "b.txt")
	if err := os.MkdirAll(filepath.Dir(inside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := pathWithinRoots(inside, root); err != nil {
		t.Fatalf("inside: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "x.txt")
	if err := os.WriteFile(outside, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := pathWithinRoots(outside, root); err == nil {
		t.Fatal("outside must fail")
	}
	// Traversal через .. — канонизация обязана вывести наружу.
	trav := filepath.Join(root, "a", "..", "..", filepath.Base(outside))
	if _, err := pathWithinRoots(trav, root); err == nil {
		t.Fatal("traversal must fail")
	}
}
