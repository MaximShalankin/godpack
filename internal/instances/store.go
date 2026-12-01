package instances

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Store хранит журнал и производное состояние одного или нескольких проектов
// под Root (обычно ~/.godpack-instances).
type Store struct {
	Root string
}

func NewStore(root string) *Store { return &Store{Root: root} }

func safeProject(project string) string {
	s := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\':
			return '_'
		}
		return r
	}, project)
	if s == "" {
		return "_"
	}
	return s
}

func (s *Store) projectDir(project string) string {
	return filepath.Join(s.Root, ".godpack-instances", safeProject(project))
}

// legacyProjectDir — pre-rename control-plane dir (read-only fallback,
// ): existing instances stay visible until `godpack migrate`.
func (s *Store) legacyProjectDir(project string) string {
	return filepath.Join(s.Root, ".tgtmux-instances", safeProject(project))
}

func (s *Store) eventsPath(project string) string {
	return filepath.Join(s.projectDir(project), "events.jsonl")
}

func (s *Store) statePath(project string) string {
	return filepath.Join(s.projectDir(project), "state.json")
}

func (s *Store) lockPath(project string) string {
	return filepath.Join(s.projectDir(project), "events.lock")
}

// Projects returns project names that have a control-plane directory in
// either the current or the legacy (pre-rename) store.
func (s *Store) Projects() ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, root := range []string{
		filepath.Join(s.Root, ".godpack-instances"),
		filepath.Join(s.Root, ".tgtmux-instances"),
	} {
		entries, err := os.ReadDir(root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() || seen[e.Name()] {
				continue
			}
			// Каталог без журнала — артефакт read-only list/lock; проекта нет.
			if _, err := os.Stat(filepath.Join(root, e.Name(), "events.jsonl")); err != nil {
				continue
			}
			seen[e.Name()] = true
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// Snapshot возвращает состояние, пересобранное из журнала. Read-only:
// отсутствующий project-каталог не создаёт.
func (s *Store) Snapshot(project string) (State, error) {
	if _, err := os.Stat(s.projectDir(project)); os.IsNotExist(err) {
		// Legacy fallback: read the old journal without creating the new
		// directory (a later write migrates the instance state).
		if _, lerr := os.Stat(s.legacyProjectDir(project)); lerr == nil {
			events, eerr := s.readEventsAt(filepath.Join(s.legacyProjectDir(project), "events.jsonl"))
			if eerr != nil {
				return State{}, eerr
			}
			return Replay(project, events), nil
		}
		return State{Project: project, Next: 1, Instances: map[string]*Instance{}}, nil
	}
	var st State
	err := s.withLock(project, func() error {
		var err error
		st, err = s.readStateLocked(project)
		return err
	})
	return st, err
}

// Append добавляет событие и обновляет state.json.
func (s *Store) Append(ev Event) error {
	if ev.TS == "" {
		ev.TS = nowRFC3339()
	}
	return s.withLock(ev.Project, func() error {
		if err := s.appendLocked(ev); err != nil {
			return err
		}
		st, err := s.readStateLocked(ev.Project)
		if err != nil {
			return err
		}
		return s.writeStateLocked(ev.Project, st)
	})
}

func (s *Store) withLock(project string, fn func() error) error {
	if err := os.MkdirAll(s.projectDir(project), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(s.lockPath(project), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockFile(f); err != nil {
		return err
	}
	defer unlockFile(f)
	return fn()
}

func (s *Store) appendLocked(ev Event) error {
	f, err := os.OpenFile(s.eventsPath(ev.Project), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func (s *Store) readEventsLocked(project string) ([]Event, error) {
	legacy, err := s.readEventsAt(filepath.Join(s.legacyProjectDir(project), "events.jsonl"))
	if err != nil {
		return nil, err
	}
	cur, err := s.readEventsAt(s.eventsPath(project))
	if err != nil {
		return nil, err
	}
	return mergeEvents(legacy, cur), nil
}

// mergeEvents объединяет pre-rename и текущий журналы. Без этого после
// деплоя rename новый журнал начинается с i001 и переиспользует id
// удалённых/старых инстансов (реальный случай 2026-11-07: i002 вместо i008).
// Дубликаты (после `godpack migrate`) отсеиваются по ts|type|id|error.
func mergeEvents(legacy, cur []Event) []Event {
	if len(legacy) == 0 {
		return cur
	}
	key := func(e Event) string {
		return e.TS + "\x00" + e.Type + "\x00" + e.ID + "\x00" + e.Error
	}
	seen := make(map[string]bool, len(legacy))
	out := make([]Event, 0, len(legacy)+len(cur))
	for _, e := range legacy {
		out = append(out, e)
		seen[key(e)] = true
	}
	for _, e := range cur {
		if !seen[key(e)] {
			out = append(out, e)
		}
	}
	return out
}

func (s *Store) readEventsAt(path string) ([]Event, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []Event
	sc := bufio.NewScanner(f)
	// Журнал может содержать длинные строки с reasons/paths.
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for sc.Scan() {
		line++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		out = append(out, ev)
	}
	return out, sc.Err()
}

func (s *Store) readStateLocked(project string) (State, error) {
	events, err := s.readEventsLocked(project)
	if err != nil {
		return State{}, err
	}
	return Replay(project, events), nil
}

func (s *Store) writeStateLocked(project string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	p := s.statePath(project)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
