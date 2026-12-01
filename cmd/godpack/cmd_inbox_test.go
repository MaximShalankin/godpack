package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func inboxSendFixture(t *testing.T) (*Config, string, string) {
	t.Helper()
	base := t.TempDir()
	src := filepath.Join(base, "src")
	dst := filepath.Join(base, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*SessionInfo{
		"src":      {Path: src},
		"dst_proj": {Path: dst},
	}}
	return cfg, src, dst
}

func TestInboxSendCreatesCanonicalFile(t *testing.T) {
	cfg, src, dst := inboxSendFixture(t)
	path, content, warnings, err := sendInboxMessage(cfg, src, inboxSendOptions{
		To: "dst_proj", Kind: "request", Title: "Test message", Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if !strings.HasSuffix(path, "_from-src_test-message.md") {
		t.Fatalf("filename = %q", filepath.Base(path))
	}
	if !strings.HasPrefix(path, filepath.Join(dst, "inbox")) {
		t.Fatalf("path = %q", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("file not written: %v", err)
	}
	for _, want := range []string{
		"kind: request", "from: src", "to: dst_proj", "status: actual",
		"# Test message", "hello",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("content missing %q:\n%s", want, content)
		}
	}
}

func TestInboxSendReceiptHasNoStatus(t *testing.T) {
	cfg, src, _ := inboxSendFixture(t)
	path, content, _, err := sendInboxMessage(cfg, src, inboxSendOptions{
		To: "dst_proj", Kind: "receipt", Title: "Re: test message",
		Parent: "src:inbox/2026-11-01_from-dst-proj_test-message.md",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.Base(path), "_re-test-message.md") {
		t.Fatalf("receipt filename = %q", filepath.Base(path))
	}
	if strings.Contains(content, "status:") {
		t.Fatalf("receipt must not have status:\n%s", content)
	}
	if !strings.Contains(content, "parent: src:inbox/") {
		t.Fatalf("receipt parent missing:\n%s", content)
	}
}

func TestInboxSendResolvesPathKeyAlias(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	dst := filepath.Join(base, "dst")
	for _, p := range []string{src, dst} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	key := "home/user/projects/dst"
	cfg := &Config{Sessions: map[string]*SessionInfo{
		"src": {Path: src},
		key:   {Path: dst},
	}}
	_, content, _, err := sendInboxMessage(cfg, src, inboxSendOptions{
		To: "dst", Kind: "info", Title: "Alias message",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "to: "+key) {
		t.Fatalf("content must use canonical registry key:\n%s", content)
	}
}

func TestInboxSendRefusesOverwriteAndUnknownTarget(t *testing.T) {
	cfg, src, _ := inboxSendFixture(t)
	opts := inboxSendOptions{To: "dst_proj", Kind: "info", Title: "Once"}
	if _, _, _, err := sendInboxMessage(cfg, src, opts); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := sendInboxMessage(cfg, src, opts); err == nil {
		t.Fatal("second send must refuse overwrite")
	}
	if _, _, _, err := sendInboxMessage(cfg, src, inboxSendOptions{To: "nope", Kind: "info", Title: "x"}); err == nil {
		t.Fatal("unknown target must fail")
	}
}

func TestInboxSendRejectsForeignFrom(t *testing.T) {
	cfg, src, _ := inboxSendFixture(t)
	if _, _, _, err := sendInboxMessage(cfg, src, inboxSendOptions{
		To: "dst_proj", From: "dst_proj", Kind: "info", Title: "Spoof",
	}); err == nil {
		t.Fatal("from != cwd project must fail")
	}
}

func TestInboxSendDryRunAndCyrillicSlug(t *testing.T) {
	cfg, src, dst := inboxSendFixture(t)
	path, content, _, err := sendInboxMessage(cfg, src, inboxSendOptions{
		To: "dst_proj", Kind: "info", Title: "Тестовое сообщение", Slug: "test-message", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write %s (err=%v)", path, err)
	}
	if !strings.Contains(content, "# Тестовое сообщение") {
		t.Fatalf("content = %s", content)
	}
	if _, err := os.Stat(filepath.Join(dst, "inbox")); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create inbox dir (err=%v)", err)
	}
	if _, _, _, err := sendInboxMessage(cfg, src, inboxSendOptions{
		To: "dst_proj", Kind: "info", Title: "Без слага",
	}); err == nil {
		t.Fatal("cyrillic title without --slug must fail")
	}
}
