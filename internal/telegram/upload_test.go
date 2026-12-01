package telegram

// upload_test.go — медиа-загрузки идут через UploadClient (5 мин), а не
// через общий 35-секундный HTTPClient: иначе 50-МБ файл на медленном
// канале обрывался бы по таймауту.

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withUploadStub подменяет UploadClient фейком и считает вызовы.
func withUploadStub(t *testing.T) *int {
	t.Helper()
	calls := 0
	old := UploadClient
	UploadClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		}, nil
	})}
	t.Cleanup(func() { UploadClient = old })
	return &calls
}

func TestUploadClientBudget(t *testing.T) {
	if UploadClient.Timeout != 5*time.Minute {
		t.Fatalf("UploadClient.Timeout = %s, want 5m", UploadClient.Timeout)
	}
	if UploadClient.Timeout <= HTTPClient.Timeout {
		t.Fatalf("upload budget %s must exceed API budget %s",
			UploadClient.Timeout, HTTPClient.Timeout)
	}
}

func TestMediaSendsUseUploadClient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := withUploadStub(t)
	cfg := stubConfig()

	if err := SendFile(cfg, 1, 0, path, ""); err != nil {
		t.Fatalf("SendFile: %v", err)
	}
	if err := SendVoice(cfg, 1, 0, path, ""); err != nil {
		t.Fatalf("SendVoice: %v", err)
	}
	if err := SendPhoto(cfg, 1, 0, path, ""); err != nil {
		t.Fatalf("SendPhoto: %v", err)
	}
	if *calls != 3 {
		t.Fatalf("upload calls = %d, want 3", *calls)
	}
}
