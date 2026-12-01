package tickets

// mutate.go — мутации тикетов (порция 2): смена статуса,
// создание, переименование. Правила из тикета:
// - писать можно только в проекты из реестра (путь — из конфига,
// не от клиента; чужой → ErrForbidden);
// - перезапись точечная (строка Status / заголовок), не файла целиком;
// - mtime-guard: клиент шлёт mtime из board, при расхождении —
// ErrConflict (файл правили снаружи);
// - запись атомарная (tmp + rename в той же директории).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

var (
	// ErrForbidden — проект вне реестра (или без пути).
	ErrForbidden = errors.New("project not in registry")
	// ErrConflict — mtime не сошёлся: файл меняли снаружи.
	ErrConflict = errors.New("file changed on disk (mtime mismatch)")
	// ErrNotFound — нет такого тикета/проекта.
	ErrNotFound = errors.New("not found")
	// ErrBadRequest — невалидный ввод.
	ErrBadRequest = errors.New("bad request")
)

// reStatusLine — строка статуса целиком (для точечной замены).
var reStatusLine = regexp.MustCompile(`(?m)^\s*\**\s*Status\s*\**\s*:\s*\**.*$`)

// insertStatusLine — вставка строки статуса после первого заголовка
// «# ». Файлов без заголовка, но с YAML-фронтматтером (--- … ---) —
// сразу после закрывающего ---. false — ни того ни другого.
func insertStatusLine(text, statusLine string) (string, bool) {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines)+2)
	inserted := false
	fmEnd := -1 // закрывающий --- фронтматтера
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				fmEnd = i
				break
			}
		}
	}
	for i, ln := range lines {
		out = append(out, ln)
		if inserted {
			continue
		}
		if strings.HasPrefix(ln, "# ") {
			out = append(out, "", statusLine)
			inserted = true
		} else if i == fmEnd {
			out = append(out, "", statusLine, "")
			inserted = true
		}
	}
	if !inserted {
		return "", false
	}
	return strings.Join(out, "\n"), true
}

// projectPath — путь проекта из реестра (никогда не от клиента).
func projectPath(cfg *tconfig.Config, project string) (string, error) {
	if cfg == nil {
		return "", ErrForbidden
	}
	si := cfg.Sessions[project]
	if si == nil || si.Path == "" {
		return "", ErrForbidden
	}
	return si.Path, nil
}

// ticketFile — имя файла тикета: строго ticket-NNN....md, без путей.
func ticketFile(file string) (string, error) {
	if file == "" || file != filepath.Base(file) ||
		!reTicketFile.MatchString(strings.ToLower(file)) ||
		!strings.HasSuffix(file, ".md") {
		return "", ErrBadRequest
	}
	return file, nil
}

// readGuarded — чтение с mtime-guard: want=0 отключает проверку.
func readGuarded(path string, want int64) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if want != 0 && st.ModTime().UnixNano() != want {
		return nil, ErrConflict
	}
	return os.ReadFile(path)
}

