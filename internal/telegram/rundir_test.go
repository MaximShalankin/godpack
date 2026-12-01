package telegram

// rundir_test.go — pending/multiselect файлы в per-session каталоге
// координации.

import (
	"path/filepath"
	"testing"

	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestPendingAndMultiSelectPathsPerSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	old := paths.RunDirResolver
	t.Cleanup(func() { paths.RunDirResolver = old })
	contDir := filepath.Join(home, ".godpack-containers", "cont", "gp-home", ".godpack-run")
	paths.RunDirResolver = func(session string) string {
		if session == "cont" {
			return contDir
		}
		return ""
	}

	if got := GetPendingFilePath("cont"); got != filepath.Join(contDir, "godpack-pending-cont.json") {
		t.Fatalf("container pending path = %q", got)
	}
	if got := getMultiSelectFilePath("cont", 1); got != filepath.Join(contDir, "godpack-ms-cont-1.json") {
		t.Fatalf("container multiselect path = %q", got)
	}
	if got := GetPendingFilePath("host"); got != filepath.Join(home, ".godpack-run", "godpack-pending-host.json") {
		t.Fatalf("host pending path = %q", got)
	}
}
