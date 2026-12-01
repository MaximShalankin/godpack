package eventlog

// action.go — персистентный аудит действий: события
// TypeAction в журнале сессии. Писатели — единая точка actions.LogAction
// (Telegram, web UI) и хук-гейты напрямую. Без секретов и полного текста:
// только имя действия, итог, длительность и короткая причина/вердикт.

import (
	"fmt"
	"regexp"
)

const (
	// TypeAction — аудит действия: slash-команда, кнопка,
	// решение гейта, отказ доступа. В таймлайне web UI рендерится как
	// системное событие; Meta: action, ok, duration_ms, error?, verdict?,
	// actor? (: субъект действия, пустой не пишется).
	TypeAction Type = "action"
	// SystemSession — псевдосессия для действий вне сессии (глобальные
	// команды: addon-toggle и т.п.); файл <SID> отдельный, реестр не
	// засоряется.
	SystemSession = "_system"
)

// ActionFields — поля аудита действия.
type ActionFields struct {
	Action     string // имя действия (slash-команда, "permission:deny", …)
	OK         bool
	DurationMS int64
	Err        string // короткая выжимка ошибки (уже усечённая вызывающим)
	Verdict    string // allow/deny/warn — для гейтов, опц.
	// Actor — субъект действия: пустая строка в Meta не
	// пишется, legacy-записи без актора остаются валидными.
	Actor string
}

// Каноническая грамматика актора аудита — одна на eventlog
// и внешних потребителей: owner | token:<id> | tg:<chatID>:<fromID> |
// hook | system:<budget|scheduler|instance|recipe> | addon:<id>.
// Для вызовов изнутри шины пинов актор — pins.Principal.String()
// (owner, hook, addon:<id>, external:<id>), а не второй словарь.
const (
	ActorOwner = "owner"
	ActorHook  = "hook"
)

// TGActor — Telegram-субъект: chat и from — серверные id из апдейта,
// не пользовательский текст (подделки быть не должно).
func TGActor(chatID, fromID int64) string {
	return fmt.Sprintf("tg:%d:%d", chatID, fromID)
}

// TokenActor — web/внешний токен по его id (метка креденшела).
func TokenActor(id string) string {
	if id == "" {
		return ""
	}
	return "token:" + id
}

// SystemActor — внутренний субъект: system:<budget|scheduler|instance|recipe>.
func SystemActor(kind string) string {
	if kind == "" {
		return ""
	}
	return "system:" + kind
}

// AddonActor — аддон по id.
func AddonActor(id string) string {
	if id == "" {
		return ""
	}
	return "addon:" + id
}

// actorRe — каноническая грамматика. owner:<id> и external:<id> — формы
// pins.Principal.String() для вызовов через шину (один словарь, не второй).
var actorRe = regexp.MustCompile(
	`^(?:owner(?::[a-z0-9][a-z0-9._-]*)?|hook|` +
		`token:[a-z0-9][a-z0-9-]*|external:[a-z0-9][a-z0-9-]*|` +
		`tg:-?\d+:-?\d+|system:(?:budget|scheduler|instance|recipe)|` +
		`addon:[a-z0-9][a-z0-9._-]*)$`)

// ValidActor сообщает, каноническая ли форма актора. Пустая строка валидна:
// это legacy-запись или действие без субъекта (в Meta не пишется).
func ValidActor(s string) bool {
	return s == "" || actorRe.MatchString(s)
}

// AppendAction пишет событие аудита действия. Пустая session →
// SystemSession: глобальные действия не теряются.
func (l *Log) AppendAction(source Source, session string, f ActionFields) (Event, error) {
	if session == "" {
		session = SystemSession
	}
	meta := map[string]any{
		"action":      f.Action,
		"ok":          f.OK,
		"duration_ms": f.DurationMS,
	}
	if f.Err != "" {
		meta["error"] = f.Err
	}
	if f.Verdict != "" {
		meta["verdict"] = f.Verdict
	}
	if f.Actor != "" {
		meta["actor"] = f.Actor
	}
	text := fmt.Sprintf("⚙️ %s ok=%v", f.Action, f.OK)
	if f.Verdict != "" {
		text += " verdict=" + f.Verdict
	}
	return l.Append(session, Event{
		Source: source,
		Type:   TypeAction,
		Role:   RoleSystem,
		Text:   text,
		Meta:   meta,
	})
}
