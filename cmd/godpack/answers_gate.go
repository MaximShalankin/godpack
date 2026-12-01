package main

// answers_gate.go — единый resolver решений: все каналы
// (TG-колбэки, web POST, текстовые fallback'и) сходятся в
// answers.Resolver. Стор вопросов kind=ask — internal/answers; permission
// — passthrough на permissions.PendingStore (эталон, не дублируем).
//
// Контракт: {kind, object_id, choice, actor, transport, message_ref};
// first-answer-wins / stale-подтверждение / cross-channel close — в сторе
// answers.Store. Адаптеры канала парсят своё представление (TG callback
// data «ans:<id>:<choice>», web POST, reply-текст) в answers.Answer и
// зовут resolver; эффекты в канале (правка карточки) адаптер применяет по
// Result.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/MaximShalankin/godpack/internal/answers"
	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/webui"
)

// answersStoreDirGlobal — ~/.godpack/answers (глобальный стор ask-вопросов;
// container-сессии получают свой gp-home, как у permissions).
func answersStoreDirGlobal() string {
	return paths.Home() + "/.godpack/answers"
}

// answersStores — глобальный стор + сторы container-сессий (кнопки/web не
// несут ничего, кроме id).
func answersStores() []*answers.Store {
	out := []*answers.Store{answers.NewStore(answersStoreDirGlobal())}
	cfg := currentConfig()
	if cfg == nil {
		return out
	}
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		_, gpHome, _ := container.SessionDirs(paths.Home(), name)
		out = append(out, answers.NewStore(gpHome+"/.godpack/answers"))
	}
	return out
}

// findAnswerQuestion — вопрос по id в любом сторе.
func findAnswerQuestion(id string) (*answers.Store, answers.Question, bool) {
	for _, s := range answersStores() {
		if q, err := s.Get(id); err == nil {
			return s, q, true
		}
	}
	return nil, answers.Question{}, false
}

// answerResolverFor — resolver на конкретном сторе (handlers — швы main).
// Стор обязателен: вопрос может лежать в gp-home контейнерной сессии, а не
// в глобальном каталоге — resolver, привязанный к одному глобальному стору,
// терял такие ответы (review P1c, дефект 1).
func answerResolverFor(store *answers.Store) *answers.Resolver {
	r := answers.NewResolver(store)
	r.Register(answers.KindAsk, askAnswerEffect)
	r.Register(answers.KindPermission, permissionAnswerEffect)
	return r
}

// errAskClosed — AskUser-диалог уже завершён (done-marker): вопрос нужно
// закрыть, карточку погасить.
var errAskClosed = errors.New("ask: диалог уже закрыт")

// askAnswerEffect — эффект ответа на ask-вопрос: запись через
// out.session.answer (единый протокол qN-файлов с web и текстом,
// ). Вызывается resolver'ом только при применении решения.
func askAnswerEffect(a answers.Answer, q answers.Question) error {
	if hooks.AskUserDoneMarkerExists(q.Session) {
		return errAskClosed
	}
	p := q.Ask()
	req := AnswerRequest{
		Session:       q.Session,
		QuestionIndex: p.Index,
		OptionIndex:   -1,
		Source:        answerSource(a.Transport),
	}
	switch {
	case a.Choice == "skip":
		req.Skip = true
	case p.MultiSelect && a.Choice == "submit":
		req.MultiSelect = true
		req.Text = formatMultiSelectAnswer(p.Selected)
		if req.Text == "" {
			return fmt.Errorf("ask: пустой выбор")
		}
	case isDigits(a.Choice):
		idx, _ := strconv.Atoi(a.Choice)
		req.OptionIndex = idx
		req.Text = p.Label(a.Choice)
	default:
		// текстовый fallback (reply на карточку / web): multi — «1,3»
		if p.MultiSelect {
			if sel := parseChoiceIndices(a.Choice, len(p.Labels)); len(sel) > 0 {
				req.MultiSelect = true
				req.Text = formatMultiSelectAnswer(sel)
				break
			}
			return fmt.Errorf("ask: ожидались номера вариантов")
		}
		if len(p.Labels) > 0 {
			return fmt.Errorf("ask: вопрос с вариантами — ответь номером (1–%d) или текстом варианта", len(p.Labels))
		}
		req.Text = a.Choice
	}
	if _, err := answerSession(currentConfig(), req); err != nil {
		return err
	}
	// cross-channel close: карточки во всех каналах,
	// кроме канала ответа, гасим — TG-кнопки не висят «не актульными»,
	// MM-пост правится «✓ Отвечено (transport)».
	closeAskCardsOther(q, a.Transport)
	return nil
}

