// watch.go — долгосрочная политика реакции сессии на inbox.
//
// Inbox остаётся pull-протоколом: watcher не заменяет его, а добавляет
// управляемую доставку. Режим хранится в SessionInfo.InboxMode:
//
//	off — не реагировать (и не печатать SessionStart-сводку);
//	lazy — сводка при старте + строка в контекст при следующем prompt;
//	force — любое новое сообщение (request/info/receipt): автостарт сессии
//
// (если нужно) и prompt сразу;
//
//	queue — если сессия запущена, prompt «сейчас или в очередь»;
//
// если остановлена — не стартовать, ждать следующего старта.
//
// Текущий ход агента не прерывается: force/queue доставляют текст в tmux,
// Claude подхватывает его после завершения текущего хода.
//
// Пакету достаётся вся политика (state, pending, prompt, lazy, summary);
// доставка в сессию (deliverUserText/Telegram/eventlog) — в пакете main.
package inbox

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	ModeOff   = "off"
	ModeLazy  = "lazy"
	ModeForce = "force"
	ModeQueue = "queue"

	// PollInterval — период опроса watcher'а (main's loop).
	PollInterval = 10 * time.Second

	cooldown  = 60 * time.Second
	lazyDedup = 15 * time.Minute
)

// DebugLog — шов для debug-лога main (пакет не импортирует main).
var DebugLog = func(format string, args ...any) {}

// ValidMode — режим из известного набора.
func ValidMode(mode string) bool {
	switch mode {
	case ModeOff, ModeLazy, ModeForce, ModeQueue:
		return true
	}
	return false
}

// EffectiveMode: пусто = lazy (обратная совместимость);
// неизвестное значение считаем lazy, чтобы не отключать сводку случайно.
func EffectiveMode(info *tconfig.SessionInfo) string {
	if info == nil {
		return ModeOff
	}
	mode := strings.ToLower(strings.TrimSpace(info.InboxMode))
	if mode == "" {
		return ModeLazy
	}
	if ValidMode(mode) {
		return mode
	}
	return ModeLazy
}

// --- состояние watcher'а ---

type WatchState struct {
	Projects map[string]*ProjectState `json:"projects"`
}

type ProjectState struct {
	Mode       string          `json:"mode,omitempty"`
	Seen       map[string]bool `json:"seen,omitempty"`
	LastNotice int64           `json:"last_notice,omitempty"`
}

// StatePath — файл состояния watcher'а (Р3.2: GODPACK_HOME-осознанный).
func StatePath() string {
	return paths.File(".godpack-inbox-state.json")
}

// LegacyStatePath — состояние watcher'а до переименования (read-only
// fallback).
func LegacyStatePath() string {
	return paths.LegacyFile(".tgtmux-inbox-state.json")
}

func LoadWatchState() (*WatchState, bool) {
	state := &WatchState{Projects: map[string]*ProjectState{}}
	data, err := os.ReadFile(StatePath())
	if err != nil {
		if old, lerr := os.ReadFile(LegacyStatePath()); lerr == nil {
			data, err = old, nil
			DebugLog("inbox state: using legacy %s", LegacyStatePath())
		}
	}
	if err != nil {
		return state, false
	}
	if err := json.Unmarshal(data, state); err != nil {
		DebugLog("inbox state: parse %v", err)
		return &WatchState{Projects: map[string]*ProjectState{}}, false
	}
	if state.Projects == nil {
		state.Projects = map[string]*ProjectState{}
	}
	return state, true
}

