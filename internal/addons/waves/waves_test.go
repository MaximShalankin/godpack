package waves

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
)

func setup(t *testing.T) (*tconfig.Config, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(home, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := claudecode.TranscriptDir(project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sess.jsonl"), []byte(fixtureLines), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"proj": {Path: project},
	}}
	prev := CurrentConfig
	CurrentConfig = func() *tconfig.Config { return cfg }
	addons.SetAuthorizer(func(w http.ResponseWriter, r *http.Request) bool { return true })
	t.Cleanup(func() {
		CurrentConfig = prev
		addons.SetAuthorizer(nil)
	})
	return cfg, dir
}

func get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rr := httptest.NewRecorder()
	serve(rr, req)
	return rr
}

func TestAPICatalogAndDetail(t *testing.T) {
	_, dir := setup(t)

	rr := get("/api/waves?session=proj")
	if rr.Code != http.StatusOK {
		t.Fatalf("waves status = %d: %s", rr.Code, rr.Body.String())
	}
	var resp wavesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.WaveCount != 2 || len(resp.Waves) != 2 {
		t.Fatalf("waves = %+v", resp)
	}
	if resp.File != "sess.jsonl" {
		t.Fatalf("file = %q", resp.File)
	}
	if len(resp.Transcripts) != 1 || resp.Transcripts[0].File != "sess.jsonl" {
		t.Fatalf("transcripts = %+v", resp.Transcripts)
	}
	if len(resp.Layers) != len(layerDefs) {
		t.Fatalf("layers = %d", len(resp.Layers))
	}
	if resp.TotalTokens != 3500 {
		t.Fatalf("total tokens = %d, want 3500", resp.TotalTokens)
	}
	if resp.Totals["harness"] <= 0 {
		t.Fatalf("totals = %v", resp.Totals)
	}

	rr = get("/api/wave?session=proj&i=1")
	if rr.Code != http.StatusOK {
		t.Fatalf("wave status = %d: %s", rr.Code, rr.Body.String())
	}
	var wv waveResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &wv); err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, it := range wv.Items {
		sum += it.Tokens
	}
	if sum != wv.Total || wv.Total != 2500 {
		t.Fatalf("detail sum=%d total=%d items=%d", sum, wv.Total, len(wv.Items))
	}
	if wv.TotalItems == 0 || wv.Shown != len(wv.Items) {
		t.Fatalf("shown/total = %d/%d", wv.Shown, wv.TotalItems)
	}

	// 404/400-ветки.
	if rr := get("/api/waves?session=nope"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown session = %d", rr.Code)
	}
	if rr := get("/api/wave?session=proj&i=99"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown wave = %d", rr.Code)
	}
	if rr := get("/api/waves?session=proj&file=../x.jsonl"); rr.Code != http.StatusBadRequest {
		t.Fatalf("traversal file = %d", rr.Code)
	}
	if rr := get("/nope"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown path = %d", rr.Code)
	}
	_ = dir
}

