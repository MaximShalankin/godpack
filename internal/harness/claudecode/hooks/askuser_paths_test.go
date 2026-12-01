package hooks

// askuser_paths_test.go — per-session каталог координации AskUserQuestion
//: в контейнере GODPACK_HOME=gp-home, и те же
// абсолютные пути смонтированы; хостовые сессии — ~/.godpack-run.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestAskUserStateUsesRunDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	answersDir, marker := prepareAskUserState("sess")
	runDir := filepath.Join(home, ".godpack-run")
	if answersDir != filepath.Join(runDir, "godpack-answers-sess") {
		t.Fatalf("answersDir = %q", answersDir)
	}
	if marker != filepath.Join(runDir, "godpack-answering-sess") {
		t.Fatalf("marker = %q", marker)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("answering marker not created: %v", err)
	}
	if fi, err := os.Stat(answersDir); err != nil || !fi.IsDir() {
		t.Fatalf("answers dir not created: %v", err)
	}
	if got := askUserDoneMarkerPath("sess"); got != filepath.Join(runDir, "godpack-askuser-done-sess") {
		t.Fatalf("done marker = %q", got)
	}
}

// Контейнерная симуляция: GODPACK_HOME = gp-home → RunDir внутри него.
func TestAskUserStateContainerHome(t *testing.T) {
	gpHome := filepath.Join(t.TempDir(), "gp-home")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GODPACK_HOME", gpHome)
	t.Setenv("TGTMUX_HOME", "")

	answersDir, marker := prepareAskUserState("cont")
	if answersDir != filepath.Join(gpHome, ".godpack-run", "godpack-answers-cont") {
		t.Fatalf("container answersDir = %q", answersDir)
	}
	if marker != paths.RunFileFor("cont", "godpack-answering-cont") {
		t.Fatalf("container marker = %q", marker)
	}
}
