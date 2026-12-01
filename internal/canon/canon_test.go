package canon

import (
	"regexp"
	"strings"
	"testing"
)

// порция 2: канон несёт версию среза — «канон godpack, срез
// YYYY-MM-DD», дата валидна и стоит сразу за заголовком.
func TestBlockCarriesVersion(t *testing.T) {
	if !strings.Contains(Block, VersionLine) {
		t.Fatalf("Block missing version line %q:\n%s", VersionLine, Block)
	}
	headerIdx := strings.Index(Block, Header)
	versionIdx := strings.Index(Block, VersionLine)
	if headerIdx < 0 || versionIdx < headerIdx {
		t.Fatalf("version line must follow the header immediately:\n%s", Block)
	}
	if got := Block[headerIdx+len(Header):]; !strings.HasPrefix(strings.TrimSpace(got), VersionLine) {
		t.Fatalf("version line must be the first line after the header:\n%s", Block)
	}
	if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`).MatchString(Version) {
		t.Errorf("Version = %q, want YYYY-MM-DD", Version)
	}
}

// Канон называет все опоры проекта (билет 132: «что это, где лежит,
// какая команда») — регресс на обрезание канона.
func TestBlockMentionsProjectAnchors(t *testing.T) {
	for _, marker := range []string{
		"telegram_out/", "inbox/", "vault/", "tickets/",
		"GODPACK.md", "godpack --help",
	} {
		if !strings.Contains(Block, marker) {
			t.Errorf("Block missing %q", marker)
		}
	}
	// v2: фиче-зависимые строки (recipes/bookworm) переехали в
	// SessionStart-инъекцию и не должны объявляться безусловно.
	for _, gone := range []string{"recipes/", "bookworm", "godpack run start"} {
		if strings.Contains(Block, gone) {
			t.Errorf("Block must not carry feature-specific %q", gone)
		}
	}
}

func TestWithPreamble(t *testing.T) {
	if got := WithPreamble("  "); got != "" {
		t.Fatalf("empty prompt: got %q", got)
	}
	got := WithPreamble("задача")
	if !strings.HasPrefix(got, Header) {
		t.Fatalf("canon must lead: %q", got[:min(60, len(got))])
	}
	if !strings.HasSuffix(got, "задача") {
		t.Fatalf("prompt must survive: %q", got)
	}
	if n := strings.Count(WithPreamble(WithPreamble("задача")), Header); n != 1 {
		t.Fatalf("double prepend: header count = %d", n)
	}
}
