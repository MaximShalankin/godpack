package tickets

// parse.go — парсер тикетов и сборка доски (порция 1).
//
// Форматы шапок в проектах различаются — MVP не падает и не «чинит»
// чужие файлы: нет **Status:** → статус «неизвестно». Файл читается
// целиком, пишется никогда (мутации — порции 2–3, точечные строки).

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// StatusUnknown — колонка для тикетов без читаемого статуса.
const StatusUnknown = "неизвестно"

var (
	reTicketFile = regexp.MustCompile(`^ticket-(\d+)`)
	// Статус: строка «**Status:** X» — учтём, что двоеточие стоит ПЕРЕД
	// закрывающими звёздочками («**Status:** X»), а в дикой природе бывают
	// «**Status: DEFERRED**» и «**Status:** **WIP**». Токен чистим от
	// звёздочек (вербатим = слово, не маркдаун-обёртка).
	reStatus    = regexp.MustCompile(`^\s*\*+\s*Status\s*\**\s*:\s*\**\s*(.+)$`)
	reDate      = regexp.MustCompile(`^\*\*Date:\*\*\s*(.+?)\s*$`)
	reRelated   = regexp.MustCompile(`^\*\*Related:\*\*\s*(.+?)\s*$`)
	reCheckOpen = regexp.MustCompile(`(?m)^\s*-\s*\[ \]`)
	reCheckDone = regexp.MustCompile(`(?mi)^\s*-\s*\[x\]`)
)

// statusToken — первый токен статуса, очищенный от маркдауна.
func statusToken(line string) string {
	m := reStatus.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	tok := strings.Fields(m[1])
	if len(tok) == 0 {
		return ""
	}
	s := strings.Trim(tok[0], "* ")
	// Хвостовая пунктуация не часть статуса («DONE.» == «DONE»).
	s = strings.TrimRight(s, ".,")
	return strings.ToUpper(s)
}

// Card — карточка тикета на доске.
type Card struct {
	Project string `json:"project"`
	Num     int    `json:"num"`
	File    string `json:"file"` //.md
	Title   string `json:"title"`
	Status  string `json:"status"` // вербатим-токен шапки (OPEN, IN_PROGRESS, …)
	// StatusNorm — нормализация по спеке vault-core:
	// CLOSED→DONE и т.п.; пусто — статус неизвестен спеке (колонка вербатим).
	StatusNorm string `json:"status_norm,omitempty"`
	Date       string `json:"date,omitempty"`
	Related    string `json:"related,omitempty"`
	Done       int    `json:"done"`  // чекбоксов [x]
	Total      int    `json:"total"` // чекбоксов всего
	Mtime      int64  `json:"mtime"` // mtime файла (nano) — для mtime-guard мутаций
}

// Column — колонка доски (один статус).
type Column struct {
	Status string `json:"status"`
	Cards  []Card `json:"cards"`
}

// Board — агрегат по всем проектам реестра.
type Board struct {
	GeneratedAt time.Time `json:"generated_at"`
	Projects    []string  `json:"projects"`    // проекты с тикетами
	StatusEnum  []string  `json:"status_enum"` // enum спеки vault-core (порядок колонок)
	Columns     []Column  `json:"columns"`
	Errors      []string  `json:"errors,omitempty"` // проекты с ошибкой чтения
}

// ParseTicket — разбор одного md-файла тикета. num из имени файла;
// title — первая строка «# …» без префикса «Ticket-NNN:».
func ParseTicket(project, fileName string, body []byte) Card {
	c := Card{Project: project, File: fileName, Status: StatusUnknown}
	if m := reTicketFile.FindStringSubmatch(strings.ToLower(fileName)); m != nil {
		c.Num, _ = strconv.Atoi(m[1])
	}
	lines := strings.Split(string(body), "\n")
	for _, ln := range lines {
		if c.Title == "" && strings.HasPrefix(ln, "# ") {
			t := strings.TrimSpace(strings.TrimPrefix(ln, "# "))
			// «Ticket-NNN: Канбан-доска …» → «Канбан-доска …»
			if i := strings.Index(t, ":"); i > 0 && strings.HasPrefix(strings.ToLower(t), "ticket-") {
				t = strings.TrimSpace(t[i+1:])
			}
			c.Title = t
		}
		if st := statusToken(ln); st != "" {
			c.Status = st
		}
		if m := reDate.FindStringSubmatch(ln); m != nil {
			c.Date = m[1]
		}
		if m := reRelated.FindStringSubmatch(ln); m != nil {
			c.Related = m[1]
		}
	}
	if c.Title == "" {
		c.Title = fileName
	}
	c.Total = len(reCheckOpen.FindAll(body, -1)) + len(reCheckDone.FindAll(body, -1))
	c.Done = len(reCheckDone.FindAll(body, -1))
	return c
}

