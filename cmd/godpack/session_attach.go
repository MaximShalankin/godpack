package main

// session_attach.go — реализация выхода out.session.attach[harness]
//: вложение попадает в <проект>/user_attachments/.
//
// Транспорт остаётся у канала: Telegram скачивает файл во временный путь,
// web принимает upload; пин — общее место раскладки, именования и
// переноса в проект. Соглашения именования сохранены: изображения —
// img_NNN_<ts>_photo.jpg со счётчиком .img_counter, документы —
// <ts>_<safeName>.
//
// Потребители в listener'е — через адаптер attachSession (pins_session.go).

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// AttachRequest — вход out.session.attach.
type AttachRequest struct {
	Session string
	Path    string // локальный файл (скачан/сохранён каналом)
	Name    string // желаемое имя; пусто — basename(Path)
	Kind    string // image | document
	Source  string // канал: telegram | web; пусто = web
}

// attachSessionImpl — перенос файла в user_attachments/ проекта.
func attachSessionImpl(cfg *Config, req AttachRequest) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("no config")
	}
	if req.Session == "" || req.Path == "" {
		return "", fmt.Errorf("нужны session и path")
	}
	if _, err := os.Stat(req.Path); err != nil {
		return "", err
	}
	projectPath, err := getProjectPathForSession(cfg, req.Session)
	if err != nil {
		return "", err
	}
	attachDir := filepath.Join(projectPath, "user_attachments")
	if err := os.MkdirAll(attachDir, 0755); err != nil {
		return "", fmt.Errorf("create user_attachments: %w", err)
	}
	name := req.Name
	if name == "" {
		name = filepath.Base(req.Path)
	}
	kind := req.Kind
	if kind == "" {
		kind = "document"
	}
	ts := time.Now().Format("2006-01-02_150405")

	switch kind {
	case "image":
		counter := readImageCounter(attachDir)
		dest := uniquePath(filepath.Join(attachDir, fmt.Sprintf("img_%03d_%s_photo.jpg", counter, ts)))
		if err := placeFile(req.Path, dest); err != nil {
			return "", err
		}
		// Счётчик растёт только после успешного переноса (как).
		_ = os.WriteFile(filepath.Join(attachDir, ".img_counter"), []byte(strconv.Itoa(counter+1)), 0600)
		logAttachmentEvent(req.Session, projectPath, dest, "image", req.Source, "")
		return dest, nil
	case "document":
		safeName := sanitizeFileName(name)
		if safeName == "" || safeName == "." || safeName == ".." {
			safeName = "file"
		}
		if len(safeName) > 100 {
			ext := filepath.Ext(safeName)
			safeName = safeName[:100-len(ext)] + ext
		}
		dest := uniquePath(filepath.Join(attachDir, fmt.Sprintf("%s_%s", ts, safeName)))
		if err := placeFile(req.Path, dest); err != nil {
			return "", err
		}
		logAttachmentEvent(req.Session, projectPath, dest, "document", req.Source, safeName)
		return dest, nil
	}
	return "", fmt.Errorf("неизвестный вид вложения %q", kind)
}

// logAttachmentEvent — событие вложения в event log: web UI
// рендерит таймлайн из eventlog, событие с meta.path (относительный путь
// внутри проекта) отдаётся через /api/sessions/<sid>/file.
func logAttachmentEvent(session, projectPath, dest, kind, source, name string) {
	if source == "" {
		source = "web"
	}
	rel, err := filepath.Rel(projectPath, dest)
	if err != nil {
		rel = filepath.Base(dest)
	}
	if name == "" {
		name = filepath.Base(dest)
	}
	size := int64(0)
	if st, err := os.Stat(dest); err == nil {
		size = st.Size()
	}
	icon := "📎"
	if kind == "image" {
		icon = "📷"
	}
	appendSessionEvent(session, eventlog.Event{
		Source: eventlog.SourceSystem,
		Type:   eventlog.TypeAttachment,
		Text:   fmt.Sprintf("%s %s (канал: %s)", icon, name, source),
		Meta: map[string]any{
			"path": rel, "name": name, "kind": kind,
			"size": size, "source": source,
		},
	})
}

// readImageCounter — текущий номер изображения (по умолчанию 1).
func readImageCounter(attachDir string) int {
	data, err := os.ReadFile(filepath.Join(attachDir, ".img_counter"))
	if err != nil {
		return 1
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n <= 0 {
		return 1
	}
	return n
}

// uniquePath добавляет «_2», «_3»… если имя уже занято.
func uniquePath(p string) string {
	if _, err := os.Stat(p); err != nil {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s_%d%s", base, i, ext)
		if _, err := os.Stat(cand); err != nil {
			return cand
		}
	}
}

// placeFile переносит src → dest; между разными ФС — копирование.
func placeFile(src, dest string) error {
	if err := os.Rename(src, dest); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dest)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dest)
		return err
	}
	return os.Remove(src)
}
