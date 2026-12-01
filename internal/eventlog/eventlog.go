// Package eventlog — append-only журнал событий сессий.
//
// Один JSONL-файл на сессию. seq монотонный в пределах сессии и выделяется
// под writer-локом: писателей несколько (хуки — отдельные процессы,
// listener, web API), читателей — web UI. Lock — O_EXCL-файл с
// owner-метаданными и stale-takeover, а не flock: flock
// не работает через bind-mount Docker Desktop. Порядок отображения задаётся
// ts; seq — только курсор для polling'а.
//
// Контракт:
// - Append никогда не переиспользует seq (пропуск seq при сбое допустим);
// - файл ротируется по размеру (<sid>.jsonl -> <sid>.jsonl.1), читатели
// склеивают хвост текущего и предыдущего файла;
// - битые строки при чтении пропускаются (Skipped), а не роняют рендер;
// - тяжёлый текст и строки Meta обрезаются head+tail.
package eventlog

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	// DefaultMaxFileBytes — порог ротации текущего JSONL.
	DefaultMaxFileBytes int64 = 20 << 20 // 20 MiB
	// DefaultMaxTextBytes — предел текста одного события.
	DefaultMaxTextBytes = 64 << 10 // 64 KiB
	// DefaultMaxMetaStringBytes — предел строкового значения в Meta
	// (сюда попадают выводы tool'ов).
	DefaultMaxMetaStringBytes = 8 << 10 // 8 KiB
	// DefaultTailBytes — сколько байт с конца файла читает tail-ридер.
	DefaultTailBytes int64 = 2 << 20 // 2 MiB
	// minTailBytes — нижняя граница tail-окна: одного события (64 KiB text
	// + 8 KiB meta) должно хватать, чтобы прочитать хотя бы одну строку.
	minTailBytes int64 = 128 << 10
	// DefaultRetention — срок хранения журнала неактивной сессии.
	DefaultRetention = 30 * 24 * time.Hour
	// DefaultLimit — сколько событий отдаёт ReadTail/ReadAfter по умолчанию.
	DefaultLimit = 200
	// MaxLimit — верхняя граница limit в API.
	MaxLimit = 1000
	// SchemaVersion — текущая версия схемы события. Append
	// проставляет её в событие без явной версии; читатели обязаны
	// пропускать неизвестные поля, версии растут только аддитивно.
	SchemaVersion = 1
)

// Source — откуда пришло событие.
type Source string

const (
	SourceHook     Source = "hook"
	SourceTelegram Source = "telegram"
	SourceUI       Source = "ui"
	SourceTmux     Source = "tmux"
	SourceBackfill Source = "backfill"
	SourceSystem   Source = "system"
)

// Type — тип события в таймлайне.
type Type string

const (
	TypeUserMessage      Type = "user_message"
	TypeAssistantMessage Type = "assistant_message"
	TypeAssistantNote    Type = "assistant_note"
	TypeToolStarted      Type = "tool_started"
	TypeToolFinished     Type = "tool_finished"
	TypeQuestion         Type = "question"
	TypeAnswer           Type = "answer"
	TypeSystem           Type = "system"
	// TypeAttachment — вложение в чате: файл сохранён каналом
	// (telegram/web) либо отправлен агентом (telegram_out); meta несёт
	// path (относительно проекта), name, kind, size, source.
	TypeAttachment Type = "attachment"
	// TypeTelegramSent — исходящее сообщение доставлено в Telegram (аудит
	// доставки): Bot API подтвердил создание и вернул message_id. Meta:
	// chat_id, thread_id, message_id, chars. Нужен, чтобы «сообщение не
	// пришло» проверялось по постоянным логам, а не по /tmp.
	TypeTelegramSent Type = "telegram_sent"
	// TypeContainerStats — периодический снимок потребления ресурсов
	// контейнера сессии (фаза 0): воркер listener'а сэмплирует
	// docker stats. Meta: container, mem_bytes, mem_limit_bytes, cpu_pct,
	// pids; финальная запись при остановке контейнера несёт final: true,
	// peak_mem_bytes, peak_cpu_pct. В таймлайне web UI не рендерится.
	TypeContainerStats Type = "container_stats"
)

// Role — роль автора для сообщений.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleSystem    Role = "system"
)