// writeAtomic — tmp+rename в той же директории.
func writeAtomic(path string, body []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ticket-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// SetTicketStatus — смена статуса: замена строки Status с сохранением
// суффикса-комментария («(порция 2)» и т.п. остаётся). Строки нет —
// вставляем после заголовка «# » (явная мутация владельца, не «чиним
// молча»). Возвращает mtime нового файла.
func SetTicketStatus(cfg *tconfig.Config, project, file, status string, mtime int64) (ret int64, err error) {
	defer func() { audit(project, "ticket-status:"+file+"→"+status, time.Now(), err) }()
	dir, err := projectPath(cfg, project)
	if err != nil {
		return 0, err
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status == "" || strings.ContainsAny(status, " \t\n") {
		return 0, ErrBadRequest
	}
	base, err := ticketFile(file)
	if err != nil {
		return 0, err
	}
	path := filepath.Join(dir, "tickets", base)
	body, err := readGuarded(path, mtime)
	if err != nil {
		return 0, err
	}
	text := string(body)
	if newText, ok := replaceStatusLine(text, status); ok {
		text = newText
	} else {
		// Нет строки статуса — вставка после первого «# ».
		var ok bool
		text, ok = insertStatusLine(text, "**Status:** "+status)
		if !ok {
			return 0, ErrBadRequest
		}
	}
	if err := writeAtomic(path, []byte(text)); err != nil {
		return 0, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return st.ModTime().UnixNano(), nil
}

// SetTicketTitle — переименование: замена первой строки «# …»,
// префикс «Ticket-NNN:» сохраняется (или добавляется из имени файла).
func SetTicketTitle(cfg *tconfig.Config, project, file, title string, mtime int64) (ret int64, err error) {
	defer func() { audit(project, "ticket-title:"+file, time.Now(), err) }()
	dir, err := projectPath(cfg, project)
	if err != nil {
		return 0, err
	}
	title = strings.TrimSpace(title)
	if title == "" || strings.ContainsAny(title, "\n\r") {
		return 0, ErrBadRequest
	}
	base, err := ticketFile(file)
	if err != nil {
		return 0, err
	}
	path := filepath.Join(dir, "tickets", base)
	body, err := readGuarded(path, mtime)
	if err != nil {
		return 0, err
	}
	num := ParseTicket(project, base, body).Num
	lines := strings.Split(string(body), "\n")
	for i, ln := range lines {
		if strings.HasPrefix(ln, "# ") {
			lines[i] = fmt.Sprintf("# Ticket-%03d: %s", num, title)
			if err := writeAtomic(path, []byte(strings.Join(lines, "\n"))); err != nil {
				return 0, err
			}
			st, err := os.Stat(path)
			if err != nil {
				return 0, err
			}
			return st.ModTime().UnixNano(), nil
		}
	}
	return 0, ErrBadRequest
}

// createTemplate — шаблон нового тикета: стандартная структура
// (замечание владельца 2026-11-01: «тикет всегда с одними и теми же
// полями», «шаблон пустой и неполный»). Канон снят с…076:
// шапка Status/Date/Related + Цель + Порции + DoD + Риски + Хронология.
const createTemplate = `# Ticket-%03d: %s

**Status:** OPEN
**Date:** %s
**Related:** —

## 0. Цель

%s

## 1. Порции

1. …

## 2. DoD

- [ ] …

## 3. Риски и ограничения

- …

## Хронология

- %s — создан через доску .
`

// CreateTicket — новый тикет в проекте реестра: следующий номер по
// проекту (max+1 среди ticket-NNN*.md), шаблон шапки. Возвращает карту.
func CreateTicket(cfg *tconfig.Config, project, title, goal string) (c Card, err error) {
	defer func() { audit(project, "ticket-create:"+title, time.Now(), err) }()
	dir, err := projectPath(cfg, project)
	if err != nil {
		return Card{}, err
	}
	title = strings.TrimSpace(title)
	if title == "" || strings.ContainsAny(title, "\n\r") {
		return Card{}, ErrBadRequest
	}
	goal = strings.TrimSpace(goal)
	if goal == "" {
		goal = "…"
	}
	tdir := filepath.Join(dir, "tickets")
	entries, err := os.ReadDir(tdir)
	if err != nil {
		return Card{}, err
	}
	maxNum := 0
	for _, e := range entries {
		if m := reTicketFile.FindStringSubmatch(strings.ToLower(e.Name())); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > maxNum {
				maxNum = n
			}
		}
	}
	num := maxNum + 1
	name := fmt.Sprintf("ticket-%03d.md", num)
	path := filepath.Join(tdir, name)
	today := time.Now().Format("2006-01-02")
	body := fmt.Sprintf(createTemplate, num, title, today, goal, today)
	// O_EXCL: гонка двух созданий — проигравший получает ошибку.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return Card{}, err
	}
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		return Card{}, err
	}
	if err := f.Close(); err != nil {
		return Card{}, err
	}
	st, _ := os.Stat(path)
	c = ParseTicket(project, name, []byte(body))
	if st != nil {
		c.Mtime = st.ModTime().UnixNano()
	}
	return c, nil
}

// audit — строка в едином audit-логе действий (S3).
func audit(project, action string, started time.Time, err error) {
	actions.LogAction(eventlog.SourceUI, project, action, started, err)
}

// httpError — маппинг доменных ошибок в HTTP-коды. Форма ответа — как у
// webui ({"error":{"code","message"}}) — app.js покажет message как есть.
func httpError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	ecode := "internal"
	switch {
	case errors.Is(err, ErrForbidden):
		code, ecode = http.StatusForbidden, "forbidden"
	case errors.Is(err, ErrConflict):
		code, ecode = http.StatusConflict, "conflict"
	case errors.Is(err, ErrAlreadyInProgress):
		code, ecode = http.StatusConflict, "already_in_progress"
	case errors.Is(err, ErrNotFound):
		code, ecode = http.StatusNotFound, "not_found"
	case errors.Is(err, ErrBadRequest):
		code, ecode = http.StatusBadRequest, "bad_request"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": ecode, "message": err.Error()},
	})
}
