package webui

// Файлы и вложения web UI (U5): список user_attachments,
// безопасная выдача файлов внутри project path сессии и очистка аудио.
// Р4.1: маршруты ассетов (включая маскота) регистрируются здесь.

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
)

// registerAssetRoutes — веб-шов Р4.1 для статики: JS-модули регистрируются
// рядом со своими хендлерами, а не в routes() ядра. Аддоны (
// порция 4): отдача статики универсальная — /addons/<id>/*
// делегируется обработчику из addons.RegisterHandler с гейтом Enabled.
func (s *webUIServer) registerAssetRoutes(r webuiRouter) {
	r.Route("/theme.js", s.handleAsset("webui/theme.js", "application/javascript; charset=utf-8"))
	r.Route("/markdown.js", s.handleAsset("webui/markdown.js", "application/javascript; charset=utf-8"))
	r.Route("/addons/", s.handleAddonAsset)
}

// handleAddonAsset — универсальная отдача статики аддона: /addons/<id>/<rest>.
// Неизвестный/выключенный аддон или аддон без обработчика → 404 (ядро не
// ломается). Обработчик получает путь относительно корня аддона.
func (s *webUIServer) handleAddonAsset(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/addons/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		http.NotFound(w, r)
		return
	}
	s.serveAddonAsset(w, r, rest[:slash], "/addons/"+rest[:slash])
}

// serveAddonAsset — общий гейт + делегат: аддон известен и включён →
// зарегистрированный обработчик (встроенные) или каталог .godpack-addons
// (дисковые, 5.1) с путём, урезанным до относительного.
// Гибрид (waves): если у аддона есть и обработчик ядра
// (Go-API), и дисковый каталог (панель), то статический файл отдаётся с
// диска, а обработчику достаются остальные пути (/api/*). Дисковая панель
// тем самым переопределяет встроенную без правок ядра.
func (s *webUIServer) serveAddonAsset(w http.ResponseWriter, r *http.Request, id, prefix string) {
	s.scanExternalAddons() // подхват новых каталогов без рестарта
	if !addons.Known(id) {
		http.NotFound(w, r)
		return
	}
	cfg, err := s.config(false)
	if err != nil || !addons.Enabled(cfg, id, true) {
		http.NotFound(w, r)
		return
	}
	rel := "/" + strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if h, ok := addons.Handler(id); ok && !diskAddonFileExists(id, rel) {
		r2 := r.Clone(r.Context())
		u := *r.URL
		u.Path = rel
		u.RawPath = ""
		r2.URL = &u
		h.ServeHTTP(w, r2)
		return
	}
	s.serveDiskAddon(w, r, id, rel)
}

// diskAddonFileExists — в каталоге дискового аддона есть отдаваемый файл
// rel (та же sandbox-проверка, что в serveDiskAddon: whitelist расширений
// и symlink-контейнмент). Нужна для выбора «диск vs обработчик ядра».
func diskAddonFileExists(id, rel string) bool {
	name := strings.TrimPrefix(rel, "/")
	clean := path.Clean("/" + name)
	if clean == "/" || strings.HasPrefix(clean, "/../") || clean != "/"+name {
		return false
	}
	if _, ok := diskAddonExts[strings.ToLower(path.Ext(clean))]; !ok {
		return false
	}
	root := filepath.Join(addonsRoot(), id)
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	realFull, err := filepath.EvalSymlinks(full)
	if err != nil || realFull != realRoot && !strings.HasPrefix(realFull, realRoot+string(os.PathSeparator)) {
		return false
	}
	info, err := os.Stat(realFull)
	return err == nil && !info.IsDir()
}

type webAttachment struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Kind    string    `json:"kind"`
}

type webAttachmentsResponse struct {
	Session     string          `json:"session"`
	Attachments []webAttachment `json:"attachments"`
}

var webImageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".bmp": "image/bmp",
	".avif": "image/avif",
}

var webAudioTypes = map[string]string{
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg",
	".m4a": "audio/mp4", ".flac": "audio/flac", ".aac": "audio/aac",
}

var webVideoTypes = map[string]string{
	".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime",
	".m4v": "video/mp4",
}

var webTextTypes = map[string]string{
	".txt": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8",
	".markdown": "text/plain; charset=utf-8", ".log": "text/plain; charset=utf-8",
	".json": "application/json; charset=utf-8", ".yaml": "text/plain; charset=utf-8",
	".yml": "text/plain; charset=utf-8", ".toml": "text/plain; charset=utf-8",
	".ini": "text/plain; charset=utf-8", ".conf": "text/plain; charset=utf-8",
	".csv": "text/plain; charset=utf-8", ".xml": "text/plain; charset=utf-8",
	".html": "text/plain; charset=utf-8", ".htm": "text/plain; charset=utf-8",
	".css": "text/plain; charset=utf-8", ".js": "text/plain; charset=utf-8",
	".ts": "text/plain; charset=utf-8", ".go": "text/plain; charset=utf-8",
	".py": "text/plain; charset=utf-8", ".rs": "text/plain; charset=utf-8",
	".sh": "text/plain; charset=utf-8", ".sql": "text/plain; charset=utf-8",
	".c": "text/plain; charset=utf-8", ".h": "text/plain; charset=utf-8",
	".cpp": "text/plain; charset=utf-8", ".java": "text/plain; charset=utf-8",
}