func TestAPITranscriptSelection(t *testing.T) {
	_, dir := setup(t)
	old := filepath.Join(dir, "old.jsonl")
	if err := os.WriteFile(old, []byte(fixtureLines), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(filepath.Join(dir, "sess.jsonl"), now, now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	rr := get("/api/waves?session=proj")
	var resp wavesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.File != "sess.jsonl" {
		t.Fatalf("default file = %q, want newest sess.jsonl", resp.File)
	}
	if len(resp.Transcripts) != 2 {
		t.Fatalf("transcripts = %d", len(resp.Transcripts))
	}

	rr = get("/api/waves?session=proj&file=old.jsonl")
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.File != "old.jsonl" {
		t.Fatalf("selected file = %q", resp.File)
	}

	// ClaudeSessionID имеет приоритет над mtime.
	cfg := CurrentConfig()
	cfg.Sessions["proj"].ClaudeSessionID = "old"
	rr = get("/api/waves?session=proj")
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.File != "old.jsonl" {
		t.Fatalf("claude_session_id: file = %q, want old.jsonl", resp.File)
	}
}

func TestAPIErrors(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Sessions["box"] = &tconfig.SessionInfo{
		Path:      filepath.Dir(filepath.Dir(cfg.Sessions["proj"].Path)),
		Container: &tconfig.ContainerRef{Enabled: true},
	}
	cfg.Sessions["oc"] = &tconfig.SessionInfo{Path: "/tmp", Harness: "opencode"}

	rr := get("/api/waves?session=box")
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "container") {
		t.Fatalf("container = %d %s", rr.Code, rr.Body.String())
	}
	rr = get("/api/waves?session=oc")
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "opencode") {
		t.Fatalf("harness = %d %s", rr.Code, rr.Body.String())
	}

	addons.SetAuthorizer(func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusUnauthorized)
		return false
	})
	if rr := get("/api/waves?session=proj"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized = %d", rr.Code)
	}
}

// : панель вынесена в дисковый аддон godpack-addon-waves —
// ядро не регистрирует манифест и не отдаёт panel.js (гибрид: webui
// подаёт статику с диска раньше обработчика). Движок остаётся: /api/*.
func TestPanelMovedToDiskAddon(t *testing.T) {
	setup(t)
	if _, ok := addons.Get(ID); ok {
		t.Fatal("waves не должен регистрировать встроенный манифест")
	}
	if addons.Known(ID) {
		t.Fatal("waves не должен быть known без дискового аддона")
	}
	if h, ok := addons.Handler(ID); !ok || h == nil {
		t.Fatal("обработчик Go-API не зарегистрирован")
	}
	if rr := get("/panel.js"); rr.Code != http.StatusNotFound {
		t.Fatalf("panel.js = %d, want 404", rr.Code)
	}
	if rr := get("/api/waves?session=proj"); !strings.Contains(rr.Body.String(), `"wave_count"`) {
		t.Fatalf("api json: %s", rr.Body.String())
	}
}

func TestAPILimitsAndNoConfig(t *testing.T) {
	setup(t)
	rr := get("/api/waves?session=proj&limit=1")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	var resp wavesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Waves) != 1 || !resp.Truncated || resp.Offset != 1 || resp.WaveCount != 2 {
		t.Fatalf("limit response = %+v", resp)
	}
	if resp.TotalTokens != 3500 {
		t.Fatalf("total over all waves = %d, want 3500", resp.TotalTokens)
	}

	rr = get("/api/wave?session=proj&i=1&limit=1")
	var wv waveResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &wv); err != nil {
		t.Fatal(err)
	}
	if wv.Shown != 1 || wv.TotalItems <= 1 {
		t.Fatalf("wave limit: shown=%d total=%d", wv.Shown, wv.TotalItems)
	}
	if rr := get("/api/wave?session=proj"); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing i = %d", rr.Code)
	}
	if rr := get("/api/waves"); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing session = %d", rr.Code)
	}
	if rr := get("/api/waves?session=proj&file=a%2Fb.jsonl"); rr.Code != http.StatusBadRequest {
		t.Fatalf("slash file = %d", rr.Code)
	}

	prev := CurrentConfig
	CurrentConfig = nil
	defer func() { CurrentConfig = prev }()
	rr = get("/api/waves?session=proj")
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("no config = %d", rr.Code)
	}
}

func TestAPINoTranscripts(t *testing.T) {
	cfg, _ := setup(t)
	project2 := filepath.Join(t.TempDir(), "emptyproj")
	cfg.Sessions["empty"] = &tconfig.SessionInfo{Path: project2}
	// TranscriptDir(project2) не создан — 0 файлов.
	rr := get("/api/waves?session=empty")
	if rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "не найдены") {
		t.Fatalf("no transcripts = %d %s", rr.Code, rr.Body.String())
	}
}