// Event — одна запись журнала.
type Event struct {
	// V — версия схемы; 0 в файле = legacy-запись до
	// версионирования, валидна. Пишется Append'ом автоматически.
	V       int            `json:"v,omitempty"`
	Seq     int64          `json:"seq"`
	TS      time.Time      `json:"ts"`
	Session string         `json:"session"`
	Source  Source         `json:"source"`
	Type    Type           `json:"type"`
	Role    Role           `json:"role,omitempty"`
	Text    string         `json:"text,omitempty"`
	FP      string         `json:"fp,omitempty"`
	Meta    map[string]any `json:"meta,omitempty"`
}

// ReadResult — результат чтения. Gap=true означает, что клиент пропустил
// больше событий, чем помещается в tail-окно (нужен полный refetch).
type ReadResult struct {
	Events  []Event `json:"events"`
	Skipped int     `json:"skipped,omitempty"`
	Gap     bool    `json:"gap,omitempty"`
	More    bool    `json:"more,omitempty"`
	LastSeq int64   `json:"last_seq"`
}

// Log — журнал в каталоге Dir. Нулевые поля получают дефолты в New;
// отрицательные значения отключают соответствующую функцию (для тестов).
type Log struct {
	Dir                string
	MaxFileBytes       int64
	MaxTextBytes       int
	MaxMetaStringBytes int
	TailBytes          int64
	Retention          time.Duration
	Now                func() time.Time
}

// New создаёт журнал с дефолтными лимитами.
func New(dir string) *Log {
	return &Log{
		Dir:                dir,
		MaxFileBytes:       DefaultMaxFileBytes,
		MaxTextBytes:       DefaultMaxTextBytes,
		MaxMetaStringBytes: DefaultMaxMetaStringBytes,
		TailBytes:          DefaultTailBytes,
		Retention:          DefaultRetention,
		Now:                time.Now,
	}
}

// Default открывает журнал в ~/.godpack-logs/events (или
// $GODPACK_HOME/.godpack-logs/events Р3.2).
func Default() (*Log, error) {
	return New(paths.LogsJoin("events")), nil
}

// SID — безопасное для имени файла представление ключа сессии (base64url
// без padding; в ключах бывают '/', пробелы и кириллица). Очень длинные
// ключи хешируются, чтобы не упереться в лимит имени файла (255 байт).
func SID(session string) string {
	enc := base64.RawURLEncoding.EncodeToString([]byte(session))
	if len(enc) <= 180 {
		return enc
	}
	sum := sha256.Sum256([]byte(session))
	return "h" + base64.RawURLEncoding.EncodeToString(sum[:16])
}

func (l *Log) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Log) maxFileBytes() int64 {
	if l.MaxFileBytes == 0 {
		return DefaultMaxFileBytes
	}
	return l.MaxFileBytes
}

func (l *Log) maxTextBytes() int {
	if l.MaxTextBytes == 0 {
		return DefaultMaxTextBytes
	}
	return l.MaxTextBytes
}

func (l *Log) maxMetaStringBytes() int {
	if l.MaxMetaStringBytes == 0 {
		return DefaultMaxMetaStringBytes
	}
	return l.MaxMetaStringBytes
}

func (l *Log) tailBytes() int64 {
	v := l.TailBytes
	if v == 0 {
		v = DefaultTailBytes
	}
	if v > 0 && v < minTailBytes {
		v = minTailBytes
	}
	return v
}

func (l *Log) retention() time.Duration {
	if l.Retention == 0 {
		return DefaultRetention
	}
	return l.Retention
}

// SessionDirResolver — shim из main: per-session каталог
// events. Для container-сессии это её gp-home logs (тот же абсолютный путь
// монтируется в контейнер, поэтому host-listener и хуки пишут один файл
// при per-session изоляции). "" — l.Dir (глобальный каталог). В тестах —
// nil; New(dir) с явным Dir не затрагивается.
var SessionDirResolver func(session string) string

// dirFor — каталог журнала для конкретной сессии.
func (l *Log) dirFor(session string) string {
	if SessionDirResolver != nil {
		if d := SessionDirResolver(session); d != "" {
			return d
		}
	}
	return l.Dir
}

func (l *Log) sessionPath(session string) string {
	return filepath.Join(l.dirFor(session), SID(session)+".jsonl")
}

// SessionPath — путь текущего JSONL сессии (для stat/кэшей читателей).
func (l *Log) SessionPath(session string) string {
	return l.sessionPath(session)
}