// webFileKind определяет, как показывать файл. Неизвестные расширения
// сниффим по первым байтам; HTML никогда не отдаём как text/html — только
// text/plain, чтобы файл из проекта не исполнился в origin UI.
func webFileKind(path string) (kind, contentType string) {
	ext := strings.ToLower(filepath.Ext(path))
	if ct, ok := webImageTypes[ext]; ok {
		return "image", ct
	}
	if ct, ok := webAudioTypes[ext]; ok {
		return "audio", ct
	}
	if ct, ok := webVideoTypes[ext]; ok {
		return "video", ct
	}
	if ct, ok := webTextTypes[ext]; ok {
		return "text", ct
	}
	if ext == "" || strings.HasPrefix(filepath.Base(path), ".") {
		return "text", "text/plain; charset=utf-8"
	}
	f, err := os.Open(path)
	if err != nil {
		return "binary", "application/octet-stream"
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	ct := http.DetectContentType(buf[:n])
	switch {
	case strings.HasPrefix(ct, "text/"):
		return "text", "text/plain; charset=utf-8"
	case strings.Contains(ct, "json"), strings.Contains(ct, "xml"):
		return "text", "text/plain; charset=utf-8"
	case strings.HasPrefix(ct, "image/"):
		return "image", ct
	case strings.HasPrefix(ct, "audio/"):
		return "audio", ct
	case strings.HasPrefix(ct, "video/"):
		return "video", ct
	}
	return "binary", "application/octet-stream"
}

// listSessionAttachments читает <project>/user_attachments. Ошибки (нет
// папки, нет прав) означают «вложений нет» — UI просто скроет секцию.
func listSessionAttachments(projectPath string) []webAttachment {
	if projectPath == "" {
		return nil
	}
	dir := filepath.Join(projectPath, "user_attachments")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]webAttachment, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, e.Name())
		kind, _ := webFileKind(full)
		out = append(out, webAttachment{
			Name:    e.Name(),
			Path:    full,
			Size:    info.Size(),
			ModTime: info.ModTime(),
			Kind:    kind,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime.After(out[j].ModTime) })
	return out
}

// resolveSessionFile принимает абсолютный путь или путь относительно
// project path и гарантирует, что результат не выходит за его пределы
// (включая symlink-побеги).
func resolveSessionFile(projectPath, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("path required")
	}
	root, err := filepath.Abs(projectPath)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	target := raw
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target = filepath.Clean(target)
	if real, err := filepath.EvalSymlinks(target); err == nil {
		target = real
	} else if !os.IsNotExist(err) {
		return "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path is outside the session project")
	}
	return target, nil
}

func (s *webUIServer) handleSessionAttachments(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, _ := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	projectPath, err := getProjectPathForSession(cfg, name)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "path", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, webAttachmentsResponse{
		Session:     name,
		Attachments: listSessionAttachments(projectPath),
	})
}

func (s *webUIServer) handleSessionFile(w http.ResponseWriter, r *http.Request, sid string) {
	if !s.authorizeMedia(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, _ := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	projectPath, err := getProjectPathForSession(cfg, name)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "path", err.Error())
		return
	}
	reqPath := r.URL.Query().Get("path")
	path, err := resolveSessionFile(projectPath, reqPath)
	if err != nil {
		writeAPIError(w, http.StatusForbidden, "bad_path", err.Error())
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		//: событие 📤 хранит исходный путь, а после отправки файл
		// переименован (.sent / .sent-fail) — пробуем финальные пути.
		if alt, ok := sentFileFallback(path); ok {
			path = alt
			info, err = os.Stat(path)
		}
	}
	if err != nil || info.IsDir() {
		writeAPIError(w, http.StatusNotFound, "not_found", "file not found")
		return
	}

	// kind/имя — по ЗАПРОШЕННОМУ пути (расширение оригинала), а не по
	// .sent-суффиксу: иначе превью 📤-вложений скачивается вместо показа.
	kind, contentType := webFileKind(reqPath)
	download := r.URL.Query().Get("download") != ""
	if download || kind == "binary" {
		filename := filepath.Base(reqPath)
		if filename == "." || filename == "/" || filename == "" {
			filename = filepath.Base(path)
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, path)
}

// sentFileFallback — финальное имя telegram_out-файла после отправки:
// <path>.sent (успех) или <path>.sent-fail (перманентная ошибка).
// Сам path уже с суффиксом → без fallback.
func sentFileFallback(path string) (string, bool) {
	if strings.HasSuffix(path, ".sent") || strings.HasSuffix(path, ".sent-fail") {
		return "", false
	}
	for _, sfx := range []string{".sent", ".sent-fail"} {
		if st, err := os.Stat(path + sfx); err == nil && !st.IsDir() {
			return path + sfx, true
		}
	}
	return "", false
}

// cleanupAudioJobs удаляет озвучку старше maxAge: иначе каталог растёт
// бесконечно (каждый audio_short/audio_medium создаёт новый .ogg).
func cleanupAudioJobs(maxAge time.Duration) {
	dir := audioJobDir()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
			removed++
		}
	}
	if removed > 0 {
		fmt.Printf("[webui] audio cleanup: removed %d file(s) older than %s\n", removed, maxAge)
	}
}

// saveUploadToTemp сохраняет web-upload во временный файл: раскладку в
// user_attachments/ проекта делает out.session.attach.
// Имя файла и вид вложения передаются в пин отдельно.
func saveUploadToTemp(reader io.Reader) (string, error) {
	f, err := os.CreateTemp("", "godpack-upload-*")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, reader); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
