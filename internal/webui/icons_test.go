package webui

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

// tgtmux-sprite.webp — единственный runtime-ассет иконок:
// 352×64, WebP lossless, 11 знаков × 2 темы. 32/64 PNG и метаданные
// живут в docs/icons/ и в бинарь не попадают.
func TestTgtmuxSpriteEmbedded(t *testing.T) {
	data, err := webuiAssets.ReadFile("webui/icons/tgtmux-sprite.webp")
	if err != nil {
		t.Fatalf("sprite: %v", err)
	}
	if len(data) < 16 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatal("sprite is not a WebP (RIFF/WEBP magic)")
	}
	if len(data) > 2500 {
		t.Fatalf("sprite bytes = %d, want <= 2500 (minimal asset)", len(data))
	}
}

// tgtmux-ui-sprite.webp — иконки навигации/действий:
// 800×64, 25 знаков × 2 темы, WebP lossless.
func TestTgtmuxUISpriteEmbedded(t *testing.T) {
	data, err := webuiAssets.ReadFile("webui/icons/tgtmux-ui-sprite.webp")
	if err != nil {
		t.Fatalf("ui sprite: %v", err)
	}
	if len(data) < 16 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatal("ui sprite is not a WebP (RIFF/WEBP magic)")
	}
	if len(data) > 5000 {
		t.Fatalf("ui sprite bytes = %d, want <= 5000", len(data))
	}
}

func TestHandleIcon(t *testing.T) {
	srv := &webUIServer{}
	for _, path := range []string{
		"/icons/tgtmux-sprite.webp",
		"/icons/tgtmux-ui-sprite.webp",
	} {
		rr := httptest.NewRecorder()
		srv.handleIcon(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", path, rr.Code)
		}
		if !bytes.HasPrefix(rr.Body.Bytes(), []byte("RIFF")) {
			t.Fatalf("%s: response is not a WebP", path)
		}
		if got := rr.Header().Get("Content-Type"); got != "image/webp" {
			t.Fatalf("%s: content-type = %q", path, got)
		}
	}

	for _, path := range []string{
		"/icons/tgtmux-sprite.png",
		"/icons/tgtmux/missing_light_32.webp",
		"/icons/../app.js",
		"/icons/manifest.json",
	} {
		rr := httptest.NewRecorder()
		srv.handleIcon(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusNotFound {
			t.Fatalf("%s: status = %d, want 404", path, rr.Code)
		}
	}
}
