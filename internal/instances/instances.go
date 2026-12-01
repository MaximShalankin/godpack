// Package instances — control plane sub-harness-экземпляров:
// append-only журнал событий + производное состояние. Источник истины —
// events.jsonl; state.json — кэш для внешних инструментов/UI.
package instances

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// Event types. Новые переходы добавлять сюда; state пересобирается replay'ем.
const (
	EventRequested    = "instance.requested"
	EventClaimed      = "instance.claimed"
	EventCreated      = "instance.created"
	EventCreateFailed = "instance.create_failed"
	EventMerged       = "instance.merged"
	EventDeleted      = "instance.deleted"
	EventReconciled   = "instance.reconciled"
	EventFinishState  = "instance.finish_state"
	EventPolicy       = "instance.policy" //: правка cross-session без спавна
)

// Status values.
const (
	StatusRequested = "requested"
	StatusCreating  = "creating"
	StatusActive    = "active"
	StatusFailed    = "failed"
	StatusMerged    = "merged"
	StatusDeleted   = "deleted"
	StatusLeaked    = "leaked"
)

// Cross-session messaging policy for sub-harness instances.
const (
	CrossSessionOff     = "off"     // child не отправляет и не принимает
	CrossSessionInbound = "inbound" // parent→child можно, child→parent нельзя
	CrossSessionOn      = "on"      // текущее поведение Claude Code
)

// Finish states for automation-created children (slice 3).
const (
	FinishAwaiting        = "awaiting"
	FinishReviewRequested = "review_requested"
	FinishMerging         = "merging"
	FinishDone            = "finished"
	FinishFailed          = "failed"
)

// NormalizeCrossSession приводит значение к off|inbound|on; неизвестное —
// безопасный дефолт off.
func NormalizeCrossSession(s string) string {
	switch s {
	case CrossSessionInbound, CrossSessionOn:
		return s
	default:
		return CrossSessionOff
	}
}