// permissionAnswerEffect — passthrough на эталонный
// answerPermissionRequest (permissions.PendingStore, own
// first-answer-wins/stale;).
func permissionAnswerEffect(a answers.Answer, _ answers.Question) error {
	_, err := answerPermissionRequest(a.ObjectID, a.Choice, a.Transport)
	return err
}

// answerSource — transport → eventlog source.
func answerSource(transport string) eventlog.Source {
	if transport == "telegram" {
		return eventlog.SourceTelegram
	}
	return eventlog.SourceUI
}

// closeAskCardTG — погасить карточку ask-вопроса в Telegram по MessageRef
// (tg:<chat>:<msg>;: ref может быть составным — гасим каждую
// tg-компоненту). Best-effort.
func closeAskCardTG(q answers.Question) {
	cfg := currentConfig()
	if cfg == nil {
		return
	}
	for _, ref := range splitMessageRefs(q.MessageRef) {
		chatID, msgID, ok := parseTGMessageRef(ref)
		if !ok {
			continue
		}
		editMessageRemoveKeyboard(cfg, chatID, int(msgID),
			fmt.Sprintf("%s\n\n✓ Отвечено (%s)", askCardTitle(q), q.AnsweredBy))
	}
}

// askCardTitle — первая строка карточки (вопрос без тела).
func askCardTitle(q answers.Question) string {
	p := q.Ask()
	if p.Question != "" {
		return p.Question
	}
	return "Вопрос"
}

// parseTGMessageRef — «tg:<chat>:<msg>» → (chat, msg, ok).
func parseTGMessageRef(ref string) (int64, int64, bool) {
	parts := strings.Split(ref, ":")
	if len(parts) != 3 || parts[0] != "tg" {
		return 0, 0, false
	}
	chat, err1 := strconv.ParseInt(parts[1], 10, 64)
	msg, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || chat == 0 || msg == 0 {
		return 0, 0, false
	}
	return chat, msg, true
}

// isDigits — непустая строка из цифр.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// parseChoiceIndices — «1,3» (1-based) → 0-based индексы; пусто при
// невалидном вводе.
func parseChoiceIndices(s string, total int) []int {
	var out []int
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 || n > total {
			return nil
		}
		out = append(out, n-1)
	}
	return out
}

// closeSessionAskQuestions — закрыть открытые ask-вопросы сессии
// (диалог завершён: done-marker / discard).
func closeSessionAskQuestions(session string) int {
	closed := 0
	for _, s := range answersStores() {
		closed += s.CloseSession(session, answers.StatusCancelled)
	}
	return closed
}

// askBadTextError — текст не разобран в вариант вопроса: ошибка
// повторяемая, карточка остаётся открытой (клавиатуру не снимаем).
type askBadTextError struct{ msg string }

func (e *askBadTextError) Error() string { return e.msg }

// normalizeAskTextChoice — текстовый ответ человека на ask-вопрос в choice
// resolver'а (кнопки дают 0-based индекс, человек — нет):
// - «2» → индекс 1 (1-based, как видит пользователь);
// - точный текст варианта (без учёта регистра) → его индекс;
// - multi — текст «1,3» как есть (парсит эффект);
// - вопрос без вариантов — текст как есть.
//
// Нет совпадения у вопроса с вариантами → ошибка: диалог AskUserQuestion
// не принимает свободный текст (напечатанное работает как фильтр, Enter
// подтверждает первый вариант —), молча подставлять вариант нельзя.
func normalizeAskTextChoice(p answers.AskPayload, text string) (string, error) {
	t := strings.TrimSpace(text)
	if p.MultiSelect || len(p.Labels) == 0 {
		return t, nil
	}
	if n, err := strconv.Atoi(t); err == nil {
		if n >= 1 && n <= len(p.Labels) {
			return strconv.Itoa(n - 1), nil
		}
		return "", &askBadTextError{fmt.Sprintf("номер должен быть 1–%d", len(p.Labels))}
	}
	for i, label := range p.Labels {
		if strings.EqualFold(strings.TrimSpace(label), t) {
			return strconv.Itoa(i), nil
		}
	}
	return "", &askBadTextError{fmt.Sprintf("вопрос с вариантами — ответь номером (1–%d) или текстом варианта", len(p.Labels))}
}

