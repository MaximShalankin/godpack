package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// : systemd-юнит в оффлайн-инсталлере (scripts/offline/install.sh)
// обязан совпадать с шаблоном SystemdUnit — иначе установка из бандла и
// `godpack setup` дают разные юниты. Тест читает блок между маркерами
// «# BEGIN/END UNIT TEMPLATE» и сравнивает с SystemdUnit("@GODPACK_BIN@").
func TestOfflineInstallerUnitInSync(t *testing.T) {
	_, thisFile, _, _ := runtime.Caller(0)
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(thisFile)))
	installer := filepath.Join(repoRoot, "scripts", "offline", "install.sh")
	data, err := os.ReadFile(installer)
	if err != nil {
		t.Skipf("offline installer not present: %v", err)
	}
	const begin = "# BEGIN UNIT TEMPLATE"
	const end = "# END UNIT TEMPLATE"
	text := string(data)
	i := strings.Index(text, begin)
	j := strings.Index(text, end)
	if i < 0 || j < 0 || j <= i {
		t.Fatalf("unit template markers not found in %s", installer)
	}
	block := strings.TrimSpace(text[i+len(begin) : j])
	// Блок в install.sh — тело heredoc'а; маркеры-плейсхолдер @GODPACK_BIN@
	// заменяется sed'ом при установке.
	want := strings.TrimSpace(SystemdUnit("@GODPACK_BIN@"))
	if block != want {
		t.Errorf("offline installer unit template drifted from SystemdUnit:\n--- install.sh ---\n%s\n--- SystemdUnit ---\n%s", block, want)
	}
}
