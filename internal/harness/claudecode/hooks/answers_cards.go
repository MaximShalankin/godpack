package hooks

// answers_cards.go — card-sender ask-вопросов по единому контракту
// решений: вопрос-объект в internal/answers (opaque id,
// first-answer-wins, state MultiSelect в payload), ОДНА сборка кнопок
// (answers.Card) вместо двух (SingleSelectButtons/MultiselectButtons с
// позиционной грамматикой и обрезкой 64 байт). Callback data аддитивный:
// «ans:<id>:<choice>»; старые позиционные карточки остаются валидными.

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/answers"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

// answersStoreDir — ~/.godpack/answers (совпадает с listener'ом:
// answersStoreDirGlobal в cmd/godpack/answers_gate.go).
func answersStoreDir() string {
	return filepath.Join(paths.Home(), ".godpack", "answers")
}

func answersStore() *answers.Store { return answers.NewStore(answersStoreDir()) }

// askPayload — AskPayload из HookQuestion.
func askPayload(q HookQuestion, qIdx, total int) answers.AskPayload {
	p := answers.AskPayload{
		Index: qIdx, Total: total, MultiSelect: q.MultiSelect,
		Header: q.Header, Question: q.Question,
	}
	for _, opt := range q.Options {
		p.Labels = append(p.Labels, opt.Label)
		p.Descriptions = append(p.Descriptions, opt.Description)
	}
	return p
}

// askCardText — текст карточки (тот же формат, что раньше).
func askCardText(p answers.AskPayload) string {
	return fmt.Sprintf("❓ %s\n\n%s", p.Header, p.Question)
}

// askButtons — кнопки одной сборкой: answers.Card.Rows → TG-кнопки,
// callback «ans:<id>:<choice>»; skip и чекбоксы MultiSelect — в Card.
func askButtons(q answers.Question, selected []int) [][]telegram.InlineKeyboardButton {
	card := answers.CardFromAsk(q.Ask()).WithSelection(selected)
	card.Skip = true
	var out [][]telegram.InlineKeyboardButton
	for _, row := range card.Rows(func(choice string) string {
		return "ans:" + q.ID + ":" + choice
	}) {
		var line []telegram.InlineKeyboardButton
		for _, b := range row {
			line = append(line, telegram.InlineKeyboardButton{Text: b.Text, CallbackData: b.Data})
		}
		out = append(out, line)
	}
	return out
}

// sendAskCard — отправить карточку вопроса (создав объект в сторе).
// Возвращает id вопроса ("" при ошибке создания).: карточка
// уходит по ВСЕМ адресам сессии — TG-топик (кнопки) + MM-канал (текст,
// answers.Card.TextBody + подсказка reply); каждый канал пишет свой
// MessageRef в стор вопроса.
func sendAskCard(config *tconfig.Config, sessionName, cwd string, topicID int64, p answers.AskPayload) string {
	obj, err := answersStore().CreateAsk(sessionName, cwd, p)
	if err != nil {
		logDebug("hook-permission: ask question: %v", err)
		return ""
	}
	SendQuestionWithRetry(config, config.GroupID, topicID, askCardText(p),
		askButtons(obj, nil), 3, sessionName, p.Index)
	if ref := SendAskCardMM(config, sessionName,
		answers.CardFromAsk(p).TextBody()+mmAskCardHint); ref != "" {
		appendAskMessageRef(obj.ID, ref)
	}
	return obj.ID
}

// appendAskMessageRef — дозаписать ref в MessageRef вопроса (составной
// список через запятую;/§3). Идемпотентен. Best-effort.
func appendAskMessageRef(id, ref string) {
	store := answersStore()
	q, err := store.Get(id)
	if err != nil || strings.Contains(","+q.MessageRef+",", ","+ref+",") {
		return
	}
	joined := ref
	if q.MessageRef != "" {
		joined = q.MessageRef + "," + ref
	}
	if _, err := store.SetMessageRef(id, joined); err != nil {
		logDebug("hook-permission: message-ref %s: %v", id, err)
	}
}

// sendAskCardByID — переотправка существующего вопроса (ретрай).
func sendAskCardByID(config *tconfig.Config, sessionName string, topicID int64, obj answers.Question) {
	SendQuestionWithRetry(config, config.GroupID, topicID,
		askCardText(obj.Ask()), askButtons(obj, obj.Ask().Selected), 3, sessionName, obj.Ask().Index)
}

// setAskMessageRefs — адресовать отправленные карточки: MessageID пишет
// retry-механизм в pending-файл, переносим в стор как tg:<chat>:<msg>
// (текстовый fallback и cross-channel close ищут по нему).
func setAskMessageRefs(config *tconfig.Config, sessionName string) {
	pending, err := telegram.LoadPendingFile(sessionName)
	if err != nil || pending == nil {
		return
	}
	store := answersStore()
	for _, st := range pending.Questions {
		if st.MessageID == 0 {
			continue
		}
		if q, ok := store.OpenAskByIndex(sessionName, st.Index); ok {
			//: ref составной (mm-компонента уже могла быть
			// записана sendAskCard) — дозаписываем, не затираем.
			appendAskMessageRef(q.ID, fmt.Sprintf("tg:%d:%d", config.GroupID, st.MessageID))
		}
	}
}

// closeAskQuestions — закрыть открытые ask-вопросы сессии (диалог
// завершён: done-marker / discard / stale-чистка).
func closeAskQuestions(sessionName string) {
	if n := answersStore().CloseSession(sessionName, answers.StatusCancelled); n > 0 {
		logDebug("hook-permission: closed %d ask questions for %s", n, sessionName)
	}
}

// addressReachable — гейт адреса: адрес сессии должен
// резолвиться хотя бы в один транспорт; вместо GroupID == 0 — Ref'ы
// . Неразрешённый адрес → skip + аудит, без паники.
func addressReachable(config *tconfig.Config, sessionName string) bool {
	if config == nil {
		return false
	}
	var info *tconfig.SessionInfo = sessions.Info(config, sessionName)
	if info == nil {
		// Сессии нет в реестре (синтетические конфиги/краевой случай):
		// legacy-поведение — адрес есть, если настроена группа TG.
		return config.GroupID != 0
	}
	for _, t := range []string{"telegram", "mattermost"} {
		if ref, ok := sessions.RefFor(config, info, t); ok && ref.Channel != "" {
			return true
		}
	}
	return false
}

// askAddressGate — пропуск карточек вопросов без адреса: аудит + false.
func askAddressGate(config *tconfig.Config, sessionName string, topicID int64) bool {
	if addressReachable(config, sessionName) && topicID != 0 {
		return true
	}
	logDebug("hook-answers: адрес сессии %s не резолвится в транспорт — карточки пропущены", sessionName)
	appendSessionEvent(sessionName, eventlog.Event{
		Source: eventlog.SourceHook, Type: eventlog.TypeSystem, Role: eventlog.RoleSystem,
		Text: "ask cards skipped: session address unresolved",
		Meta: map[string]any{"kind": "ask_address_unresolved"},
	})
	return false
}