// resolveAskTextFallback — текстовый ответ reply'ем на карточку вопроса
// (канал без кнопок / владелец предпочёл текст). ok=true — ответ принят
// (или отклонён с уже показанной ошибкой), текст не идёт в сессию.
func resolveAskTextFallback(config *Config, msg *TelegramMessage, text string) bool {
	if msg.ReplyToMessage == nil {
		return false
	}
	ref := fmt.Sprintf("tg:%d:%d", msg.ReplyToMessage.Chat.ID, msg.ReplyToMessage.MessageID)
	if entry, ok := findAskByRefComponent(ref); ok {
		q := entry.q
		choice, err := normalizeAskTextChoice(q.Ask(), text)
		if err != nil {
			reportAskResolve(config, msg, answers.Result{}, err, text)
			return true
		}
		res, err := answerResolverFor(entry.store()).Resolve(answers.Answer{
			Kind: answers.KindAsk, ObjectID: q.ID, Choice: choice,
			Transport: "telegram", MessageRef: ref,
		})
		reportAskResolve(config, msg, res, err, choice)
		return true
	}
	return false
}

// handleAnswerCallback — кнопки нового контракта «ans:<id>:<choice>»
// : toggle MultiSelect — мимо resolver'а (это не решение, а
// состояние выбора), submit/опция/skip — resolver.
func handleAnswerCallback(config *Config, cb *CallbackQuery) {
	parts := strings.SplitN(strings.TrimPrefix(cb.Data, "ans:"), ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return
	}
	id, choice := parts[0], parts[1]
	store, q, ok := findAnswerQuestion(id)
	if !ok {
		if cb.Message != nil {
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
				cb.Message.Text+"\n\n⌛ Вопрос больше не актуален")
		}
		return
	}
	p := q.Ask()
	// MultiSelect toggle: состояние выбора в Payload.Selected.
	if p.MultiSelect && choice != "submit" && choice != "skip" && isDigits(choice) {
		updated, err := store.ToggleOption(id, mustAtoi(choice))
		if err != nil {
			logDebug("answers: toggle %s: %v", id, err)
			return
		}
		if cb.Message != nil {
			redrawAskKeyboard(config, cb.Message, updated)
		}
		return
	}
	res, err := answerResolverFor(store).Resolve(answers.Answer{
		Kind: q.Kind, ObjectID: id, Choice: choice,
		Actor: "owner", Transport: "telegram",
		MessageRef: tgMessageRef(cb),
	})
	reportAskResolve(config, cb.Message, res, err, choice)
}

// reportAskResolve — эффекты резолва в канале: подпись карточки,
// stale-подтверждение, закрытый диалог.
func reportAskResolve(config *Config, m *TelegramMessage, res answers.Result, err error, choice string) {
	if m == nil {
		return
	}
	switch {
	case err == nil:
		label := res.Label
		if label == "" && choice != "" && choice != "skip" && choice != "submit" && !isDigits(choice) {
			label = choice // текстовый fallback — показываем текст
		}
		if p := res.Question.Ask(); label == "" && choice == "submit" {
			label = strings.TrimSpace(formatMultiSelectAnswer(p.Selected))
		}
		text := m.Text
		if idx := strings.Index(text, "\n\n✓"); idx > 0 {
			text = text[:idx]
		}
		mark := "✓ Отвечено"
		if label != "" {
			mark += ": " + label
		}
		editMessageRemoveKeyboard(config, m.Chat.ID, m.MessageID, text+"\n\n"+mark)
	case errors.Is(err, errAskClosed):
		// вопрос закрываем: диалог завершён, кнопки больше не актуальны
		for _, s := range answersStores() {
			_, _ = s.Close(res.Question.ID, answers.StatusCancelled)
		}
		editMessageRemoveKeyboard(config, m.Chat.ID, m.MessageID, "⏹ Вопрос уже закрыт")
	case errors.Is(err, answers.ErrStale):
		text := m.Text
		if !strings.Contains(text, "Запрос устарел") {
			_ = editMessage(config, m.Chat.ID, int64(m.MessageID), m.MessageThreadID,
				text+"\n\n⚠️ Вопрос устарел. Ответьте ещё раз для подтверждения.")
		}
	case errors.Is(err, answers.ErrClosed):
		label := "⏹ Уже отвечено"
		if res.Question.AnsweredBy != "" {
			label += " (" + res.Question.AnsweredBy + ")"
		}
		editMessageRemoveKeyboard(config, m.Chat.ID, m.MessageID, m.Text+"\n\n"+label)
	case func() bool { var bad *askBadTextError; return errors.As(err, &bad) }():
		// повторяемая ошибка разбора текста: карточку не трогаем —
		// вопрос открыт, кнопки работают
		var bad *askBadTextError
		errors.As(err, &bad)
		sendMessage(config, m.Chat.ID, m.MessageThreadID, "⚠️ "+bad.Error())
	case errors.Is(err, answers.ErrNotFound):
		editMessageRemoveKeyboard(config, m.Chat.ID, m.MessageID, m.Text+"\n\n⌛ Вопрос больше не актуален")
	default:
		logDebug("answers: resolve: %v", err)
		editMessageRemoveKeyboard(config, m.Chat.ID, m.MessageID, m.Text+"\n\n⚠️ Не удалось: "+err.Error())
	}
}

