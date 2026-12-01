package instances

import (
	"fmt"
	"sort"
	"time"
)

// Service — единственная точка записи control plane. Адаптеры (Telegram,
// CLI, hooks, web) зовут его; state/journal меняет только он.
type Service struct {
	store *Store
}

func NewService(root string) *Service { return &Service{store: NewStore(root)} }

// RequestGate — опциональная политика допуска заявок (:
// runtime-gate фичи instances). Вызывается в начале Request до любой
// записи; nil = разрешено. Вайринг — из cmd/godpack (features.Resolve
// по req.Project); воркер повторяет проверку на claim, т.к. файл
// заявки мог быть подложен на диск в обход Request.
var RequestGate func(req Request) error

// Request описывает заявку на новый экземпляр. RequestID делает retry
// идемпотентным: повтор с тем же id вернёт уже выделенный id.
type Request struct {
	Project       string
	Actor         string
	Reason        string
	Ref           string
	RequestID     string
	ParentSession string
	ParentPath    string
	// ProjectPath — файловый корень проекта (git toplevel). Project —
	// имя для control plane, а фиче-гейт читает
	// <project>/godpack.features.json, поэтому ему нужен именно путь.
	ProjectPath  string
	Zones        Zones
	CrossSession string
	// Backend/Harness/MaxTokens — ручки ребёнка (delegate v1):
	// пусто/0 = наследование parent.
	Backend   string
	Harness   string
	MaxTokens *int64
}

// Pending — заявка, ждущая создания (requested или просроченный creating).
type Pending struct {
	Project  string
	Instance Instance
}

// Request выделяет монотонный id и пишет instance.requested. Создание
// worktree/topic/session — забота адаптера; после него он зовёт
// RecordCreated/RecordFailed.
func (s *Service) Request(req Request) (string, error) {
	if req.Project == "" {
		return "", fmt.Errorf("instances: empty project")
	}
	if RequestGate != nil {
		if err := RequestGate(req); err != nil {
			return "", err
		}
	}
	var id string
	err := s.store.withLock(req.Project, func() error {
		st, err := s.store.readStateLocked(req.Project)
		if err != nil {
			return err
		}
		if req.RequestID != "" {
			for _, in := range st.Instances {
				if in.RequestID == req.RequestID && in.Status != StatusFailed {
					id = in.ID
					return nil
				}
			}
		}
		id = FormatID(st.Next)
		ts := nowRFC3339()
		in := &Instance{
			ID:            id,
			Status:        StatusRequested,
			CreatedAt:     ts,
			Actor:         req.Actor,
			Reason:        req.Reason,
			BaseRef:       req.Ref,
			RequestID:     req.RequestID,
			ParentSession: req.ParentSession,
			ParentPath:    req.ParentPath,
			ProjectPath:   req.ProjectPath,
			Zones:         req.Zones,
			CrossSession:  NormalizeCrossSession(req.CrossSession),
			Backend:       req.Backend,
			Harness:       req.Harness,
			MaxTokens:     cloneInt64(req.MaxTokens),
		}
		ev := Event{TS: ts, Type: EventRequested, Project: req.Project, ID: id, Instance: in}
		if err := s.store.appendLocked(ev); err != nil {
			return err
		}
		st2, err := s.store.readStateLocked(req.Project)
		if err != nil {
			return err
		}
		return s.store.writeStateLocked(req.Project, st2)
	})
	return id, err
}

// RecordCreated фиксирует успешное создание экземпляра.
func (s *Service) RecordCreated(project string, in Instance) error {
	if in.ID == "" {
		return fmt.Errorf("instances: empty id")
	}
	if in.Status == "" {
		in.Status = StatusActive
	}
	if in.CreatedAt == "" {
		in.CreatedAt = nowRFC3339()
	}
	ev := Event{TS: nowRFC3339(), Type: EventCreated, Project: project, ID: in.ID, Instance: &in}
	return s.store.Append(ev)
}

// RecordFailed фиксирует неудачное создание; id остаётся занятым.
func (s *Service) RecordFailed(project, id, errMsg string) error {
	if id == "" {
		return fmt.Errorf("instances: empty id")
	}
	ev := Event{TS: nowRFC3339(), Type: EventCreateFailed, Project: project, ID: id, Error: errMsg}
	return s.store.Append(ev)
}

// RecordFinishState фиксирует продвижение automation-finish (
// slice 3): awaiting → review_requested|merging → finished|failed.
func (s *Service) RecordFinishState(project, id, state, errMsg string) error {
	if id == "" {
		return fmt.Errorf("instances: empty id")
	}
	ev := Event{
		TS: nowRFC3339(), Type: EventFinishState, Project: project, ID: id,
		Error:    errMsg,
		Instance: &Instance{ID: id, FinishState: state},
	}
	return s.store.Append(ev)
}

