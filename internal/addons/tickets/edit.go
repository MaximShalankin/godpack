package tickets

// edit.go — форма тикета (порция 4): чтение целиком и
// пересборка по стандартной схеме полей.
//
// Схема тикета: «# Ticket-NNN: заголовок», затем блок полей
// «**Key:** value» (Status/Date/Related — известные; прочие ключи
// сохраняются как extra), затем свободное тело. Легаси-файлы без шапки:
// поля пустые, тело = весь файл — редактируется как есть; владелец
// может добавить поля формой (явная мутация — не «чиним молча»).
// Запись — целиком, но под mtime-guard и атомарно.

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// TicketForm — тикет для формы редактирования.
type TicketForm struct {
	Project string            `json:"project"`
	File    string            `json:"file"`
	Num     int               `json:"num"`
	Title   string            `json:"title"`
	Status  string            `json:"status"`
	Date    string            `json:"date"`
	Related string            `json:"related"`
	Extra   map[string]string `json:"extra,omitempty"` // прочие **Key:** поля шапки
	Body    string            `json:"body"`            // всё после блока полей
	Mtime   int64             `json:"mtime"`
}

var reHeaderField = regexp.MustCompile(`^\*\*([A-Za-z]+):\*\*\s*(.*?)\s*$`)

// splitTicket — шапка (заголовок + блок «**Key:** value») и тело.
// Порядок extra-полей сохраняется (слайс), мапа — для удобства JSON.
func splitTicket(text string) (title string, known map[string]string, extraKeys []string, extraVals map[string]string, body string) {
	known = map[string]string{}
	extraVals = map[string]string{}
	lines := strings.Split(text, "\n")
	i := 0
	if len(lines) > 0 && strings.HasPrefix(lines[0], "# ") {
		t := strings.TrimSpace(strings.TrimPrefix(lines[0], "# "))
		if j := strings.Index(t, ":"); j > 0 && strings.HasPrefix(strings.ToLower(t), "ticket-") {
			t = strings.TrimSpace(t[j+1:])
		}
		title = t
		i = 1
	} else {
		return "", known, nil, extraVals, text // легаси без шапки: всё — тело
	}
	// Пропуск пустых строк между заголовком и полями.
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	for i < len(lines) {
		m := reHeaderField.FindStringSubmatch(lines[i])
		if m == nil {
			break
		}
		k := strings.ToLower(m[1])
		switch k {
		case "status", "date", "related":
			known[k] = m[2]
		default:
			extraKeys = append(extraKeys, m[1])
			extraVals[m[1]] = m[2]
		}
		i++
	}
	// Одна отделяющая пустая строка — часть шаблона, не тела.
	if i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	return title, known, extraKeys, extraVals, strings.Join(lines[i:], "\n")
}

// ReadTicket — тикет целиком для формы. mtime — для guard'а записи.
func ReadTicket(cfg *tconfig.Config, project, file string) (TicketForm, error) {
	dir, err := projectPath(cfg, project)
	if err != nil {
		return TicketForm{}, err
	}
	base, err := ticketFile(file)
	if err != nil {
		return TicketForm{}, err
	}
	path := filepath.Join(dir, "tickets", base)
	body, err := readGuarded(path, 0)
	if err != nil {
		return TicketForm{}, err
	}
	st, _ := os.Stat(path)
	title, known, extraKeys, extraVals, rest := splitTicket(string(body))
	f := TicketForm{
		Project: project, File: base,
		Num:    ParseTicket(project, base, body).Num,
		Title:  title,
		Status: known["status"], Date: known["date"], Related: known["related"],
		Body: rest,
	}
	if st != nil {
		f.Mtime = st.ModTime().UnixNano()
	}
	if len(extraKeys) > 0 {
		f.Extra = map[string]string{}
		for _, k := range extraKeys {
			f.Extra[k] = extraVals[k]
		}
	}
	return f, nil
}

// UpdateTicket — запись формы: пересборка файла по схеме. Пустые поля
// опускаются; extra-поля из прошлого содержимого сохраняются за Related.
func UpdateTicket(cfg *tconfig.Config, project, file string, f TicketForm) (ret int64, err error) {
	defer func() { audit(project, "ticket-update:"+file, time.Now(), err) }()
	dir, err := projectPath(cfg, project)
	if err != nil {
		return 0, err
	}
	base, err := ticketFile(file)
	if err != nil {
		return 0, err
	}
	title := strings.TrimSpace(f.Title)
	if title == "" || strings.ContainsAny(title, "\n\r") {
		return 0, ErrBadRequest
	}
	path := filepath.Join(dir, "tickets", base)
	old, err := readGuarded(path, f.Mtime)
	if err != nil {
		return 0, err
	}
	num := ParseTicket(project, base, old).Num
	// extra-поля — из старого содержимого (форма их не редактирует).
	_, _, extraKeys, extraVals, _ := splitTicket(string(old))

	var b strings.Builder
	b.WriteString("# " + formatTicketNum(num) + ": " + title + "\n\n")
	if f.Status != "" {
		b.WriteString("**Status:** " + strings.ToUpper(strings.TrimSpace(f.Status)) + "\n")
	}
	if f.Date != "" {
		b.WriteString("**Date:** " + strings.TrimSpace(f.Date) + "\n")
	}
	if f.Related != "" {
		b.WriteString("**Related:** " + strings.TrimSpace(f.Related) + "\n")
	}
	for _, k := range extraKeys {
		b.WriteString("**" + k + ":** " + extraVals[k] + "\n")
	}
	b.WriteString("\n" + f.Body)
	if !strings.HasSuffix(f.Body, "\n") {
		b.WriteString("\n")
	}
	if err := writeAtomic(path, []byte(b.String())); err != nil {
		return 0, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return st.ModTime().UnixNano(), nil
}

func formatTicketNum(n int) string {
	s := strconv.Itoa(n)
	for len(s) < 3 {
		s = "0" + s
	}
	return "Ticket-" + s
}