// LastSeq — последний выданный seq из sidecar. ok=false, если sidecar ещё
// нет/битый. Для unread-курсоров читателей; не требует чтения JSONL.
func (l *Log) LastSeq(session string) (int64, bool) {
	data, err := os.ReadFile(l.seqPath(session))
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func (l *Log) lockPath(session string) string {
	return filepath.Join(l.dirFor(session), SID(session)+".lock")
}

func (l *Log) seqPath(session string) string {
	return filepath.Join(l.dirFor(session), SID(session)+".seq")
}

// Append дописывает событие. Возвращает событие с назначенными Seq/TS.
func (l *Log) Append(session string, ev Event) (Event, error) {
	session = strings.TrimSpace(session)
	if session == "" {
		return ev, errors.New("eventlog: empty session")
	}
	if ev.Type == "" {
		return ev, errors.New("eventlog: empty event type")
	}
	if l.Dir == "" {
		return ev, errors.New("eventlog: empty dir")
	}

	ev.Session = session
	if ev.Source == "" {
		ev.Source = SourceSystem
	}
	if ev.V == 0 {
		ev.V = SchemaVersion
	}
	if ev.TS.IsZero() {
		ev.TS = l.now()
	}
	if max := l.maxTextBytes(); max > 0 {
		ev.Text = TruncateText(ev.Text, max)
	}
	if max := l.maxMetaStringBytes(); max > 0 {
		ev.Meta = truncateMeta(ev.Meta, max)
	}

	err := l.withLock(session, true, func() error {
		if err := l.rotateIfNeeded(session); err != nil {
			return err
		}
		ev.Seq = l.nextSeq(session)
		// seq пишем ДО append: при сбое между ними останется дырка в seq,
		// но seq никогда не будет переиспользован.
		if err := l.writeSeq(session, ev.Seq); err != nil {
			return err
		}
		data, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		data = append(data, '\n')

		// Аудит beta r2 (CWE-59): event log живёт в container-writable
		// gp-home — если цель заменена симлинком, append писал бы в
		// произвольный host-файл (порча конфигов/скриптов хоста).
		if fi, lerr := os.Lstat(l.sessionPath(session)); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("eventlog: %s — symlink отклонён (CWE-59)", l.sessionPath(session))
		}
		f, err := os.OpenFile(l.sessionPath(session), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	})
	return ev, err
}

// ReadTail возвращает последние limit событий (seq по возрастанию).
func (l *Log) ReadTail(session string, limit int) (ReadResult, error) {
	var res ReadResult
	session = strings.TrimSpace(session)
	if session == "" {
		return res, errors.New("eventlog: empty session")
	}
	limit = normLimit(limit)

	err := l.withLock(session, false, func() error {
		cur, skipped, err := readEventsTail(l.sessionPath(session), l.tailBytes())
		if err != nil {
			return err
		}
		res.Skipped += skipped
		events := cur

		if len(events) < limit {
			prev, sk, err := readEventsTail(l.sessionPath(session)+".1", l.tailBytes())
			if err != nil {
				return err
			}
			res.Skipped += sk
			if len(prev) > 0 {
				need := limit - len(events)
				if len(prev) > need {
					prev = prev[len(prev)-need:]
				}
				events = append(prev, events...)
			}
		}
		if len(events) > limit {
			events = events[len(events)-limit:]
		}
		res.Events = events
		if len(events) > 0 {
			res.LastSeq = events[len(events)-1].Seq
		}
		return nil
	})
	return res, err
}

// ReadAfter возвращает события с seq > afterSeq (не более limit).
// afterSeq <= 0 эквивалентен ReadTail.
func (l *Log) ReadAfter(session string, afterSeq int64, limit int) (ReadResult, error) {
	if afterSeq <= 0 {
		return l.ReadTail(session, limit)
	}
	var res ReadResult
	session = strings.TrimSpace(session)
	if session == "" {
		return res, errors.New("eventlog: empty session")
	}
	limit = normLimit(limit)

	err := l.withLock(session, false, func() error {
		cur, skipped, err := readEventsTail(l.sessionPath(session), l.tailBytes())
		if err != nil {
			return err
		}
		res.Skipped += skipped

		var prev []Event
		// Предыдущий файл нужен, если текущий пуст или tail текущего
		// начинается уже после afterSeq+1.
		if len(cur) == 0 || cur[0].Seq > afterSeq+1 {
			var sk int
			prev, sk, err = readEventsTail(l.sessionPath(session)+".1", l.tailBytes())
			if err != nil {
				return err
			}
			res.Skipped += sk
		}

		all := make([]Event, 0, len(prev)+len(cur))
		all = append(all, prev...)
		all = append(all, cur...)

		out := make([]Event, 0, limit)
		var earliest int64
		for _, ev := range all {
			if ev.Seq <= afterSeq {
				continue
			}
			if earliest == 0 {
				earliest = ev.Seq
			}
			if len(out) < limit {
				out = append(out, ev)
			}
		}
		// Если первый доступный seq больше afterSeq+1 — между курсором и
		// началом tail-окна есть пропуск.
		if earliest > 0 && earliest > afterSeq+1 {
			res.Gap = true
		}
		// Хвост мог не содержать ни одного полного события (крошечный
		// TailBytes/огромная строка) — сверяемся с последним известным seq.
		if len(out) == 0 {
			if last, ok := l.lastKnownSeq(session); ok && last > afterSeq {
				res.Gap = true
			}
		}
		res.Events = out
		if len(out) > 0 {
			res.LastSeq = out[len(out)-1].Seq
		}
		return nil
	})
	return res, err
}

// ReadBefore возвращает до limit событий с seq < beforeSeq (для подгрузки
// более старой истории). Читает хвост текущего и предыдущего файла.
func (l *Log) ReadBefore(session string, beforeSeq int64, limit int) (ReadResult, error) {
	var res ReadResult
	session = strings.TrimSpace(session)
	if session == "" {
		return res, errors.New("eventlog: empty session")
	}
	if beforeSeq <= 0 {
		return res, nil
	}
	limit = normLimit(limit)
	err := l.withLock(session, false, func() error {
		cur, sk, err := readEventsTail(l.sessionPath(session), l.tailBytes())
		if err != nil {
			return err
		}
		res.Skipped += sk
		prev, sk, err := readEventsTail(l.sessionPath(session)+".1", l.tailBytes())
		if err != nil {
			return err
		}
		res.Skipped += sk
		all := make([]Event, 0, len(prev)+len(cur))
		all = append(all, prev...)
		all = append(all, cur...)
		matched := make([]Event, 0, len(all))
		for _, ev := range all {
			if ev.Seq < beforeSeq {
				matched = append(matched, ev)
			}
		}
		start := 0
		if len(matched) > limit {
			start = len(matched) - limit
			res.More = true
		}
		res.Events = append([]Event(nil), matched[start:]...)
		if len(res.Events) > 0 {
			res.LastSeq = res.Events[len(res.Events)-1].Seq
		}
		return nil
	})
	return res, err
}

// Cleanup удаляет журналы сессий, к которым не было записи дольше Retention.
// Lock-файлы остаются (они крошечные и переиспользуются).
func (l *Log) Cleanup(now time.Time) error {
	retention := l.retention()
	if retention < 0 || l.Dir == "" {
		return nil
	}
	entries, err := os.ReadDir(l.Dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	cutoff := now.Add(-retention)
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		var base string
		switch {
		case strings.HasSuffix(name, ".jsonl"):
			base = name
		case strings.HasSuffix(name, ".jsonl.1"):
			base = strings.TrimSuffix(name, ".1")
		default:
			continue
		}
		if seen[base] {
			continue
		}
		seen[base] = true

		info, statErr := os.Stat(filepath.Join(l.Dir, base))
		if statErr != nil {
			info, statErr = os.Stat(filepath.Join(l.Dir, name))
		}
		if statErr != nil || info.ModTime().After(cutoff) {
			continue
		}
		sid := strings.TrimSuffix(base, ".jsonl")
		// Под exclusive-локом сессии: не удаляем файл, пока в него пишут
		// (хук/listener — отдельные процессы). Lock-файл остаётся.
		lockPath := filepath.Join(l.Dir, sid+".lock")
		err := l.withLockPath(lockPath, true, func() error {
			for _, p := range []string{
				filepath.Join(l.Dir, base),
				filepath.Join(l.Dir, base+".1"),
				filepath.Join(l.Dir, sid+".seq"),
			} {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// TruncateText обрезает строку head+tail, сохраняя валидный UTF-8.
// max <= 0 — без обрезки.
func TruncateText(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	headLen := max / 2
	for headLen > 0 && !utf8.RuneStart(s[headLen]) {
		headLen--
	}
	tailStart := len(s) - max/2
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	if tailStart < headLen {
		tailStart = headLen
	}
	removed := tailStart - headLen
	return s[:headLen] + fmt.Sprintf("\n…[truncated %d bytes]…\n", removed) + s[tailStart:]
}

func normLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > MaxLimit {
		return MaxLimit
	}
	return limit
}

// Writer-лок eventlog. Раньше здесь был flock, но он не
// работает через bind-mount Docker Desktop: контейнер и хост — разные
// lock-домены, flock-секции не пересекаются, и seq гоняется. Вместо flock —
// атомарный O_EXCL lock-файл с owner-метаданными и stale-таймаутом.
// Формат журнала и seq не меняются.
//
// Читатели лок не берут: чтение tolerant к ротации (writer переименовывает
// .jsonl → .jsonl.1, читатель видит либо текущий, либо предыдущий файл).
// Если O_EXCL недоступен (не-EEXIST ошибка) — возвращаем понятную ошибку,
// а не тихо теряем событие.
var (
	writerLockTimeout = 20 * time.Second // сколько ждём освобождения
	// stale обязан быть заметно больше timeout: иначе ожидающий может
	// угнать ЖИВОЙ лок раньше собственного таймаута (
	// review, блокер 1).
	writerLockStale = 2 * time.Minute
	// legacy flock-файл (пустой) — отдельный короткий порог: пустой файл
	// бывает и окном между O_EXCL-create и записью метаданных.
	legacyLockStale = 2 * time.Second
)

// writerLockOwner — метаданные держателя writer-лока.
type writerLockOwner struct {
	PID     int    `json:"pid"`
	Host    string `json:"host,omitempty"`
	Started int64  `json:"started"`
	Token   string `json:"token"`
}

// withLock берёт writer-лок сессии. exclusive=false — чтение без лока.
func (l *Log) withLock(session string, exclusive bool, fn func() error) error {
	return l.withLockPath(l.lockPath(session), exclusive, fn)
}

func (l *Log) withLockPath(lockPath string, exclusive bool, fn func() error) error {
	if l.Dir == "" {
		return errors.New("eventlog: empty dir")
	}
	// Per-session resolver (P2.1) may point at a subdirectory that does not
	// exist yet (e.g. container gp-home/events before the first hook).
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return err
	}
	if !exclusive {
		return fn()
	}
	token := newLockToken()
	owner := writerLockOwner{PID: os.Getpid(), Started: time.Now().UnixNano(), Token: token}
	if host, err := os.Hostname(); err == nil {
		owner.Host = host
	}
	data, err := json.Marshal(owner)
	if err != nil {
		return fmt.Errorf("eventlog: marshal lock owner: %w", err)
	}
	if err := acquireWriterLock(lockPath, data); err != nil {
		return err
	}
	defer releaseWriterLock(lockPath, token)
	return fn()
}

// acquireWriterLock — O_EXCL-цикл с takeover умершего лока через rename
// (rename атомарен: из нескольких ожидающих выигрывает один).
func acquireWriterLock(lockPath string, data []byte) error {
	deadline := time.Now().Add(writerLockTimeout)
	backoff := time.Millisecond
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_, werr := f.Write(data)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				os.Remove(lockPath)
				return fmt.Errorf("eventlog: writer lock write %s: %v", lockPath, errFirst(werr, cerr))
			}
			return nil
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("eventlog: writer lock %s: %w", lockPath, err)
		}
		if lockIsStale(lockPath) {
			stale := fmt.Sprintf("%s.stale-%d-%d", lockPath, os.Getpid(), time.Now().UnixNano())
			if rerr := os.Rename(lockPath, stale); rerr == nil {
				os.Remove(stale)
				continue
			}
			// Проиграли гонку takeover'а — просто повторяем попытку.
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("eventlog: writer lock %s: timeout after %s", lockPath, writerLockTimeout)
		}
		time.Sleep(backoff)
		if backoff < 20*time.Millisecond {
			backoff *= 2
		}
	}
}

// lockIsStale — держатель лока считается умершим, если файл не обновлялся
// writerLockStale (пустой legacy-файл — legacyLockStale, он может быть
// и окном между O_EXCL-create и записью метаданных).
func lockIsStale(lockPath string) bool {
	fi, err := os.Stat(lockPath)
	if err != nil {
		return false // лок уже исчез — следующий круг возьмёт O_EXCL
	}
	age := time.Since(fi.ModTime())
	data, rerr := os.ReadFile(lockPath)
	if rerr != nil {
		return age > writerLockStale
	}
	if len(data) == 0 {
		return age > legacyLockStale
	}
	var owner writerLockOwner
	if json.Unmarshal(data, &owner) != nil || owner.Token == "" {
		return age > writerLockStale
	}
	return age > writerLockStale
}

// releaseWriterLock удаляет лок, только если он всё ещё наш: parse
// успешен и token совпал. Пустой/битый/чужой файл не трогаем — им
// займётся stale-reclaim (review, блокер 2).
func releaseWriterLock(lockPath, token string) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return
	}
	var owner writerLockOwner
	if json.Unmarshal(data, &owner) != nil || owner.Token == "" || owner.Token != token {
		return
	}
	os.Remove(lockPath)
}

