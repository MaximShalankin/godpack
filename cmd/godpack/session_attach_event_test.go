package main

// session_attach_event_test.go —: события вложений в event log
// (входящие через attachSessionImpl, исходящие через logOutgoingMediaEvent).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// readEventsFile — события сессии из изолированного HOME (файл — SID).
func readEventsFile(t *testing.T, session string) []eventlogEventJSON {
	t.Helper()
	home, _ := os.UserHomeDir()
	data, err := os.ReadFile(filepath.Join(home, ".godpack-logs", "events", eventlog.SID(session)+".jsonl"))
	if err != nil {
		return nil
	}
	var out []eventlogEventJSON
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev eventlogEventJSON
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("bad jsonl line: %v", err)
		}
		out = append(out, ev)
	}
	return out
}

type eventlogEventJSON struct {
	Type string         `json:"type"`
	Text string         `json:"text"`
	Meta map[string]any `json:"meta"`
}

func isolatedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	return home
}

func TestAttachSessionWritesAttachmentEvent(t *testing.T) {
	home := isolatedHome(t)
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(home, "incoming.png")
	if err := os.WriteFile(src, []byte("\x89PNG fake"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*config.SessionInfo{
		"sess": {Path: proj},
	}}

	dest, err := attachSessionImpl(cfg, AttachRequest{
		Session: "sess", Path: src, Kind: "image", Source: "telegram",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dest, filepath.Join(proj, "user_attachments")) {
		t.Fatalf("dest вне user_attachments: %s", dest)
	}

	events := readEventsFile(t, "sess")
	found := false
	for _, ev := range events {
		if ev.Type != "attachment" {
			continue
		}
		found = true
		rel, _ := ev.Meta["path"].(string)
		if !strings.HasPrefix(rel, "user_attachments/") {
			t.Errorf("meta.path не относительный: %q", rel)
		}
		if ev.Meta["source"] != "telegram" {
			t.Errorf("source: %v, want telegram", ev.Meta["source"])
		}
		if ev.Meta["kind"] != "image" {
			t.Errorf("kind: %v", ev.Meta["kind"])
		}
		if s, ok := ev.Meta["size"].(float64); !ok || s <= 0 {
			t.Errorf("size: %v", ev.Meta["size"])
		}
	}
	if !found {
		t.Fatal("событие attachment не записано")
	}
}

func TestLogOutgoingMediaEvent(t *testing.T) {
	home := isolatedHome(t)
	proj := filepath.Join(home, "proj2")
	outDir := filepath.Join(proj, "telegram_out")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(outDir, "chart.png")
	if err := os.WriteFile(media, []byte("\x89PNG out"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*config.SessionInfo{
		"sess": {Path: proj, TopicID: 77},
	}}

	logOutgoingMediaEvent(cfg, 77, "photo", media)

	events := readEventsFile(t, "sess")
	found := false
	for _, ev := range events {
		if ev.Type != "attachment" {
			continue
		}
		found = true
		if ev.Meta["source"] != "agent" {
			t.Errorf("source: %v, want agent", ev.Meta["source"])
		}
		if rel, _ := ev.Meta["path"].(string); rel != "telegram_out/chart.png" {
			t.Errorf("meta.path: %q", rel)
		}
	}
	if !found {
		t.Fatal("исходящее вложение не записано в eventlog")
	}

	// Чужой топик — тихий no-op, без файла событий.
	logOutgoingMediaEvent(cfg, 555, "photo", media)
	if evs := readEventsFile(t, "other"); len(evs) != 0 {
		t.Fatalf("не должно быть событий чужой сессии: %d", len(evs))
	}
}
