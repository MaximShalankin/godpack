package transport

// message.go — единая модель входящего сообщения.
// Транспорт-нейтральная нормализация: TG/MM/…-адаптеры конвертируют свои
// апдейты в Message, дальше один путь — dispatcher (gate → route).

import "github.com/MaximShalankin/godpack/internal/config"

// Kind сообщения (: text|attachment|callback).
const (
	KindText       = "text"
	KindAttachment = "attachment"
	KindCallback   = "callback"
)

// Attachment — вложение входящего (адаптер заполняет транспортным
// файловым идентификатором; скачивание — за адаптером/швом).
type Attachment struct {
	FileID string // транспортный id файла (TG file_id, MM file_id)
	Name   string // имя файла, если известно
	MIME   string
}

// Callback — данные кнопки (kind=callback). Ответ на колбэк —
// транспорт-специфичный эффект адаптера (TG: answerCallbackQuery);
// QueryID адаптер передаёт здесь, dispatcher его не трогает (P1c
// сведёт к единому Answers-контракту).
type Callback struct {
	QueryID string
	Data    string
}

// Message — нормализованное входящее (контракт заморожен).
type Message struct {
	Transport string // telegram|mattermost|…
	Ref       config.ChannelRef
	From      string // сырой user id (строкой)
	// ChatType — тип чата источника (TG chat.type; MM: O/P → group,
	// D → private). Нужен policy-резолверу для выбора deny-kind.
	ChatType string
	// Self — признак собственного/сервисного источника (TG: IsBot ||
	// sender_chat; MM: свой user id). Адаптер маппит транспортные поля
	// в этот общий признак; dispatcher гасит такие входящие до аудита.
	Self        bool
	Kind        string // text|attachment|callback
	Text        string
	Callback    *Callback    // kind=callback
	Attachments []Attachment // kind=attachment
}

// AuditKind — человекочитаемый kind для audit-строк (исторический
// формат: "message", не "text").
func (m Message) AuditKind() string {
	switch m.Kind {
	case KindAttachment:
		return "attachment"
	case KindCallback:
		return "callback"
	}
	return "message"
}
