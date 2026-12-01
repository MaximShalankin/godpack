// runs.go — хранилище прогонов сценариев: каталог
// ~/.godpack-runs/<recipe>/<run-id>/ с meta.json и progress.jsonl.
//
// Прогресс — append-only JSONL; пишут агент (CLI-маркеры) и позже watchdog
// (Ф2). Записи маленькие, писателей мало, поэтому v1 обходимся O_APPEND
// без writer-лока (как eventlog до ротации); при конкуренции — взять
// writer-lock из eventlog. gpujob-принцип: статус живёт снаружи обёртки,
// файл пишется и без listener'а.
package recipes

import (
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// crandRead — криптослучайные байты для run-id (тонкая обёртка для тестов).
var crandRead = crand.Read

// Статусы прогона.
const (
	RunStatusRunning = "running"
	RunStatusDone    = "done"
	RunStatusFailed  = "failed"
)

// Состояния прогона: status остаётся running, state —
// дополнительная семантика для UI/watchdog. awaiting-owner — human-гейт
// ждёт владельца; прогон паркуется до ParkedUntil.
const (
	RunStateAwaitingOwner = "awaiting-owner"
)

// DefaultParkWindow — сколько прогон живёт без tmux-сессии, пока ждёт
// владельца. Не «навсегда»: по сроку watchdog снимает парковку
// (auto-unpark), дальше действует обычный grace осиротевшего прогона.
const DefaultParkWindow = 24 * time.Hour

// Типы записей progress.jsonl.
const (
	ProgressStage    = "stage"    // event: start|done|skip
	ProgressArtifact = "artifact" // path
	ProgressProblem  = "problem"  // text, severity
	ProgressAttempt  = "attempt"  // n, reason (Ф2)
	ProgressStatus   = "status"   // status: running|done|failed
	ProgressParked   = "parked"   // status: parked|unparked|expired; until
)

// Meta — карточка прогона (meta.json).
type Meta struct {
	RunID   string `json:"run_id"`
	Recipe  string `json:"recipe"`
	Project string `json:"project"`
	SID     string `json:"sid,omitempty"`
	// StartedBy — кто инициировал прогон: "session:<имя>",
	// "pane:<%id>" или "pid:<n>". Владелец прогона — SID (сессия-воркер);
	// StartedBy нужен для аудита и объяснения отказа мутаций.
	StartedBy  string     `json:"started_by,omitempty"`
	Backend    string     `json:"backend,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Status     string     `json:"status"`
	TopicID    int64      `json:"topic_id,omitempty"` // run.notify=own: выделенный топик прогона (пины адресуются в него)
	// State — уточнение running: awaiting-owner — human-гейт
	// ждёт владельца. Пусто — обычный running.
	State string `json:"state,omitempty"`
	// ParkedUntil — до какого времени прогон защищён от watchdog'а
	// осиротевших. nil — не припаркован.
	ParkedUntil *time.Time `json:"parked_until,omitempty"`
}

// Progress — одна запись progress.jsonl. Заполненные поля зависят от Type.
type Progress struct {
	TS       time.Time  `json:"ts"`
	Type     string     `json:"type"`
	Stage    string     `json:"stage,omitempty"`
	Event    string     `json:"event,omitempty"` // stage: start|done|skip
	Note     string     `json:"note,omitempty"`
	Path     string     `json:"path,omitempty"`     // artifact
	Text     string     `json:"text,omitempty"`     // problem
	Severity string     `json:"severity,omitempty"` // problem: info|warn|error
	Status   string     `json:"status,omitempty"`   // status
	N        int        `json:"n,omitempty"`        // attempt (Ф2)
	Reason   string     `json:"reason,omitempty"`   // attempt (Ф2)
	Until    *time.Time `json:"until,omitempty"`    // parked: до какого времени
}

// RunsRoot — корень хранилища прогонов: ~/.godpack-runs ($GODPACK_HOME).
func RunsRoot() string {
	return paths.File(".godpack-runs")
}

// RunDir — каталог одного прогона.
func RunDir(recipe, runID string) string {
	return filepath.Join(RunsRoot(), recipe, runID)
}

// NewRunID — ts + 3 случайных байта: сортируемо и читаемо.
func NewRunID(now time.Time) string {
	b := make([]byte, 3)
	if _, err := crandRead(b); err != nil {
		for i := range b {
			b[i] = byte(now.UnixNano() >> (i * 8))
		}
	}
	return fmt.Sprintf("%s-%x", now.Format("20060102-150405"), b)
}

// Start регистрирует прогон: каталог + meta.json + первая запись статуса.
func Start(r Recipe, project, sid, backend string, now time.Time) (Meta, error) {
	m := Meta{
		RunID:     NewRunID(now),
		Recipe:    r.Name,
		Project:   project,
		SID:       sid,
		Backend:   backend,
		StartedAt: now.UTC(),
		Status:    RunStatusRunning,
	}
	dir := RunDir(m.Recipe, m.RunID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return m, err
	}
	if err := writeMeta(m); err != nil {
		return m, err
	}
	if err := AppendProgress(m.Recipe, m.RunID, Progress{
		Type: ProgressStatus, Status: RunStatusRunning,
	}, now); err != nil {
		return m, err
	}
	return m, nil
}

func writeMeta(m Meta) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(RunDir(m.Recipe, m.RunID), "meta.json.tmp")
	final := filepath.Join(RunDir(m.Recipe, m.RunID), "meta.json")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// SetRunTopic — адресация прогона собственным топиком (run.notify=own):
// пишется один раз при старте; пины прогона несут topic_id и не зависят
// от топика сессии.
func SetRunTopic(recipe, runID string, topicID int64) error {
	m, err := LoadMeta(recipe, runID)
	if err != nil {
		return err
	}
	if m.TopicID != 0 {
		return nil
	}
	m.TopicID = topicID
	return writeMeta(m)
}

// SetStartedBy фиксирует инициатора прогона. Пустое
// значение — no-op: старые прогоны остаются без поля.
func SetStartedBy(recipe, runID, by string) error {
	if by == "" {
		return nil
	}
	m, err := LoadMeta(recipe, runID)
	if err != nil {
		return err
	}
	if m.StartedBy != "" {
		return nil
	}
	m.StartedBy = by
	return writeMeta(m)
}

// LoadMeta читает meta.json.
func LoadMeta(recipe, runID string) (Meta, error) {
	var m Meta
	data, err := os.ReadFile(filepath.Join(RunDir(recipe, runID), "meta.json"))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("recipes: meta %s/%s: %v", recipe, runID, err)
	}
	return m, nil
}

// AppendProgress дописывает запись (TS заполняется при нуле) — O_APPEND,
// без лока (см. шапку файла).
func AppendProgress(recipe, runID string, p Progress, now time.Time) error {
	if p.TS.IsZero() {
		p.TS = now.UTC()
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	dir := RunDir(recipe, runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "progress.jsonl"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ReadProgress читает прогресс прогона целиком (файлы маленькие).
func ReadProgress(recipe, runID string) ([]Progress, error) {
	data, err := os.ReadFile(filepath.Join(RunDir(recipe, runID), "progress.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Progress
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var p Progress
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			continue // битая строка не роняет чтение
		}
		out = append(out, p)
	}
	return out, nil
}

// SetStatus закрывает прогон (done|failed): meta + запись статуса.
func SetStatus(recipe, runID, status string, now time.Time) (Meta, error) {
	m, err := LoadMeta(recipe, runID)
	if err != nil {
		return m, err
	}
	if m.Status != RunStatusRunning {
		return m, fmt.Errorf("recipes: прогон %s уже %s", runID, m.Status)
	}
	if status != RunStatusDone && status != RunStatusFailed {
		return m, fmt.Errorf("recipes: статус %q (done|failed)", status)
	}
	m.Status = status
	t := now.UTC()
	m.FinishedAt = &t
	// Парковка живёт только у running: закрытый прогон не «ждёт владельца».
	m.State = ""
	m.ParkedUntil = nil
	if err := writeMeta(m); err != nil {
		return m, err
	}
	err = AppendProgress(recipe, runID, Progress{
		Type: ProgressStatus, Status: status,
	}, now)
	return m, err
}

// Park помечает running-прогон как awaiting-owner до until.
// Повторный Park перезаписывает срок (snooze); closed-прогон — ошибка.
func Park(recipe, runID string, until, now time.Time) (Meta, error) {
	m, err := LoadMeta(recipe, runID)
	if err != nil {
		return m, err
	}
	if m.Status != RunStatusRunning {
		return m, fmt.Errorf("recipes: прогон %s уже %s — парковка невозможна", runID, m.Status)
	}
	u := until.UTC()
	m.State = RunStateAwaitingOwner
	m.ParkedUntil = &u
	if err := writeMeta(m); err != nil {
		return m, err
	}
	err = AppendProgress(recipe, runID, Progress{
		Type: ProgressParked, Status: "parked", Until: &u,
	}, now)
	return m, err
}

// Unpark снимает парковку (решение владельца, resume, истечение срока).
// Идемпотентно: непаркованный прогон не ошибка.
func Unpark(recipe, runID, reason string, now time.Time) (Meta, error) {
	m, err := LoadMeta(recipe, runID)
	if err != nil {
		return m, err
	}
	if m.State == "" && m.ParkedUntil == nil {
		return m, nil
	}
	m.State = ""
	m.ParkedUntil = nil
	if err := writeMeta(m); err != nil {
		return m, err
	}
	err = AppendProgress(recipe, runID, Progress{
		Type: ProgressParked, Status: "unparked", Reason: reason,
	}, now)
	return m, err
}

// IsParked — действует ли парковка на момент now.
func IsParked(m Meta, now time.Time) bool {
	return m.ParkedUntil != nil && now.Before(*m.ParkedUntil)
}

// ListRuns — меты прогонов; recipe="" — по всем рецептам, новые сверху.
func ListRuns(recipe string) ([]Meta, error) {
	root := RunsRoot()
	recipes := []string{recipe}
	if recipe == "" {
		entries, err := os.ReadDir(root)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, err
		}
		recipes = nil
		for _, e := range entries {
			if e.IsDir() {
				recipes = append(recipes, e.Name())
			}
		}
	}
	var out []Meta
	for _, rc := range recipes {
		runs, err := os.ReadDir(filepath.Join(root, rc))
		if err != nil {
			continue
		}
		for _, e := range runs {
			if !e.IsDir() {
				continue
			}
			m, err := LoadMeta(rc, e.Name())
			if err != nil {
				continue // каталог без валидной meta — не наш
			}
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out, nil
}

// LastRunning — последний незакрытый прогон рецепта (для @last и
// if_running). ok=false — живых прогонов нет.
// ErrRunRunning — прогон ещё жив, удалять нельзя.
var ErrRunRunning = errors.New("прогон выполняется — сначала останови или дождись завершения")

// DeleteRun — удаляет каталог завершённого прогона (meta, progress,
// артефакты;). Живой running — ErrRunRunning; припаркованный
// (running + ParkedUntil) разрешён: он уже не пишет. Не найден —
// os.ErrNotExist.
func DeleteRun(runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" || strings.Contains(runID, "/") || strings.Contains(runID, "..") {
		return os.ErrNotExist
	}
	runs, err := ListRuns("")
	if err != nil {
		return err
	}
	for _, m := range runs {
		if m.RunID != runID {
			continue
		}
		if m.Status == RunStatusRunning && m.ParkedUntil == nil {
			return ErrRunRunning
		}
		return os.RemoveAll(RunDir(m.Recipe, runID))
	}
	return os.ErrNotExist
}

func LastRunning(recipe string) (Meta, bool) {
	runs, err := ListRuns(recipe)
	if err != nil {
		return Meta{}, false
	}
	for _, m := range runs {
		if m.Status == RunStatusRunning {
			return m, true
		}
	}
	return Meta{}, false
}

// CloseStaleRunning закрывает прогоны, идущие дольше olderThan (агент мог
// быть убит вместе с tmux-сессией — зависший running не должен навсегда
// блокировать рецепт через if_running). Возвращает число закрытых.
func CloseStaleRunning(recipe string, olderThan time.Duration, now time.Time) int {
	runs, err := ListRuns(recipe)
	if err != nil {
		return 0
	}
	n := 0
	for _, m := range runs {
		if m.Status != RunStatusRunning || now.Sub(m.StartedAt) <= olderThan {
			continue
		}
		// Парковка сильнее «зависшего» срока: владелец ещё может ответить
		//. Срок парковки проверяет watchdog, не stale-GC.
		if IsParked(m, now) {
			continue
		}
		if _, err := SetStatus(m.Recipe, m.RunID, RunStatusFailed, now); err != nil {
			continue
		}
		_ = AppendProgress(m.Recipe, m.RunID, Progress{
			Type: ProgressStatus, Status: RunStatusFailed, Reason: "stale",
		}, now)
		n++
	}
	return n
}
