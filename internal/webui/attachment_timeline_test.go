package webui

// attachment_timeline_test.go —: событие attachment стримится
// в /events, файл отдаётся через /file только внутри корня проекта.

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestAttachmentEventStreamsAndFileServes(t *testing.T) {
	srv, ts := newTestWebUI(t)
	home, _ := os.UserHomeDir()

	// Вложение в проекте alpha + событие в eventlog (как пишет
	// attachSessionImpl/logOutgoingMediaEvent в main).
	attachDir := filepath.Join(home, "alpha", "user_attachments")
	if err := os.MkdirAll(attachDir, 0755); err != nil {
		t.Fatal(err)
	}
	png := "\x89PNG\r\n\x1a\nfake-bytes-for-test"
	rel := "user_attachments/img_001_test.png"
	if err := os.WriteFile(filepath.Join(home, "alpha", rel), []byte(png), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append("alpha", eventlog.Event{
		TS: time.Now(), Source: "system", Type: eventlog.TypeAttachment,
		Text: "📷 img_001_test.png (канал: telegram)",
		Meta: map[string]any{"path": rel, "name": "img_001_test.png",
			"kind": "image", "size": float64(len(png)), "source": "telegram"},
	}); err != nil {
		t.Fatal(err)
	}

	sid := eventlog.SID("alpha")

	// 1. Событие появляется в ленте.
	resp, body := webReq(t, ts, http.MethodGet,
		"/api/sessions/"+sid+"/events", "", srv.token, "", "")
	if !strings.Contains(string(body), "attachment") || !strings.Contains(string(body), rel) {
		t.Fatalf("attachment-событие не в /events: %s", truncBody(string(body)))
	}

	// 2. Файл отдаётся с корректным типом и байтами.
	resp, body = webReq(t, ts, http.MethodGet,
		"/api/sessions/"+sid+"/file?path="+rel, "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("file: %d %s", resp.StatusCode, truncBody(string(body)))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content-type: %s", ct)
	}
	if !strings.Contains(string(body), "fake-bytes-for-test") {
		t.Fatal("тело файла не совпало")
	}

	// 3. Обход корня — запрет (негативные кейсы тикета).
	for _, bad := range []string{
		"../beta/secret.txt",
		"/etc/passwd",
		"../../" + filepath.Base(home) + "/.godpack.json",
	} {
		resp, body = webReq(t, ts, http.MethodGet,
			"/api/sessions/"+sid+"/file?path="+bad, "", srv.token, "", "")
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
			t.Fatalf("path=%q: %d, хочу 403/404", bad, resp.StatusCode)
		}
	}
}

func truncBody(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}
