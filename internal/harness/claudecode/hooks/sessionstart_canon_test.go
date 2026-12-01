package hooks

import (
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/canon"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// порция 3: SessionStart-хук отдаёт канон godpack как
// additionalContext на каждом старте/резюме — переживает компакцию,
// доезжает до всех Claude-сессий реестра, включая запущенные руками.
func TestSessionStartLinesInjectCanon(t *testing.T) {
	proj := t.TempDir()
	cfg := &tconfig.Config{
		Sessions: map[string]*tconfig.SessionInfo{
			"proj": {Path: proj, TopicID: 1},
		},
	}
	hd := &HookData{Cwd: proj, HookEventName: "SessionStart"}

	lines := sessionStartLines(cfg, hd, "proj")
	if len(lines) == 0 {
		t.Fatal("SessionStart context must not be empty for a registry session")
	}
	// Канон — первой строкой (как в withSessionPreamble): окружение до
	// сессионных сводок.
	if lines[0] != canon.Block {
		t.Fatalf("canon must lead the context, got first line:\n%.120s", lines[0])
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, canon.Header) || !strings.Contains(joined, canon.VersionLine) {
		t.Errorf("context missing canon header/version:\n%s", joined)
	}
}

// Канон идёт и сессии без inbox-сводок; с v2 за ним следует
// блок включённых фич (instances/recipes по умолчанию).
func TestSessionStartLinesCanonOnlyWhenNoSummaries(t *testing.T) {
	proj := t.TempDir()
	cfg := &tconfig.Config{
		Sessions: map[string]*tconfig.SessionInfo{
			"proj": {Path: proj, TopicID: 1},
		},
	}
	hd := &HookData{Cwd: proj}
	lines := sessionStartLines(cfg, hd, "proj")
	if len(lines) < 2 || lines[0] != canon.Block {
		t.Fatalf("канон первым + фиче-блок, got %d lines", len(lines))
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "godpack features: ") || !strings.Contains(joined, "instances") {
		t.Fatalf("нет блока фич с instances:\n%s", joined)
	}
}
