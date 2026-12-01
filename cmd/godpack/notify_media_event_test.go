package main

// notify_media_event_test.go —/078: 📤-событие пишется только
// после успешной отправки (раньше — до: фантомные attachment при
// неудаче забивали таймлайн).

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

func TestNotifyMediaLogsEventOnlyAfterSuccess(t *testing.T) {
	home := isolatedHome(t)
	proj := filepath.Join(home, "proj")
	outDir := filepath.Join(proj, "telegram_out")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(outDir, "chart.png")
	if err := os.WriteFile(media, []byte("\x89PNG out"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		Enabled:  true,
		Sessions: map[string]*config.SessionInfo{"sess": {Path: proj, TopicID: 77}},
	}

	stubHostContainer(t)
	// Прямой путь (без шины): pinsBus — package-level и мог остаться от
	// соседнего теста.
	oldBus := pinsBus
	pinsBus = nil
	t.Cleanup(func() { pinsBus = oldBus })
	old := notifySendPhoto
	t.Cleanup(func() { notifySendPhoto = old })

	// Неудачная отправка — события НЕТ (: фантомы).
	notifySendPhoto = func(_ *Config, _, _ int64, _, _ string) error {
		return errors.New("telegram error: Bad Request: PHOTO_INVALID_DIMENSIONS")
	}
	if err := notifyMediaViaPin(cfg, -100, 77, "photo", media, ""); err == nil {
		t.Fatal("ожидалась ошибка отправки")
	}
	if evs := readEventsFile(t, "sess"); len(evs) != 0 {
		t.Fatalf("фантомное событие при неудачной отправке: %+v", evs)
	}

	// Успешная — событие есть, путь исходный (ренейм делает вызывающий).
	notifySendPhoto = func(_ *Config, _, _ int64, _, _ string) error { return nil }
	if err := notifyMediaViaPin(cfg, -100, 77, "photo", media, ""); err != nil {
		t.Fatalf("успешная отправка: %v", err)
	}
	evs := readEventsFile(t, "sess")
	if len(evs) != 1 || evs[0].Type != "attachment" {
		t.Fatalf("событие после успеха: %+v", evs)
	}
	if evs[0].Meta["path"] != "telegram_out/chart.png" {
		t.Fatalf("meta.path: %v", evs[0].Meta["path"])
	}
}
