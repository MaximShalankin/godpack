package container

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestParseBuildHash(t *testing.T) {
	cases := []struct {
		in   string
		want string
		err  bool
	}{
		{"godpack version 0.1.0 (build abc123)\n", "abc123", false},
		{"godpack version dev (build bac79a9)", "bac79a9", false},
		{"godpack version 0.1.0", "", true},
		{"(build )", "", true},
		{"(build x", "", true},
	}
	for _, c := range cases {
		got, err := ParseBuildHash(c.in)
		if c.err {
			if err == nil {
				t.Errorf("ParseBuildHash(%q) = %q, want error", c.in, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("ParseBuildHash(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
}

// writeFakeBinary — Linux ELF-заглушка: НЕ исполняется на хосте, только
// проверяется stat'ом (review P1.2: тесты не должны запускать ELF).
func writeFakeBinary(t *testing.T, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "godpack-linux-arm64")
	// ELF-магия + мусор: если кто-то попытается exec — сразу видно.
	if err := os.WriteFile(path, []byte("\x7fELF fake"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeSidecar(t *testing.T, bin, content string) string {
	t.Helper()
	path := BuildHashSidecarPath(bin)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCheckBinaryMatchingHash(t *testing.T) {
	bin := writeFakeBinary(t, 0755)
	writeSidecar(t, bin, "abc123\n")
	if err := CheckBinary(bin, "abc123"); err != nil {
		t.Fatalf("CheckBinary: %v", err)
	}
}

func TestCheckBinaryMismatch(t *testing.T) {
	bin := writeFakeBinary(t, 0755)
	writeSidecar(t, bin, "old123\n")
	err := CheckBinary(bin, "abc123")
	if err == nil || !strings.Contains(err.Error(), "old123") || !strings.Contains(err.Error(), "abc123") {
		t.Fatalf("want mismatch error, got %v", err)
	}
}

func TestCheckBinaryMissingSidecar(t *testing.T) {
	bin := writeFakeBinary(t, 0755)
	err := CheckBinary(bin, "abc123")
	if err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Fatalf("want missing-sidecar error, got %v", err)
	}
}

func TestCheckBinaryEmptySidecar(t *testing.T) {
	bin := writeFakeBinary(t, 0755)
	writeSidecar(t, bin, "  \n")
	if err := CheckBinary(bin, "abc123"); err == nil {
		t.Fatal("want error for empty sidecar")
	}
}

func TestCheckBinaryNotExecutable(t *testing.T) {
	bin := writeFakeBinary(t, 0644)
	writeSidecar(t, bin, "abc123\n")
	err := CheckBinary(bin, "abc123")
	if err == nil || !strings.Contains(err.Error(), "исполняемый") {
		t.Fatalf("want not-executable error, got %v", err)
	}
}

func TestCheckBinaryMissingBinary(t *testing.T) {
	if err := CheckBinary(filepath.Join(t.TempDir(), "absent"), "abc123"); err == nil {
		t.Fatal("want error for missing binary")
	}
}

func TestLinuxBinaryName(t *testing.T) {
	if got := LinuxBinaryName("arm64"); got != "godpack-linux-arm64" {
		t.Fatalf("LinuxBinaryName(arm64) = %q", got)
	}
	if got := LinuxBinaryName(""); !strings.HasPrefix(got, "godpack-linux-") {
		t.Fatalf("LinuxBinaryName(\"\") = %q", got)
	}
}

// Пин версии CLI в Dockerfile и в коде не должен разъезжаться.
func TestDockerfileClaudeVersionPin(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "images", "agent", "Dockerfile"))
	if err != nil {
		t.Fatalf("Dockerfile: %v", err)
	}
	m := regexp.MustCompile(`ARG CLAUDE_CLI_VERSION=(\S+)`).FindSubmatch(data)
	if m == nil {
		t.Fatal("ARG CLAUDE_CLI_VERSION не найден в Dockerfile")
	}
	if got := string(m[1]); got != ClaudeCLIVersion {
		t.Fatalf("Dockerfile CLAUDE_CLI_VERSION=%s, container.ClaudeCLIVersion=%s", got, ClaudeCLIVersion)
	}
}

// Пин версии Go toolchain в Dockerfile и в коде не должен разъезжаться
// .
func TestDockerfileGoVersionPin(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "images", "agent", "Dockerfile"))
	if err != nil {
		t.Fatalf("Dockerfile: %v", err)
	}
	m := regexp.MustCompile(`ARG GO_VERSION=(\S+)`).FindSubmatch(data)
	if m == nil {
		t.Fatal("ARG GO_VERSION не найден в Dockerfile")
	}
	if got := string(m[1]); got != GoVersion {
		t.Fatalf("Dockerfile GO_VERSION=%s, container.GoVersion=%s", got, GoVersion)
	}
}

// Пин тега ubuntu/squid в egress-Dockerfile и в коде не должен
// разъезжаться.
func TestDockerfileEgressSquidPin(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "images", "egress", "Dockerfile"))
	if err != nil {
		t.Fatalf("egress Dockerfile: %v", err)
	}
	m := regexp.MustCompile(`ARG SQUID_TAG=(\S+)`).FindSubmatch(data)
	if m == nil {
		t.Fatal("ARG SQUID_TAG не найден в images/egress/Dockerfile")
	}
	if got := string(m[1]); got != EgressSquidTag {
		t.Fatalf("Dockerfile SQUID_TAG=%s, container.EgressSquidTag=%s", got, EgressSquidTag)
	}
}
