package webui

// static_version_test.go —: «залипшая» вкладка и версия сборки.
// До bac79a9e статика отдавалась с max-age=86400 без валидаторов: профиль
// браузера выполнял старый app.js после деплоя (инкогнито — свежий).
// Контракт фикса:
// - index.html (no-store) несёт ?v=<версия> на всех ассетах — URL
// меняется вместе с бинарём, кэш статики не может «залипнуть»;
// - app.js знает собственную сборку (OWN_BUILD) — watchdog сравнивает
// её с /api/health.build и перезагружает вкладку при расхождении;
// - ассеты отдают ETag и отвечают 304 на If-None-Match (дешёвая
// ревалидация no-cache);
// - иконки больше не max-age=3600 (та же проблема залипания).

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func setTestBuild(t *testing.T, build string) {
	t.Helper()
	orig := BuildHash
	BuildHash = build
	t.Cleanup(func() { BuildHash = orig })
}

func TestIndexInjectsBuildAndAssetVersion(t *testing.T) {
	setTestBuild(t, "abc1234def")
	_, ts := newTestWebUI(t)

	resp, body := webReq(t, ts, http.MethodGet, "/", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /: status=%d", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("GET /: Cache-Control=%q, want no-store", got)
	}
	html := string(body)
	for _, want := range []string{
		`/app.js?v=abc1234def`,
		`/style.css?v=abc1234def`,
		`/theme.js?v=abc1234def`,
		`/markdown.js?v=abc1234def`,
		`<meta name="godpack-build" content="abc1234def">`,
		`<meta name="godpack-asset-v" content="abc1234def">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("GET /: не найдено %q", want)
		}
	}
	for _, placeholder := range []string{"__GODPACK_ASSET_V__", "__GODPACK_BUILD__", "__GODPACK_TOKEN__"} {
		if strings.Contains(html, placeholder) {
			t.Errorf("GET /: плейсхолдер %s не подменён", placeholder)
		}
	}
}

func TestAppJSCarriesOwnBuild(t *testing.T) {
	setTestBuild(t, "abc1234def")
	_, ts := newTestWebUI(t)

	resp, body := webReq(t, ts, http.MethodGet, "/app.js", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /app.js: status=%d", resp.StatusCode)
	}
	js := string(body)
	if !strings.Contains(js, `const OWN_BUILD = 'abc1234def';`) {
		t.Error("app.js: OWN_BUILD не подменён на сборку сервера")
	}
	if strings.Contains(js, "__GODPACK_BUILD__") {
		t.Error("app.js: плейсхолдер __GODPACK_BUILD__ остался")
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("app.js: Cache-Control=%q, want no-cache", got)
	}
	if etag := resp.Header.Get("ETag"); !strings.Contains(etag, "abc1234def") {
		t.Errorf("app.js: ETag=%q, want содержать сборку", etag)
	}
}

func TestAssetETagRevalidation(t *testing.T) {
	setTestBuild(t, "abc1234def")
	_, ts := newTestWebUI(t)

	resp, _ := webReq(t, ts, http.MethodGet, "/app.js", "", "", "", "")
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("app.js: нет ETag")
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/app.js", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", etag)
	resp2, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotModified {
		t.Fatalf("If-None-Match: status=%d, want 304", resp2.StatusCode)
	}
	if resp2.Header.Get("ETag") != etag {
		t.Errorf("304: ETag=%q, want %q", resp2.Header.Get("ETag"), etag)
	}
}

func TestAssetVersionDevFallbackIsContentDigest(t *testing.T) {
	setTestBuild(t, "dev")
	_, ts := newTestWebUI(t)

	resp, body := webReq(t, ts, http.MethodGet, "/", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /: status=%d", resp.StatusCode)
	}
	m := regexp.MustCompile(`/app\.js\?v=([0-9a-f]{12})`).FindStringSubmatch(string(body))
	if m == nil {
		t.Fatalf("dev-сборка: ?v= не дайджест контента: %s",
			truncateForLog(string(body), 200))
	}
	// ETag ассета в dev — тот же дайджест: пересборка с другим контентом
	// даст новый URL и новый ETag.
	resp2, _ := webReq(t, ts, http.MethodGet, "/app.js", "", "", "", "")
	if etag := resp2.Header.Get("ETag"); !strings.Contains(etag, m[1]) {
		t.Errorf("dev-сборка: ETag=%q не содержит дайджест %s", etag, m[1])
	}
}

func TestIconNoCacheWithETag(t *testing.T) {
	setTestBuild(t, "abc1234def")
	srv := &webUIServer{}

	rr := httptest.NewRecorder()
	srv.handleIcon(rr, httptest.NewRequest(http.MethodGet, "/icons/tgtmux-sprite.webp", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("icons: status=%d", rr.Code)
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("icons: Cache-Control=%q, want no-cache (было max-age=3600 — залипание между деплоях)", got)
	}
	etag := rr.Header().Get("ETag")
	if etag == "" {
		t.Fatal("icons: нет ETag")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/icons/tgtmux-sprite.webp", nil)
	req2.Header.Set("If-None-Match", etag)
	rr2 := httptest.NewRecorder()
	srv.handleIcon(rr2, req2)
	if rr2.Code != http.StatusNotModified {
		t.Fatalf("icons If-None-Match: status=%d, want 304", rr2.Code)
	}
}

func truncateForLog(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