// RecordReuseState фиксирует переиспользование automation-child (
// slice 4b): LastHead, счётчик reuse и возврат в awaiting после turn_end.
func (s *Service) RecordReuseState(project, id, lastHead string, reuseRuns int, state string) error {
	if id == "" {
		return fmt.Errorf("instances: empty id")
	}
	ev := Event{
		TS: nowRFC3339(), Type: EventFinishState, Project: project, ID: id,
		Instance: &Instance{ID: id, LastHead: lastHead, ReuseRuns: reuseRuns, FinishState: state},
	}
	return s.store.Append(ev)
}

// RecordMerged фиксирует merge (для будущего finish).
func (s *Service) RecordMerged(project, id, mergeCommit string) error {
	if id == "" {
		return fmt.Errorf("instances: empty id")
	}
	ev := Event{
		TS: nowRFC3339(), Type: EventMerged, Project: project, ID: id,
		Instance: &Instance{ID: id, MergeCommit: mergeCommit},
	}
	return s.store.Append(ev)
}

// RecordLeaked помечает рассинхрон/брошенный экземпляр (reconcile).
func (s *Service) RecordLeaked(project, id, msg string) error {
	if id == "" {
		return fmt.Errorf("instances: empty id")
	}
	ev := Event{TS: nowRFC3339(), Type: EventReconciled, Project: project, ID: id, Error: msg}
	return s.store.Append(ev)
}

// SetCrossSession перезаписывает политику cross-session в registry
// (п.3). Без горячего применения: подхватится при следующем
// старте сессии ребёнка.
func (s *Service) SetCrossSession(project, id, value string) error {
	if id == "" {
		return fmt.Errorf("instances: empty id")
	}
	value = NormalizeCrossSession(value)
	st, err := s.store.Snapshot(project)
	if err != nil {
		return err
	}
	if _, ok := st.Instances[id]; !ok {
		return fmt.Errorf("instances: %s/%s not found", project, id)
	}
	ev := Event{
		TS: nowRFC3339(), Type: EventPolicy, Project: project, ID: id,
		Instance: &Instance{ID: id, CrossSession: value},
	}
	return s.store.Append(ev)
}

// RecordDeleted фиксирует удаление без merge (для будущего delete).
func (s *Service) RecordDeleted(project, id string) error {
	if id == "" {
		return fmt.Errorf("instances: empty id")
	}
	ev := Event{TS: nowRFC3339(), Type: EventDeleted, Project: project, ID: id}
	return s.store.Append(ev)
}

// Claim атомарно переводит requested (или просроченный creating) в creating.
// true — вызывающий владеет созданием и обязан записать created/failed.
func (s *Service) Claim(project, id string, stale time.Duration) (bool, error) {
	var ok bool
	err := s.store.withLock(project, func() error {
		st, err := s.store.readStateLocked(project)
		if err != nil {
			return err
		}
		in := st.Instances[id]
		if in == nil {
			return fmt.Errorf("instances: %s/%s not found", project, id)
		}
		switch in.Status {
		case StatusRequested:
		case StatusCreating:
			if !claimExpired(in, stale) {
				return nil
			}
		default:
			return nil
		}
		ok = true
		ts := nowRFC3339()
		ev := Event{
			TS: ts, Type: EventClaimed, Project: project, ID: id,
			Instance: &Instance{ID: id, Status: StatusCreating, ClaimedAt: ts},
		}
		if err := s.store.appendLocked(ev); err != nil {
			return err
		}
		st2, err := s.store.readStateLocked(project)
		if err != nil {
			return err
		}
		return s.store.writeStateLocked(project, st2)
	})
	return ok, err
}

func claimExpired(in *Instance, stale time.Duration) bool {
	if stale <= 0 {
		stale = 10 * time.Minute
	}
	if in.ClaimedAt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, in.ClaimedAt)
	if err != nil {
		return true
	}
	return time.Since(t) >= stale
}

// Pending возвращает все заявки, ждущие создания (across projects).
func (s *Service) Pending(stale time.Duration) ([]Pending, error) {
	projects, err := s.store.Projects()
	if err != nil {
		return nil, err
	}
	var out []Pending
	for _, p := range projects {
		st, err := s.store.Snapshot(p)
		if err != nil {
			return nil, err
		}
		for _, in := range st.Instances {
			if in == nil {
				continue
			}
			if in.Status == StatusRequested || (in.Status == StatusCreating && claimExpired(in, stale)) {
				out = append(out, Pending{Project: p, Instance: *in})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project == out[j].Project {
			return out[i].Instance.ID < out[j].Instance.ID
		}
		return out[i].Project < out[j].Project
	})
	return out, nil
}

// Projects возвращает проекты, у которых есть control-plane.
func (s *Service) Projects() ([]string, error) { return s.store.Projects() }

// List возвращает состояние проекта.
func (s *Service) List(project string) (State, error) {
	return s.store.Snapshot(project)
}

// Get возвращает копию записи.
func (s *Service) Get(project, id string) (*Instance, bool, error) {
	st, err := s.store.Snapshot(project)
	if err != nil {
		return nil, false, err
	}
	in, ok := st.Instances[id]
	if !ok {
		return nil, false, nil
	}
	cp := *in
	return &cp, true, nil
}

// cloneInt64 — копия указателя (MaxTokens в заявке).
func cloneInt64(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
