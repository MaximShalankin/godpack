package main

// policy_gate.go (P0): единый policy-гейт входящих Telegram
// по принципалам. Стоит в начале handleUpdate — ДО эмиссии пина
// in.telegram.update (текст не-владельца не утекает в шину) и до
// auth-сравнений. Порядок: self-filter → policy-гейт → pin → обработка.
//
// Вердикты (дизайн bookworm/design-p04-multichat.md §P0):
// - self (бот/канальный пост) — молча, без аудита и пина;
// - deny-silent / deny-polite — аудит без текста, polite — один
// throttled ответ на (chat, principal) за окно, без цитирования;
// - observer — читает, не пишет: аудит + игнор;
// - operator — read-only подмножество команд (вложения, one-shot
// Claude и schedule-импорт — только owner);
// - owner — прежний контур без изменений.

import (
	"fmt"
	"strconv"

	"github.com/MaximShalankin/godpack/internal/config"
)

// denyPoliteText — ответ отказанному принципалу. Фиксированный текст:
// без цитирования входящего (риск петли, §4.1 п.6).
const denyPoliteText = "🤖 Этот бот отвечает только владельцу."

// operatorReadOnly — команды, доступные роли operator (:
// минимум — read-only). Прочее (доставка текста, вложения, кнопки,
// schedule-импорт, one-shot) — только owner.
var operatorReadOnly = map[string]bool{
	"last": true, "context": true, "stats": true, "pwd": true, "help": true,
}

// tgVerdict — резолв принципала для апдейта Telegram. chatType может
// быть пустым (колбэк без сообщения).
func tgVerdict(cfg *Config, chatID, fromID int64, chatType string) config.Verdict {
	return cfg.ResolvePrincipal("telegram",
		strconv.FormatInt(chatID, 10), strconv.FormatInt(fromID, 10), chatType)
}

// tgUserIsOwner — серверный TG user id совпадает с ChatID владельца.
func tgUserIsOwner(cfg *Config, fromID int64) bool {
	return cfg.ChatID != 0 && fromID == cfg.ChatID
}

// tgUserIsOperator — у пользователя есть явная operator-запись в
// policy.principals (транспорт telegram или пусто, любой канал).
func tgUserIsOperator(cfg *Config, fromID int64) bool {
	user := strconv.FormatInt(fromID, 10)
	for _, p := range cfg.Policy.Principals {
		if p.Role == config.RoleOperator && (p.Transport == "" || p.Transport == "telegram") &&
			p.Channel == "" && p.User == user {
			return true
		}
	}
	return false
}

// operatorCommandAllowed — текст оператора проходит фильтр read-only:
// известная slash-команда из allowlist. Не-команды и прочие команды —
// нет (доставка в сессии — привилегия owner).
func operatorCommandAllowed(text string) bool {
	name, _, ok := parseSlashCommand(text)
	return ok && operatorReadOnly[name]
}

// sendDenyPolite — один throttled ответ на (chat, from) в окно.
// Вызывается только после self-filter (IsBot/sender_chat), так что
// петли бот↔бот исключены. Отдельный ключ от аудита: ответ и аудит
// троттлятся независимо.
func sendDenyPolite(cfg *Config, chatID, threadID, fromID int64) {
	if denyAuditTGThrottled(fmt.Sprintf("polite|%d|%d", chatID, fromID)) {
		return
	}
	sendMessage(cfg, chatID, threadID, denyPoliteText)
}
