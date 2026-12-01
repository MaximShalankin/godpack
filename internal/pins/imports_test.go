package pins

// imports_test.go — архитектурный инвариант: `internal/pins`
// остаётся stdlib-only и не знает доменов. Пакет — публичный контракт
// шины; его нельзя «подтянуть» к config/statusfeed/webui.

import (
	"os/exec"
	"strings"
	"testing"
)

func TestStdlibOnly(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go tool недоступен")
	}
	out, err := exec.Command("go", "list", "-f", "{{join .Imports \"\\n\"}}", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, imp := range strings.Fields(string(out)) {
		first := strings.SplitN(imp, "/", 2)[0]
		if strings.Contains(first, ".") {
			t.Errorf("internal/pins импортирует %q — разрешён только stdlib", imp)
		}
	}
}
