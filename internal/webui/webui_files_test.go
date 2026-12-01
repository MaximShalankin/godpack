package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/sessionview"
)

func newFilesTestServer(t *testing.T, project string) (*webUIServer, string) {
	t.Helper()
	name := "files-test"
	cfg := &tconfig.Config{
		Enabled:  false,
		Sessions: map[string]*tconfig.SessionInfo{name: {Path: project}},
	}
	s := &webUIServer{
		port:      defaultUIPort,
		token:     "test-token",
		startedAt: time.Now(),
		views:     sessionview.NewCache(),
		jobs:      newWebJobStore(),
	}
	// Р3.1б/волна webui: конфиг отдаём через шов CurrentConfig.
	CurrentConfig = func() *tconfig.Config { return cfg }
	t.Cleanup(func() { CurrentConfig = defaultCurrentConfig })
	return s, eventlog.SID(name)
}

func filesTestRequest(path string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-Tgtmux-Token", "test-token")
	return req
}

func TestResolveSessionFile(t *testing.T) {
	project := t.TempDir()
	inside := filepath.Join(project, "user_attachments", "a.txt")
	if err := os.MkdirAll(filepath.Dir(inside), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "escape.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	realInside, err := filepath.EvalSymlinks(inside)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolveSessionFile(project, "user_attachments/a.txt"); err != nil || got != realInside {
		t.Fatalf("relative: got=%q err=%v", got, err)
	}
	if got, err := resolveSessionFile(project, inside); err != nil || got != realInside {
		t.Fatalf("absolute: got=%q err=%v", got, err)
	}
	if _, err := resolveSessionFile(project, "../secret.txt"); err == nil {
		t.Fatal("traversal outside project was allowed")
	}
	if _, err := resolveSessionFile(project, outside); err == nil {
		t.Fatal("absolute path outside project was allowed")
	}
	if _, err := resolveSessionFile(project, "escape.txt"); err == nil {
		t.Fatal("symlink escape was allowed")
	}
	if _, err := resolveSessionFile(project, ""); err == nil {
		t.Fatal("empty path was allowed")
	}
}

func TestListSessionAttachments(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "user_attachments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	older := filepath.Join(dir, "old.txt")
	newer := filepath.Join(dir, "new.png")
	if err := os.WriteFile(older, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("png"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	if err := os.Chtimes(older, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	list := listSessionAttachments(project)
	if len(list) != 2 {
		t.Fatalf("attachments=%d, want 2: %+v", len(list), list)
	}
	if list[0].Name != "new.png" || list[0].Kind != "image" {
		t.Fatalf("newest first expected: %+v", list)
	}
	if list[1].Name != "old.txt" || list[1].Kind != "text" {
		t.Fatalf("old.txt expected: %+v", list)
	}
	if list := listSessionAttachments(t.TempDir()); len(list) != 0 {
		t.Fatalf("no dir should yield no attachments: %+v", list)
	}
}

func TestWebFileKindNeverServesHTML(t *testing.T) {
	project := t.TempDir()
	html := filepath.Join(project, "page.html")
	if err := os.WriteFile(html, []byte("<script>alert(1)</script>"), 0600); err != nil {
		t.Fatal(err)
	}
	kind, ct := webFileKind(html)
	if kind != "text" || !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("kind=%q ct=%q", kind, ct)
	}
}

func TestHandleSessionFile(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "user_attachments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("hello file"), 0600); err != nil {
		t.Fatal(err)
	}
	s, sid := newFilesTestServer(t, project)

	rec := httptest.NewRecorder()
	s.handleSessionFile(rec, filesTestRequest("/api/sessions/"+sid+"/file?path="+url.QueryEscape(path)), sid)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "hello file" {
		t.Fatalf("body=%q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content-type=%q", ct)
	}

	rec = httptest.NewRecorder()
	s.handleSessionFile(rec, filesTestRequest("/api/sessions/"+sid+"/file?path="+url.QueryEscape(path)+"&download=1"), sid)
	if rec.Code != http.StatusOK {
		t.Fatalf("download status=%d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
		t.Fatalf("content-disposition=%q", cd)
	}

	rec = httptest.NewRecorder()
	s.handleSessionFile(rec, filesTestRequest("/api/sessions/"+sid+"/file?path="+url.QueryEscape("../x")), sid)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("traversal status=%d, want 403", rec.Code)
	}
}

// : 📤-событие хранит исходный путь telegram_out/x.png, а после
// отправки файл переименован в .sent — endpoint обязан отдать его по
// исходному пути (200, image/png, имя без .sent), а не 404.
func TestHandleSessionFileSentFallback(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "telegram_out")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shot.png.sent"), []byte("PNGDATA"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "failed.pdf.sent-fail"), []byte("PDFDATA"), 0600); err != nil {
		t.Fatal(err)
	}
	s, sid := newFilesTestServer(t, project)

	rec := httptest.NewRecorder()
	s.handleSessionFile(rec, filesTestRequest("/api/sessions/"+sid+"/file?path="+url.QueryEscape("telegram_out/shot.png")), sid)
	if rec.Code != http.StatusOK {
		t.Fatalf("sent fallback: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "PNGDATA" {
		t.Fatalf("body=%q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content-type=%q, want image/png (по исходному расширению)", ct)
	}

	rec = httptest.NewRecorder()
	s.handleSessionFile(rec, filesTestRequest("/api/sessions/"+sid+"/file?path="+url.QueryEscape("telegram_out/shot.png")+"&download=1"), sid)
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "shot.png") || strings.Contains(cd, ".sent") {
		t.Fatalf("content-disposition=%q, want имя без .sent", cd)
	}

	// .sent-fail — тоже отдаём (показать, ЧТО не ушло).
	rec = httptest.NewRecorder()
	s.handleSessionFile(rec, filesTestRequest("/api/sessions/"+sid+"/file?path="+url.QueryEscape("telegram_out/failed.pdf")), sid)
	if rec.Code != http.StatusOK || rec.Body.String() != "PDFDATA" {
		t.Fatalf("sent-fail fallback: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Ни файла, ни маркеров — прежний 404.
	rec = httptest.NewRecorder()
	s.handleSessionFile(rec, filesTestRequest("/api/sessions/"+sid+"/file?path="+url.QueryEscape("telegram_out/missing.png")), sid)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing: status=%d, want 404", rec.Code)
	}
}

func TestHandleSessionAttachments(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "user_attachments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	s, sid := newFilesTestServer(t, project)

	rec := httptest.NewRecorder()
	s.handleSessionAttachments(rec, filesTestRequest("/api/sessions/"+sid+"/attachments"), sid)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp webAttachmentsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Attachments) != 1 || resp.Attachments[0].Name != "a.txt" {
		t.Fatalf("resp=%+v", resp)
	}
}