// errFirst — первая непустая ошибка (write/close).
func errFirst(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// newLockToken — случайный токен держателя лока.
func newLockToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (l *Log) rotateIfNeeded(session string) error {
	max := l.maxFileBytes()
	if max < 0 {
		return nil
	}
	path := l.sessionPath(session)
	fi, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Size() < max {
		return nil
	}
	if err := os.Remove(path + ".1"); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(path, path+".1")
}

func (l *Log) nextSeq(session string) int64 {
	if data, err := os.ReadFile(l.seqPath(session)); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && n >= 0 {
			return n + 1
		}
	}
	// Восстановление после пропавшего/битого sidecar: последняя валидная
	// строка текущего файла, затем предыдущего.
	if n, ok := lastSeqInFile(l.sessionPath(session), l.tailBytes()); ok {
		return n + 1
	}
	if n, ok := lastSeqInFile(l.sessionPath(session)+".1", l.tailBytes()); ok {
		return n + 1
	}
	return 1
}

func (l *Log) writeSeq(session string, seq int64) error {
	return os.WriteFile(l.seqPath(session), []byte(strconv.FormatInt(seq, 10)), 0600)
}

// lastKnownSeq — последний выданный seq: sidecar, иначе последняя строка
// текущего/предыдущего файла. Вызывается под shared lock.
func (l *Log) lastKnownSeq(session string) (int64, bool) {
	if data, err := os.ReadFile(l.seqPath(session)); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && n >= 0 {
			return n, true
		}
	}
	if n, ok := lastSeqInFile(l.sessionPath(session), l.tailBytes()); ok {
		return n, true
	}
	return lastSeqInFile(l.sessionPath(session)+".1", l.tailBytes())
}

