package actions

// Ядро слоя действий (/P1): разбор
// slash-команд, диспетчеризация через реестр, встроенные команды /help и
// /pwd (регистрируются из init пакета — это и есть конвенция
// расширяемости/Р4.2) и audit-лог действий.

import (
	"fmt"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

const (
	DeliverySent        = "sent"
	DeliveryStarted     = "started"
	DeliveryAnswerSaved = "answer_saved"
)

// DeliveryResult описывает, что именно произошло с текстом.
type DeliveryResult struct {
	Kind          string `json:"delivery"`
	QuestionIndex int    `json:"question_index,omitempty"`
	AutoStarted   bool   `json:"auto_started,omitempty"`
}

// ParseSlashCommand разбирает "/cmd@bot args" в имя и аргументы.
func ParseSlashCommand(text string) (name, args string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	rest := strings.TrimPrefix(text, "/")
	parts := strings.SplitN(rest, " ", 2)
	name = strings.ToLower(strings.TrimSpace(parts[0]))
	// /cmd@botname -> cmd (аргументы остаются).
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if name == "" {
		return "", "", false
	}
	if len(parts) == 2 {
		args = strings.TrimSpace(parts[1])
	}
	return name, args, true
}

// Dispatch разбирает slash-команду и вызывает общий обработчик.
// handled=false — это не команда godpack (текст уходит в сессию как prompt).
func Dispatch(ctx *Context, text string) (bool, error) {
	name, args, ok := ParseSlashCommand(text)
	if !ok {
		return false, nil
	}
	return DispatchName(ctx, name, args)
}

// DispatchName вызывает обработчик по имени команды из реестра.
func DispatchName(ctx *Context, name, args string) (bool, error) {
	spec, ok := Lookup(name)
	if !ok {
		return false, nil
	}
	return true, spec.Handler(ctx, strings.TrimSpace(args))
}

// Help — автогенерируемый список команд (Р4.1).
func Help(ctx *Context, _ string) error {
	var b strings.Builder
	b.WriteString("Команды godpack:\n")
	for _, spec := range List() {
		fmt.Fprintf(&b, "/%s — %s\n", spec.Name, spec.Description)
	}
	ctx.Infof("%s", b.String())
	return nil
}

// Pwd — путь проекта текущей сессии.
func Pwd(ctx *Context, _ string) error {
	info := sessions.Info(ctx.Config, ctx.Session)
	if info == nil || info.Path == "" {
		return ctx.Errorf("❌ No path saved for this session.")
	}
	ctx.Infof("`%s`", info.Path)
	return nil
}

// LogAction — единый audit-лог действий без субъекта (S3).
// : делегирует LogActionActor с пустым actor — старые
// call-sites не трогаются, миграция на актора — по одному.
func LogAction(source eventlog.Source, session, action string, started time.Time, err error) {
	LogActionActor("", source, session, action, started, err)
}

// LogActionActor — audit-лог действия с субъектом. Одна
// строка на действие; текст сообщения не логируем.
// : параллельно пишет персистентное событие TypeAction в event
// log сессии (пустая session → псевдосессия _system). Actor — канонический
// субъект (owner | token:<id> | tg:<chat>:<from> | hook | system:<kind> |
// addon:<id>); пустой в Meta не пишется. Запись best-effort: ошибка аудита
// не ломает действие и не блокирует вызывающего.
func LogActionActor(actor string, source eventlog.Source, session, action string, started time.Time, err error) {
	ok := err == nil
	errText := ""
	if err != nil {
		errText = fmt.Sprintf(" error=%q", textPreview(err.Error(), 200))
	}
	actorText := ""
	if actor != "" {
		actorText = fmt.Sprintf(" actor=%q", actor)
	}
	fmt.Printf("[action] source=%s session=%q action=%s ok=%v duration_ms=%d%s%s\n",
		source, session, action, ok, time.Since(started).Milliseconds(), actorText, errText)
	lg, lerr := eventlog.Default()
	if lerr != nil {
		fmt.Printf("[action-audit] недоступен event log: %v\n", lerr)
		return
	}
	fields := eventlog.ActionFields{
		Action:     action,
		OK:         ok,
		DurationMS: time.Since(started).Milliseconds(),
		Actor:      actor,
	}
	if err != nil {
		fields.Err = textPreview(err.Error(), 200)
	}
	if _, werr := lg.AppendAction(source, session, fields); werr != nil {
		fmt.Printf("[action-audit] запись в event log: %v\n", werr)
	}
}

// textPreview — короткая однострочная выжимка (семантика main-хелпера
// eventTextPreview: переносы → пробелы, усечение рунами с «…»).
func textPreview(text string, max int) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	if max > 0 {
		r := []rune(text)
		if len(r) > max {
			return string(r[:max]) + "…"
		}
	}
	return text
}

func init() {
	// Встроенные команды живут в пакете и регистрируются сами — тот же шов,
	// которым пользуются пакеты-фичи (auth в main, extfixture в тестах).
	Register("help", "Список команд godpack (автогенерируется из реестра)", Help)
	Register("pwd", "Show project path for current session", Pwd)
}
