package inbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCounts(t *testing.T) {
	dir := t.TempDir()
	write := func(name, status string) {
		t.Helper()
		var fm string
		if status != "" {
			fm = "status: " + status + "\n"
		}
		content := "---\nproto: 1\nkind: request\nfrom: tgtmux\nto: x\ndate: 2026-11-29\n" + fm + "---\n\n# t\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.md", "actual")
	write("b.md", "")
	write("c.md", "in_progress")
	write("d.md", "accepted")
	write("e.md", "resolved")
	if err := os.WriteFile(filepath.Join(dir, "f.md"), []byte("не сообщение"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "archive", "old.md"), []byte(strings.Repeat("x", 10)), 0o644); err != nil {
		t.Fatal(err)
	}
	unread, inProgress, err := Counts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if unread != 2 || inProgress != 2 {
		t.Fatalf("counts = %d/%d, want 2/2", unread, inProgress)
	}
	if u, p, err := Counts(filepath.Join(dir, "nope")); err != nil || u != 0 || p != 0 {
		t.Fatalf("missing dir: %d/%d %v", u, p, err)
	}
}