func lastSeqInFile(path string, maxBytes int64) (int64, bool) {
	lines, _, err := readTailLines(path, maxBytes)
	if err != nil {
		return 0, false
	}
	for i := len(lines) - 1; i >= 0; i-- {
		var ev Event
		if json.Unmarshal([]byte(lines[i]), &ev) == nil && ev.Seq > 0 {
			return ev.Seq, true
		}
	}
	return 0, false
}

// readEventsTail читает хвост файла и парсит валидные события.
// Порядок — файловый (seq по возрастанию).
func readEventsTail(path string, maxBytes int64) ([]Event, int, error) {
	lines, _, err := readTailLines(path, maxBytes)
	if err != nil {
		return nil, 0, err
	}
	events := make([]Event, 0, len(lines))
	skipped := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.Seq <= 0 {
			skipped++
			continue
		}
		events = append(events, ev)
	}
	return events, skipped, nil
}

// readTailLines возвращает последние строки файла, начиная не раньше
// maxBytes с конца. maxBytes < 0 — читать файл целиком.
func readTailLines(path string, maxBytes int64) ([]string, bool, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	size := fi.Size()
	var start int64
	truncated := false
	if maxBytes >= 0 && size > maxBytes {
		start = size - maxBytes
		truncated = true
	}
	// Если start попал ровно на начало строки, первую строку выбрасывать
	// нельзя. Проверяем байт перед окном, не меняя offset.
	atLineStart := false
	if start > 0 {
		var prev [1]byte
		if _, err := f.ReadAt(prev[:], start-1); err == nil && prev[0] == '\n' {
			atLineStart = true
		}
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	if start > 0 && !atLineStart {
		// Первая строка обрезана — выбрасываем её.
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		} else {
			data = nil
		}
	}
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return nil, truncated, nil
	}
	return strings.Split(text, "\n"), truncated, nil
}

func truncateMeta(m map[string]any, max int) map[string]any {
	if m == nil || max <= 0 {
		return m
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = truncateMetaValue(v, max)
	}
	return out
}

func truncateMetaValue(v any, max int) any {
	switch x := v.(type) {
	case string:
		return TruncateText(x, max)
	case []string:
		out := make([]string, len(x))
		for i, s := range x {
			out[i] = TruncateText(s, max)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = truncateMetaValue(item, max)
		}
		return out
	case map[string]any:
		return truncateMeta(x, max)
	default:
		return v
	}
}