// Instance — одна запись control plane. ID неизменяем и не переиспользуется.
type Instance struct {
	ID         string `json:"id"`
	Child      string `json:"child,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Path       string `json:"path,omitempty"`
	BaseRef    string `json:"base_ref,omitempty"`
	BaseCommit string `json:"base_commit,omitempty"`
	TopicID    int64  `json:"topic_id,omitempty"`
	Backend    string `json:"backend,omitempty"`
	// Harness — явный harness ребёнка: пусто = наследование
	// parent.Harness.
	Harness       string `json:"harness,omitempty"`
	Status        string `json:"status"`
	CreatedAt     string `json:"created_at,omitempty"`
	Error         string `json:"error,omitempty"`
	Actor         string `json:"actor,omitempty"`
	Reason        string `json:"reason,omitempty"`
	RequestID     string `json:"request_id,omitempty"`
	ParentSession string `json:"parent_session,omitempty"`
	ParentPath    string `json:"parent_path,omitempty"`
	// ProjectPath — git-корень проекта на момент заявки:
	// воркер повторяет фиче-гейт по нему, а не по имени проекта.
	ProjectPath  string `json:"project_path,omitempty"`
	ClaimedAt    string `json:"claimed_at,omitempty"`
	MergeCommit  string `json:"merge_commit,omitempty"`
	Zones        Zones  `json:"zones,omitempty"`
	CrossSession string `json:"cross_session,omitempty"`
	// Automation — имя автоматизации, создавшей child.
	// Пусто — ручной /instance; такие children не трогает finish-wire.
	Automation    string   `json:"automation,omitempty"`
	FinishPolicy  string   `json:"finish_policy,omitempty"`
	Import        []string `json:"import,omitempty"`
	KeepOnFailure *bool    `json:"keep_on_failure,omitempty"`
	MaxTokens     *int64   `json:"max_tokens,omitempty"`
	FinishState   string   `json:"finish_state,omitempty"`
	// Reuse (slice 4b): same-task/reset keep the child idle
	// between runs; new/kill finish it after each run.
	ReusePolicy  string `json:"reuse_policy,omitempty"`
	TaskHash     string `json:"task_hash,omitempty"`
	LastHead     string `json:"last_head,omitempty"`
	ReuseRuns    int    `json:"reuse_runs,omitempty"`
	MaxAgeHours  int    `json:"max_age_hours,omitempty"`
	MaxReuseRuns int    `json:"max_reuse_runs,omitempty"`
	// RetentionDays — сколько дней хранить worktree упавшего child;
	// nil=7, 0=удалить при следующем GC.
	RetentionDays *int `json:"retention_days,omitempty"`
}

// State — производное состояние проекта.
type State struct {
	Project   string               `json:"project"`
	Next      int                  `json:"next"`
	Instances map[string]*Instance `json:"instances"`
}

// Event — строка append-only журнала.
type Event struct {
	TS       string    `json:"ts"`
	Type     string    `json:"type"`
	Project  string    `json:"project"`
	ID       string    `json:"id,omitempty"`
	Instance *Instance `json:"instance,omitempty"`
	Error    string    `json:"error,omitempty"`
}

var idRE = regexp.MustCompile(`^i(\d+)$`)

// FormatID — десятичный id фиксированной ширины 3 (i001…i999, i1000…).
func FormatID(n int) string { return fmt.Sprintf("i%03d", n) }

func parseID(id string) (int, bool) {
	m := idRE.FindStringSubmatch(id)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

// Replay собирает State из событий. Экспортирован для тестов и reconcile.
func Replay(project string, events []Event) State {
	st := State{Project: project, Next: 1, Instances: map[string]*Instance{}}
	maxID := 0
	for _, ev := range events {
		if n, ok := parseID(ev.ID); ok && n > maxID {
			maxID = n
		}
		switch ev.Type {
		case EventRequested:
			if ev.Instance == nil {
				continue
			}
			cur := ensureInstance(&st, ev.ID)
			mergeInstance(cur, ev.Instance)
			if cur.Status == "" {
				cur.Status = StatusRequested
			}
		case EventClaimed:
			cur := ensureInstance(&st, ev.ID)
			cur.Status = StatusCreating
			if ev.Instance != nil {
				mergeInstance(cur, ev.Instance)
				if ev.Instance.ClaimedAt != "" {
					cur.ClaimedAt = ev.Instance.ClaimedAt
				}
			}
		case EventCreated:
			if ev.Instance == nil {
				continue
			}
			cur := ensureInstance(&st, ev.ID)
			mergeInstance(cur, ev.Instance)
			cur.Status = StatusActive
			cur.Error = ""
		case EventCreateFailed:
			cur := ensureInstance(&st, ev.ID)
			cur.Status = StatusFailed
			cur.Error = ev.Error
		case EventMerged:
			cur := ensureInstance(&st, ev.ID)
			cur.Status = StatusMerged
			if ev.Instance != nil {
				mergeInstance(cur, ev.Instance)
			}
		case EventDeleted:
			cur := ensureInstance(&st, ev.ID)
			cur.Status = StatusDeleted
		case EventReconciled:
			cur := ensureInstance(&st, ev.ID)
			cur.Status = StatusLeaked
			if ev.Error != "" {
				cur.Error = ev.Error
			}
		case EventFinishState:
			cur := ensureInstance(&st, ev.ID)
			if ev.Instance != nil {
				mergeInstance(cur, ev.Instance)
			}
			if ev.Error != "" {
				cur.Error = ev.Error
			}
		case EventPolicy:
			//: точечная правка политики (cross-session);
			// статусы/остальные поля не трогает.
			if ev.Instance == nil {
				continue
			}
			cur := ensureInstance(&st, ev.ID)
			mergeInstance(cur, ev.Instance)
		}
	}
	st.Next = maxID + 1
	if st.Next < 1 {
		st.Next = 1
	}
	return st
}

func ensureInstance(st *State, id string) *Instance {
	if st.Instances == nil {
		st.Instances = map[string]*Instance{}
	}
	cur := st.Instances[id]
	if cur == nil {
		cur = &Instance{ID: id}
		st.Instances[id] = cur
	}
	return cur
}

func mergeInstance(dst, src *Instance) {
	if src == nil {
		return
	}
	if src.Child != "" {
		dst.Child = src.Child
	}
	if src.Branch != "" {
		dst.Branch = src.Branch
	}
	if src.Path != "" {
		dst.Path = src.Path
	}
	if src.BaseRef != "" {
		dst.BaseRef = src.BaseRef
	}
	if src.BaseCommit != "" {
		dst.BaseCommit = src.BaseCommit
	}
	if src.TopicID != 0 {
		dst.TopicID = src.TopicID
	}
	if src.Backend != "" {
		dst.Backend = src.Backend
	}
	if src.Harness != "" {
		dst.Harness = src.Harness
	}
	if src.Status != "" {
		dst.Status = src.Status
	}
	if src.CreatedAt != "" {
		dst.CreatedAt = src.CreatedAt
	}
	if src.Error != "" {
		dst.Error = src.Error
	}
	if src.Actor != "" {
		dst.Actor = src.Actor
	}
	if src.Reason != "" {
		dst.Reason = src.Reason
	}
	if src.RequestID != "" {
		dst.RequestID = src.RequestID
	}
	if src.ParentSession != "" {
		dst.ParentSession = src.ParentSession
	}
	if src.ParentPath != "" {
		dst.ParentPath = src.ParentPath
	}
	if src.ProjectPath != "" {
		dst.ProjectPath = src.ProjectPath
	}
	if src.ClaimedAt != "" {
		dst.ClaimedAt = src.ClaimedAt
	}
	if src.MergeCommit != "" {
		dst.MergeCommit = src.MergeCommit
	}
	if len(src.Zones.Write) > 0 || len(src.Zones.Read) > 0 || len(src.Zones.Local) > 0 {
		dst.Zones = src.Zones
	}
	if src.Automation != "" {
		dst.Automation = src.Automation
	}
	if src.FinishPolicy != "" {
		dst.FinishPolicy = src.FinishPolicy
	}
	if len(src.Import) > 0 {
		dst.Import = append([]string(nil), src.Import...)
	}
	if src.KeepOnFailure != nil {
		v := *src.KeepOnFailure
		dst.KeepOnFailure = &v
	}
	if src.MaxTokens != nil {
		v := *src.MaxTokens
		dst.MaxTokens = &v
	}
	if src.FinishState != "" {
		dst.FinishState = src.FinishState
	}
	if src.ReusePolicy != "" {
		dst.ReusePolicy = src.ReusePolicy
	}
	if src.TaskHash != "" {
		dst.TaskHash = src.TaskHash
	}
	if src.LastHead != "" {
		dst.LastHead = src.LastHead
	}
	if src.ReuseRuns != 0 {
		dst.ReuseRuns = src.ReuseRuns
	}
	if src.MaxAgeHours != 0 {
		dst.MaxAgeHours = src.MaxAgeHours
	}
	if src.MaxReuseRuns != 0 {
		dst.MaxReuseRuns = src.MaxReuseRuns
	}
	if src.RetentionDays != nil {
		v := *src.RetentionDays
		dst.RetentionDays = &v
	}
	// CrossSession ранее не мерджился и терялся при replay — правки
	// политики обязаны переживать пересборку state.
	if src.CrossSession != "" {
		dst.CrossSession = src.CrossSession
	}
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }
