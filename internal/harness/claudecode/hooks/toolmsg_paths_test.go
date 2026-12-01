package hooks

// toolmsg_paths_test.go — cache/msgID 🔧-сообщений в per-session run-dir
// (D3): host-side интерпретатор и контейнерный хук делят один
// смонтированный каталог; os.TempDir контейнера host'у недоступен.

import (
	"path/filepath"
	"testing"
)

func TestToolMsgFilesUseRunDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	runDir := filepath.Join(home, ".godpack-run")
	if got := toolCacheFile("sess"); got != filepath.Join(runDir, "godpack-cache-sess") {
		t.Fatalf("cacheFile = %q", got)
	}
	if got := toolMsgIDFile("sess"); got != filepath.Join(runDir, "godpack-msgid-sess") {
		t.Fatalf("msgIDFile = %q", got)
	}
}
