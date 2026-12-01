package telegram

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// : sendVideo принимает MP4/MOV/M4V; WebM и прочие контейнеры —
// документом; лимит 50MB.
func TestIsValidVideo(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int64) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if size > 0 {
			if err := f.Truncate(size); err != nil {
				t.Fatal(err)
			}
		}
		f.Close()
		return p
	}

	for _, name := range []string{"a.mp4", "b.MOV", "c.m4v", "d.mpeg"} {
		if err := IsValidVideo(write(name, 10)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"a.webm", "b.avi", "c.mkv"} {
		if err := IsValidVideo(write(name, 10)); err == nil {
			t.Errorf("%s: expected unsupported container error", name)
		}
	}
	if err := IsValidVideo(write("big.mp4", maxVideoSize+1)); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("oversize: err = %v, want too large", err)
	}
	if err := IsValidVideo(filepath.Join(dir, "missing.mp4")); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing: err = %v, want not found", err)
	}
}
