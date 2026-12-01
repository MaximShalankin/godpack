package hooks

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// writePNG — настоящий PNG заданных габаритов (: классификация
// photo теперь проверяет размеры, байты-мусор не годятся).
func writePNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// : telegram_out/ классифицируется на photo/video/document;
// MP4/MOV уходят инлайн через sendVideo, WebM — документом.
// : photo — только в габаритных лимитах Bot API (соотношение ≤ 20,
// w+h ≤ 10000); канвас-скриншоты и нечитаемые «png» — document.
func TestTelegramOutKind(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct{ name, want string }{
		{"c.mp4", "video"},
		{"d.MOV", "video"},
		{"e.m4v", "video"},
		{"f.webm", "document"},
		{"g.pdf", "document"},
		{"h.txt", "document"},
		//: мусор с расширением png — document (нечитаемый photo
		// гарантированно упадёт на отправке).
		{"garbage.png", "document"},
	} {
		if got := telegramOutKind(write(tc.name)); got != tc.want {
			t.Errorf("%s: kind = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := telegramOutKind(writePNG(t, dir, "ok.png", 800, 600)); got != "photo" {
		t.Errorf("800x600 png: kind = %q, want photo", got)
	}
	if got := telegramOutKind(writePNG(t, dir, "ok2.JPG", 100, 100)); got != "photo" {
		t.Errorf("100x100 .JPG: kind = %q, want photo", got)
	}
	// Канвас Ганта из: соотношение 40:1 — вне лимита photo.
	if got := telegramOutKind(writePNG(t, dir, "wide.png", 4000, 100)); got != "document" {
		t.Errorf("4000x100 png: kind = %q, want document", got)
	}
	// Сумма габаритов > 10000 — вне лимита.
	if got := telegramOutKind(writePNG(t, dir, "huge.png", 9000, 2000)); got != "document" {
		t.Errorf("9000x2000 png: kind = %q, want document", got)
	}
}

// ---: перманентные ошибки снимаются маркером, 429 останавливает
// скан, PHOTO_INVALID_DIMENSIONS повторяется как document ---

// stubNotifyMedia подменяет шов отправки; возвращает журнал вызовов и
// задаёт ошибки по имени файла.
func stubNotifyMedia(t *testing.T, errs map[string]error) *[]string {
	t.Helper()
	var calls []string
	old := NotifyMedia
	NotifyMedia = func(_ *tconfig.Config, _, _ int64, kind, path, _ string) error {
		calls = append(calls, kind+":"+filepath.Base(path))
		return errs[filepath.Base(path)]
	}
	t.Cleanup(func() { NotifyMedia = old })
	return &calls
}

func outDirWith(t *testing.T, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "telegram_out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(out, f), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSendTelegramOutPermanentErrorMarked(t *testing.T) {
	dir := outDirWith(t, "broken.pdf")
	calls := stubNotifyMedia(t, map[string]error{
		"broken.pdf": errors.New("telegram error: Bad Request: wrong file identifier/HTTP URL specified"),
	})
	cfg := &tconfig.Config{}
	sendTelegramOutFiles(cfg, dir, 1, 1)
	if len(*calls) != 1 {
		t.Fatalf("calls=%v", *calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "telegram_out", "broken.pdf.sent-fail")); err != nil {
		t.Fatalf("нет маркера .sent-fail: %v", err)
	}
	// Повторный скан: маркер снимает файл с очереди.
	sendTelegramOutFiles(cfg, dir, 1, 1)
	if len(*calls) != 1 {
		t.Fatalf("повторный скан отправил снова: calls=%v", *calls)
	}
}

func TestSendTelegramOutRateLimitStopsScan(t *testing.T) {
	dir := outDirWith(t, "a.pdf", "b.pdf")
	calls := stubNotifyMedia(t, map[string]error{
		"a.pdf": errors.New("telegram error: Too Many Requests: retry after 30"),
		"b.pdf": nil,
	})
	sendTelegramOutFiles(&tconfig.Config{}, dir, 1, 1)
	if len(*calls) != 1 {
		t.Fatalf("после 429 скан обязан остановиться: calls=%v", *calls)
	}
	// Файл остался без маркера — следующий хук повторит.
	if _, err := os.Stat(filepath.Join(dir, "telegram_out", "a.pdf")); err != nil {
		t.Fatalf("a.pdf потерян: %v", err)
	}
}

func TestSendTelegramOutPhotoInvalidDimensionsFallsToDocument(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "telegram_out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	// Габариты в лимитах (иначе классификатор сам уведёт в document) —
	// повтор как document проверяем на уровне ошибки транспорта.
	writePNG(t, out, "canvas.png", 800, 600)
	var kinds []string
	old := NotifyMedia
	NotifyMedia = func(_ *tconfig.Config, _, _ int64, kind, path, _ string) error {
		kinds = append(kinds, kind)
		if kind == "photo" {
			return errors.New("telegram error: Bad Request: PHOTO_INVALID_DIMENSIONS")
		}
		return nil
	}
	t.Cleanup(func() { NotifyMedia = old })

	sendTelegramOutFiles(&tconfig.Config{}, dir, 1, 1)
	if len(kinds) != 2 || kinds[0] != "photo" || kinds[1] != "document" {
		t.Fatalf("ожидался повтор photo→document: %v", kinds)
	}
	if _, err := os.Stat(filepath.Join(out, "canvas.png.sent")); err != nil {
		t.Fatalf("после успешного document файл не помечен .sent: %v", err)
	}
}

func TestSendTelegramOutTransientErrorKeepsFile(t *testing.T) {
	dir := outDirWith(t, "net.pdf")
	stubNotifyMedia(t, map[string]error{
		"net.pdf": errors.New("dial tcp: connection refused"),
	})
	sendTelegramOutFiles(&tconfig.Config{}, dir, 1, 1)
	if _, err := os.Stat(filepath.Join(dir, "telegram_out", "net.pdf")); err != nil {
		t.Fatalf("transient-ошибка не должна снимать файл с очереди: %v", err)
	}
}