// redrawAskKeyboard — перерисовать чекбоксы MultiSelect одной сборкой
// карточек (answers.Card.Rows).
func redrawAskKeyboard(config *Config, m *TelegramMessage, q answers.Question) {
	p := q.Ask()
	card := answers.CardFromAsk(p).WithSelection(p.Selected)
	card.Skip = true
	base := m.Text
	if idx := strings.Index(base, "\n\n"); idx > 0 {
		base = base[:idx]
	}
	text := base + "\n\n☑️ Select multiple:"
	if len(p.Selected) > 0 {
		var nums []string
		for _, i := range p.Selected {
			nums = append(nums, strconv.Itoa(i+1))
		}
		text += fmt.Sprintf(" [%s]", strings.Join(nums, ","))
	}
	rows := card.Rows(func(choice string) string { return answerCallbackData(q.ID, choice) })
	buttons := tgRowsFromCard(rows)
	keyboard, _ := jsonMarshalKeyboard(buttons)
	editMessageWithKeyboard(config, m.Chat.ID, m.MessageID, text, keyboard)
}

// answerCallbackData — «ans:<id>:<choice>» (аддитивный формат; старые
// позиционные карточки остаются валидными — их ветки не тронуты).
func answerCallbackData(id, choice string) string {
	return "ans:" + id + ":" + choice
}

// tgRowsFromCard — нейтральные ряды answers.Button → кнопки Telegram
// (обрезка 64 байта не нужна: opaque id короткий).
func tgRowsFromCard(rows [][]answers.Button) [][]InlineKeyboardButton {
	var out [][]InlineKeyboardButton
	for _, row := range rows {
		var line []InlineKeyboardButton
		for _, b := range row {
			line = append(line, InlineKeyboardButton{Text: b.Text, CallbackData: b.Data})
		}
		out = append(out, line)
	}
	return out
}

func jsonMarshalKeyboard(buttons [][]InlineKeyboardButton) (string, error) {
	type kb struct {
		InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
	}
	raw, err := json.Marshal(kb{InlineKeyboard: buttons})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// tgMessageRef — MessageRef нажатой кнопки.
func tgMessageRef(cb *CallbackQuery) string {
	if cb.Message == nil {
		return ""
	}
	return fmt.Sprintf("tg:%d:%d", cb.Message.Chat.ID, cb.Message.MessageID)
}

func mustAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// Текстовый fallback подключается в handleTelegramMessage: reply на
// открытую карточку вопроса отвечает на неё, а не уходит в сессию
// (resolveAskTextFallback; только owner — гейт выше по роутингу).

// webAskChoice — AnswerRequest (web) → choice resolver'а. Порядок тот же,
// что в web-маршруте (api.go): skip → multi → текст → индекс опции.
func webAskChoice(req webui.AnswerRequest) string {
	switch {
	case req.Skip:
		return "skip"
	case req.MultiSelect:
		// web-клиент присылает готовую выборку (Selected → Text «1,3»):
		// submit-ветка эффектa читала бы Selected стора, который web не
		// обновляет — выбор терялся («пустой выбор», review P1c, дефект 2).
		if req.Text != "" {
			return req.Text
		}
		return "submit"
	case req.Text != "":
		return req.Text
	default:
		return strconv.Itoa(req.OptionIndex)
	}
}