// collectProject — все тикеты одного проекта (директория <path>/tickets).
// Нет tickets/ — не ошибка (пусто). Нечитаемый файл пропускается.
func collectProject(name, dir string) ([]Card, error) {
	entries, err := os.ReadDir(filepath.Join(dir, "tickets"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var cards []Card
	for _, e := range entries {
		if e.IsDir() || !reTicketFile.MatchString(strings.ToLower(e.Name())) ||
			!strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		full := filepath.Join(dir, "tickets", e.Name())
		body, err := os.ReadFile(full)
		if err != nil {
			DebugLog("tickets: %s/%s: %v", name, e.Name(), err)
			continue
		}
		c := ParseTicket(name, e.Name(), body)
		if st, err := os.Stat(full); err == nil {
			c.Mtime = st.ModTime().UnixNano()
		}
		cards = append(cards, c)
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].Num < cards[j].Num })
	return cards, nil
}

// BuildBoard — агрегат тикетов всех проектов реестра. Проекты
// дедуплицируются по пути (несколько сессий одного проекта = одна колонка
// карточек). Колонки — по enum спеки vault-core, легаси
// нормализуется синоним-картой; неизвестные спеке — вербатим после enum.
// nil cfg → пустая доска.
func BuildBoard(cfg *tconfig.Config) Board {
	if cfg == nil {
		return Board{GeneratedAt: time.Now()}
	}
	spec := SpecTickets()
	b := Board{GeneratedAt: time.Now(), StatusEnum: spec.Enum}
	names := make([]string, 0, len(cfg.Sessions))
	for name := range cfg.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)
	seenPath := map[string]bool{}
	byStatus := map[string][]Card{}
	for _, name := range names {
		si := cfg.Sessions[name]
		if si == nil || si.Path == "" || seenPath[si.Path] {
			continue
		}
		seenPath[si.Path] = true
		cards, err := collectProject(name, si.Path)
		if err != nil {
			DebugLog("tickets: %s: %v", name, err)
			b.Errors = append(b.Errors, name)
			continue
		}
		if len(cards) == 0 {
			continue
		}
		b.Projects = append(b.Projects, name)
		for _, c := range cards {
			c.StatusNorm = spec.NormalizeStatus(c.Status)
			key := c.StatusNorm
			if key == "" {
				key = c.Status
			}
			byStatus[key] = append(byStatus[key], c)
		}
	}
	statuses := make([]string, 0, len(byStatus))
	for st := range byStatus {
		statuses = append(statuses, st)
	}
	enumIdx := map[string]int{}
	for i, e := range spec.Enum {
		enumIdx[e] = i
	}
	sort.Slice(statuses, func(i, j int) bool {
		oi, okI := enumIdx[statuses[i]]
		oj, okJ := enumIdx[statuses[j]]
		if okI && okJ {
			return oi < oj
		}
		if okI != okJ {
			return okI
		}
		return statuses[i] < statuses[j]
	})
	for _, st := range statuses {
		cards := byStatus[st]
		sort.Slice(cards, func(i, j int) bool {
			if cards[i].Project != cards[j].Project {
				return cards[i].Project < cards[j].Project
			}
			return cards[i].Num < cards[j].Num
		})
		b.Columns = append(b.Columns, Column{Status: st, Cards: cards})
	}
	return b
}

func writeJSON(w http.ResponseWriter, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
