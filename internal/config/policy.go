package config

// policy.go (P0, дизайн bookworm/design-p04-multichat.md §P0):
// единый принципал доступа для входящих сообщений. Явные записи
// policy.principals {transport, channel, user, role} + синтез owner из
// ChatID и observer из ObserverChatID (в памяти, без миграции конфига на
// диске). Дефолт — deny. Роль deny уточняется вердиктом: DenyPolite для
// групп/известных отправителей, DenySilent для лички и неизвестных.

import "strconv"

// Роли принципала.
const (
	RoleOwner    = "owner"
	RoleOperator = "operator"
	RoleObserver = "observer"
	RoleDeny     = "deny"
)

// Вердикты отказа: уточнение роли deny.
const (
	// DenySilent — сегодняшнее поведение: молча игнорировать.
	DenySilent = "deny-silent"
	// DenyPolite — один throttled ответ «бот отвечает владельцу», без
	// цитирования входящего, никогда ботам.
	DenyPolite = "deny-polite"
)

// Principal — запись доступа {transport, channel, user, role}. Пустое
// поле при матче = «любое» (без glob-DSL: точное совпадение или пусто).
// User/Channel — строки: TG id числовые, MM/Slack — строковые
// (риск-лист §4.1 п.8).
type Principal struct {
	Transport string `json:"transport,omitempty"`
	Channel   string `json:"channel,omitempty"`
	User      string `json:"user,omitempty"`
	Role      string `json:"role"`
}

// PolicyConfig — раздел policy конфига.
type PolicyConfig struct {
	Principals []Principal `json:"principals,omitempty"`
}

// Verdict — итоговый вердикт для входящего: роль + уточнение deny.
type Verdict struct {
	Principal Principal
	// DenyKind — DenySilent/DenyPolite, имеет смысл только при RoleDeny.
	DenyKind string
}

// matches — поле принципала совпадает (пустое = любое).
func matches(want, got string) bool {
	return want == "" || want == got
}

// ResolvePrincipal — резолв принципала по адресу входящего. Порядок:
// 1. первая подходящая явная запись policy.principals (first-match-wins,
// более специфичные записи стоит ставить раньше);
// 2. синтез: TG-пользователь == ChatID → owner (без записи на диске);
// 3. синтез: chat == ObserverChatID → observer;
// 4. дефолт deny: group/supergroup → deny-polite, прочее → deny-silent.
//
// Только чтение — никаких записей конфига (правило «Защита конфига»).
func (c *Config) ResolvePrincipal(transport, channel, user, chatType string) Verdict {
	var explicit *Principal
	for i := range c.Policy.Principals {
		p := c.Policy.Principals[i]
		if p.Role == "" {
			continue
		}
		if matches(p.Transport, transport) && matches(p.Channel, channel) && matches(p.User, user) {
			explicit = &p
			break
		}
	}
	synth := Principal{Transport: transport, Channel: channel, User: user}
	if explicit != nil {
		synth.Role = explicit.Role
		if explicit.Role == RoleDeny {
			return Verdict{Principal: synth, DenyKind: c.denyKind(chatType, explicit)}
		}
		return Verdict{Principal: synth}
	}
	// Синтез без миграции конфига: ChatID — числовой TG user id.
	if transport == "telegram" && c.ChatID != 0 && user == strconv.FormatInt(c.ChatID, 10) {
		synth.Role = RoleOwner
		return Verdict{Principal: synth}
	}
	if transport == "telegram" && c.ObserverChatID != 0 && channel == strconv.FormatInt(c.ObserverChatID, 10) {
		synth.Role = RoleObserver
		return Verdict{Principal: synth}
	}
	synth.Role = RoleDeny
	return Verdict{Principal: synth, DenyKind: c.denyKind(chatType, nil)}
}

// denyKind — выбор между deny-polite и deny-silent (дизайн §5.1):
// polite — дефолт для групп и известных принципалов (явная deny-запись);
// silent — личка, неизвестные отправители.
func (c *Config) denyKind(chatType string, explicit *Principal) string {
	if explicit != nil {
		return DenyPolite
	}
	switch chatType {
	case "group", "supergroup":
		return DenyPolite
	}
	return DenySilent
}

// IsAllowed — роль допускает обработку входящего (owner/operator).
// Observer и deny входящие не пишут в сессии.
func (v Verdict) IsAllowed() bool {
	return v.Principal.Role == RoleOwner || v.Principal.Role == RoleOperator
}