func SaveWatchState(state *WatchState) error {
	if state == nil {
		return nil
	}
	data, err := json.MarshalIndent(state, "", " ")
	if err != nil {
		return err
	}
	path := StatePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// --- сообщения ---

type PendingFile struct {
	Name  string
	From  string
	Title string
	Date  string
	Kind  string
}

// PendingRequests — незавершённые kind=request (legacy без kind тоже
// считаем request). invalid/legacy-битые файлы не будим: сводка их покажет.
func PendingRequests(dir string) []PendingFile {
	return PendingMessages(dir, false)
}

// PendingMessages — незавершённые сообщения. allKinds=false — только
// kind=request (legacy без kind тоже request); allKinds=true — любой kind
// (force-режим будит на любой новый файл).
func PendingMessages(dir string, allKinds bool) []PendingFile {
	entries, err := os.ReadDir(filepath.Join(dir, "inbox"))
	if err != nil {
		return nil
	}
	out := make([]PendingFile, 0)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		// Аудит beta r2 (CWE-59): inbox проекта — container-writable;
		// host читает файлы в своём namespace — symlink-вход пропускаем.
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(dir, "inbox", e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		fm, perr := ParseFrontmatter(string(data))
		if perr != nil {
			continue
		}
		if terminalStatuses[fm.Status] {
			continue
		}
		kind := fm.Kind
		if kind == "" {
			kind = KindRequest // legacy
		}
		if !allKinds && kind != KindRequest {
			continue
		}
		out = append(out, PendingFile{
			Name:  e.Name(),
			From:  fm.From,
			Title: MessageTitle(string(data), e.Name()),
			Date:  fm.Date,
			Kind:  kind,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// MessageTitle — первый заголовок «# …» или имя файла без .md.
func MessageTitle(content, fallback string) string {
	for _, line := range strings.Split(content, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "# ") {
			if title := strings.TrimSpace(strings.TrimPrefix(s, "# ")); title != "" {
				return title
			}
		}
	}
	return strings.TrimSuffix(fallback, ".md")
}

// FileNames — имена .md-файлов в inbox/ (nil, если каталог не прочитан).
func FileNames(dir string) map[string]bool {
	entries, err := os.ReadDir(filepath.Join(dir, "inbox"))
	if err != nil {
		return nil // каталог не прочитан — не чистим seen по пустоте
	}
	out := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			out[e.Name()] = true
		}
	}
	return out
}

// --- poll ---

type Notice struct {
	Session string
	Mode    string
	Files   []PendingFile
	Running bool
}

// Poll сканирует проекты и возвращает пачки, которые нужно доставить.
// См.: baseline на переходе режима, cooldown, только request.
// sessionRunning — проверка «сессия запущена» (в main — tmux), инъектится.
func Poll(cfg *tconfig.Config, state *WatchState, now time.Time, sessionRunning func(session string) bool) ([]Notice, bool) {
	if cfg == nil || state == nil {
		return nil, false
	}
	if state.Projects == nil {
		state.Projects = map[string]*ProjectState{}
	}
	var notices []Notice
	changed := false

	for name, info := range cfg.Sessions {
		if info == nil {
			continue
		}
		mode := EffectiveMode(info)
		ps := state.Projects[name]
		if ps == nil {
			ps = &ProjectState{Seen: map[string]bool{}}
			state.Projects[name] = ps
			changed = true
		}
		if ps.Seen == nil {
			ps.Seen = map[string]bool{}
		}

		if mode != ModeForce && mode != ModeQueue {
			if ps.Mode != mode {
				ps.Mode = mode
				changed = true
			}
			continue
		}

		// чистим seen от архивных/удалённых файлов
		if currentFiles := FileNames(info.Path); currentFiles != nil {
			for file := range ps.Seen {
				if !currentFiles[file] {
					delete(ps.Seen, file)
					changed = true
				}
			}
		}

		pending := PendingMessages(info.Path, mode == ModeForce)

		// Первое включение force/queue (или переход из другого режима):
		// существующие письма помечаем seen без уведомлений — без бури.
		if ps.Mode != mode {
			for _, p := range pending {
				ps.Seen[p.Name] = true
			}
			ps.Mode = mode
			changed = true
			continue
		}

		fresh := make([]PendingFile, 0, len(pending))
		for _, p := range pending {
			if !ps.Seen[p.Name] {
				fresh = append(fresh, p)
			}
		}
		if len(fresh) == 0 {
			continue
		}
		if ps.LastNotice > 0 && now.Sub(time.Unix(ps.LastNotice, 0)) < cooldown {
			continue // остаются unseen — уйдут следующим окном после cooldown
		}

		running := sessionRunning(name)
		if mode == ModeQueue && !running {
			// queue + остановленная сессия: не стартовать; сводка покажет
			// письмо при следующем старте.
			for _, p := range fresh {
				ps.Seen[p.Name] = true
			}
			changed = true
			continue
		}
		notices = append(notices, Notice{
			Session: name,
			Mode:    mode,
			Files:   fresh,
			Running: running,
		})
	}
	return notices, changed
}

// Prompt — текст доставки новых входящих в сессию.
func Prompt(project, mode string, files []PendingFile) string {
	const maxListed = 10
	var b strings.Builder
	fmt.Fprintf(&b, "📬 inbox (%s): %d новых входящих.\n", project, len(files))
	for i, f := range files {
		if i >= maxListed {
			fmt.Fprintf(&b, "- …и ещё %d (см. inbox/)\n", len(files)-maxListed)
			break
		}
		from := f.From
		if from == "" {
			from = "неизвестно"
		}
		kind := f.Kind
		if kind == "" {
			kind = KindRequest
		}
		fmt.Fprintf(&b, "- %s [%s] — «%s» (%s)\n", from, kind, f.Title, f.Name)
	}
	if mode == ModeForce {
		b.WriteString("Режим force: разбери сразу после текущего хода, текущий ход не прерывай. request — действие; receipt/info — прими к сведению и закрой по протоколу.\n")
	} else {
		b.WriteString("Режим queue: если текущая задача срочнее — поставь это в очередь и подтверди; иначе разбери сразу после текущего хода.\n")
	}
	b.WriteString("Правила: skill interproj (статус, квитанция, архив).")
	return b.String()
}

// --- lazy — подсказка в контекст, без пробуждения ---

// LazyLine — строка сводки для режима lazy ("" для остальных режимов).
func LazyLine(info *tconfig.SessionInfo) string {
	if info == nil || EffectiveMode(info) != ModeLazy {
		return ""
	}
	return SummaryLine(info.Path)
}

// LazyMarkerPath — короткий стабильный путь: ключи реестра бывают
// длинными путями с «/», поэтому хэшируем имя сессии.
func LazyMarkerPath(session string) string {
	sum := sha256.Sum256([]byte(session))
	return filepath.Join(os.TempDir(), fmt.Sprintf("godpack-inbox-lazy-%x", sum[:8]))
}

// LazyShouldInject гасит дубль SessionStart → первый prompt и повторную
// вставку того же текста в течение 15 минут.
func LazyShouldInject(session, line string) bool {
	if session == "" || line == "" {
		return false
	}
	path := LazyMarkerPath(session)
	if data, err := os.ReadFile(path); err == nil && string(data) == line {
		if fi, err := os.Stat(path); err == nil && time.Since(fi.ModTime()) < lazyDedup {
			return false
		}
	}
	_ = os.WriteFile(path, []byte(line), 0600)
	return true
}

// --- SessionStart-сводка (фикс обратной связи) ---
//
// «Проверяй inbox при старте» в CLAUDE.md — соглашение без механизма: сессия
// читает CLAUDE.md один раз, а правило без триггера не исполняет. Механизм —
// SessionStart-хук: его stdout добавляется в контекст сессии, поэтому одна
// строка о необработанных входящих гарантированно доходит до агента при
// каждом старте (пока без нотификаций в топик — это полный почтальон фазы 2).

// SummaryLine — одна строка о состоянии inbox/ проекта или "" (тишина,
// если папки нет или входящих нет). Необработанные = статус не терминальный
// или фронтматтер не парсится (битый файл точно требует внимания).
func SummaryLine(dir string) string {
	entries, err := os.ReadDir(filepath.Join(dir, "inbox"))
	if err != nil {
		return "" // нет inbox/ — молча
	}
	total, open := 0, 0
	oldest := ""
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue // archive/ и прочее
		}
		total++
		name := e.Name()
		date := ""
		if fn, err := ParseFilename(name); err == nil {
			date = fn.Date
		}
		head, err := ReadHead(filepath.Join(dir, "inbox", name), 8192)
		if err != nil {
			open++ // нечитаемый файл в inbox — внимание
			continue
		}
		fm, perr := ParseFrontmatter(string(head))
		switch {
		case perr != nil:
			open++ // нечитаемый/битый — внимание
		case fm.Kind == KindInfo || fm.Kind == KindReceipt:
			// info/receipt не требуют действий: в total видны,
			// но «необработанных» не увеличивают
		case !terminalStatuses[fm.Status]:
			open++
		}
		if fm.Date != "" && (date == "" || fm.Date < date) {
			date = fm.Date
		}
		if date != "" && (oldest == "" || date < oldest) {
			oldest = date
		}
	}
	if total == 0 {
		return ""
	}
	line := fmt.Sprintf("📬 inbox: %d входящих", total)
	if open > 0 {
		line += fmt.Sprintf(" (%d необработанных", open)
		if oldest != "" {
			line += ", старейший " + oldest
		}
		line += ")"
	}
	line += ". Формат и правила разбора: ~/.claude/skills/interproj/SKILL.md ."
	return line
}
