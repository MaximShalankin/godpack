package waves

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
)

func addSessionProject(t *testing.T, key, home string) string {
	t.Helper()
	project := filepath.Join(home, key)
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
	return project
}

func decodeFleet(t *testing.T, rr *httptest.ResponseRecorder) fleetResponse {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("fleet status = %d: %s", rr.Code, rr.Body.String())
	}
	var resp fleetResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func waitFleet(t *testing.T, ready func(fleetResponse) bool) fleetResponse {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp := decodeFleet(t, get("/api/fleet"))
		if ready(resp) {
			return resp
		}
		if time.Now().After(deadline) {
			t.Fatalf("fleet не досчитался за 10с: ready=%d pending=%d", resp.Ready, resp.Pending)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func TestFleetAggregate(t *testing.T) {
	cfg, _ := setup(t)
	home := os.Getenv("HOME")
	project2 := addSessionProject(t, "proj2", home)
	cfg.Sessions["proj2"] = &tconfig.SessionInfo{Path: project2}
	cfg.Sessions["proj"].Backend = "ds"
	cfg.Backends = map[string]map[string]string{
		"ds": {"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "100000"},
	}

	// Первый запрос ставит оба транскрипта в очередь.
	resp := decodeFleet(t, get("/api/fleet"))
	if resp.Total != 2 {
		t.Fatalf("total = %d, want 2", resp.Total)
	}
	if resp.Pending != 2 {
		t.Fatalf("pending = %d, want 2", resp.Pending)
	}

	resp = waitFleet(t, func(r fleetResponse) bool { return r.Pending == 0 && r.Ready == 2 })
	if len(resp.Sessions) != 2 {
		t.Fatalf("sessions = %d", len(resp.Sessions))
	}
	if resp.Waves != 4 || resp.LoggedTokens != 7000 {
		t.Fatalf("aggregate waves/logged = %d/%d, want 4/7000", resp.Waves, resp.LoggedTokens)
	}
	if resp.CurrentTokens != 5000 {
		t.Fatalf("current tokens = %d, want 5000", resp.CurrentTokens)
	}
	var curSum, histSum int64
	for _, v := range resp.CurrentLayers {
		curSum += v
	}
	for _, v := range resp.HistoryLayers {
		histSum += v
	}
	if curSum != resp.CurrentTokens || histSum != resp.LoggedTokens {
		t.Fatalf("layer sums: current %d/%d history %d/%d", curSum, resp.CurrentTokens, histSum, resp.LoggedTokens)
	}
	if len(resp.Days) != 1 {
		t.Fatalf("days = %+v", resp.Days)
	}
	if resp.Days[0].Total != 7000 || resp.Days[0].Waves != 4 {
		t.Fatalf("day = %+v", resp.Days[0])
	}
	foundLimit := false
	for _, s := range resp.Sessions {
		if s.Session == "proj" {
			if s.Limit != 100000 {
				t.Fatalf("limit = %d, want 100000", s.Limit)
			}
			foundLimit = true
			if len(s.Spark) != 2 || s.WaveCount != 2 || s.Current != 2500 {
				t.Fatalf("proj summary = %+v", s)
			}
		}
		if s.Session == "proj2" && s.Limit != 0 {
			t.Fatalf("proj2 limit = %d, want 0", s.Limit)
		}
	}
	if !foundLimit {
		t.Fatal("сессия proj не найдена")
	}

	// Контекстный лимит доступен и в /api/waves (режим «Сейчас»).
	rr := get("/api/waves?session=proj")
	var wresp wavesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &wresp); err != nil {
		t.Fatal(err)
	}
	if wresp.ContextLimit != 100000 || wresp.Backend != "ds" {
		t.Fatalf("waves response backend/limit = %q/%d", wresp.Backend, wresp.ContextLimit)
	}
}

func TestFleetInvalidatesOnGrowth(t *testing.T) {
	cfg, dir := setup(t)
	_ = cfg
	resp := waitFleet(t, func(r fleetResponse) bool { return r.Pending == 0 && r.Ready == 1 })
	if resp.Waves != 2 {
		t.Fatalf("waves = %d", resp.Waves)
	}
	f, err := os.OpenFile(filepath.Join(dir, "sess.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"assistant","timestamp":"2026-11-14T10:00:15Z","message":{"id":"m3","model":"test-model","usage":{"input_tokens":3000},"content":[{"type":"text","text":"again"}]}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	resp = decodeFleet(t, get("/api/fleet"))
	if resp.Pending != 1 {
		t.Fatalf("after append pending = %d, want 1", resp.Pending)
	}
	resp = waitFleet(t, func(r fleetResponse) bool { return r.Pending == 0 && r.Ready == 1 })
	if resp.Waves != 3 {
		t.Fatalf("waves after rescan = %d, want 3", resp.Waves)
	}
}

func TestFleetStatuses(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Sessions["box"] = &tconfig.SessionInfo{
		Path:      filepath.Dir(cfg.Sessions["proj"].Path),
		Container: &tconfig.ContainerRef{Enabled: true},
	}
	cfg.Sessions["oc"] = &tconfig.SessionInfo{Path: "/tmp", Harness: "opencode"}
	cfg.Sessions["empty"] = &tconfig.SessionInfo{Path: filepath.Join(t.TempDir(), "nope")}

	resp := waitFleet(t, func(r fleetResponse) bool { return r.Pending == 0 })
	status := map[string]string{}
	for _, s := range resp.Sessions {
		status[s.Session] = s.Status
	}
	if status["box"] != "unsupported" || status["oc"] != "unsupported" || status["empty"] != "empty" {
		t.Fatalf("statuses = %v", status)
	}
	if resp.Total != 4 || resp.Ready != 1 {
		t.Fatalf("total/ready = %d/%d", resp.Total, resp.Ready)
	}
}
