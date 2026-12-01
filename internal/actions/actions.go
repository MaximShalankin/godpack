// Package actions — публичный шов команд godpack (/Р4.2):
// типы действия и реестр, в который пакеты-фичи регистрируют свои
// slash-команды из init(). Реестр глобальный (команды — свойство бинаря,
// а не экземпляра listener'а), поэтому дубль имени — паника на старте.
package actions

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// Button — кнопка интерактивного сообщения (данные, без привязки к каналу).
type Button struct {
	Text string `json:"text"`
	Data string `json:"data"` // callback data
}

// KeyboardIO — опциональная возможность IO: отправить сообщение с кнопками.
// Telegram-адаптер реализует; web/прочие могут не реализовывать — тогда
// Context.Keyboardf отправит текст без кнопок.
type KeyboardIO interface {
	Keyboard(text string, buttons [][]Button)
}

// IO — то, чем действие разговаривает с пользователем. Telegram-адаптер
// отправляет сообщения/редактирует их; web-адаптер пишет job и отдаёт JSON.
type IO interface {
	Info(text string)
	InfoToTopic(topicID int64, text string)
	Error(text string)
	StartProgress(text string) string
	UpdateProgress(id, text string, done bool)
	Attachment(kind, path, caption string) error
}

// Context — окружение одного вызова команды.
type Context struct {
	Config *config.Config
	// LiveConfig — указатель listener'а (только Telegram). Для /toggle и
	// /interp действия обновляют его in-memory, чтобы worker'ы видели
	// изменение без рестарта; web работает с копией с диска.
	LiveConfig *config.Config
	Session    string
	Source     eventlog.Source
	ChatID     int64
	ThreadID   int64
	IO         IO
	// Actor — канонический субъект действия:
	// owner | token:<id> | tg:<chat>:<from> | hook | system:<kind> |
	// addon:<id>. Хендлерам обычно не нужен — его проставляет адаптер
	// канала, чтобы audit-строка несла субъекта.
	Actor string
}

// Keyboardf — сообщение с кнопками, если IO это умеет; иначе текст.
// Возвращает true, если кнопки поддержаны.
func (c *Context) Keyboardf(text string, buttons [][]Button) bool {
	if c == nil || c.IO == nil {
		return false
	}
	if k, ok := c.IO.(KeyboardIO); ok {
		k.Keyboard(text, buttons)
		return true
	}
	c.IO.Info(text)
	return false
}

// Infof — сообщение пользователю (nil-безопасно).
func (c *Context) Infof(format string, args ...any) {
	if c != nil && c.IO != nil {
		c.IO.Info(fmt.Sprintf(format, args...))
	}
}

// Errorf — сообщение об ошибке пользователю + возврат ошибки для
// вызывающего слоя (nil-безопасно).
func (c *Context) Errorf(format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if c != nil && c.IO != nil {
		c.IO.Error(msg)
	}
	return fmt.Errorf("%s", msg)
}

// InfoToTopicf — сообщение в конкретный топик (не в текущий чат).
func (c *Context) InfoToTopicf(topicID int64, format string, args ...any) {
	if c != nil && c.IO != nil {
		c.IO.InfoToTopic(topicID, fmt.Sprintf(format, args...))
	}
}

// Handler — обработчик команды.
type Handler func(ctx *Context, args string) error

// Spec — команда для реестра: имя, описание (для /help и меню Telegram)
// и обработчик.
type Spec struct {
	Name        string
	Description string
	Handler     Handler
}

var (
	mu  sync.RWMutex
	reg = map[string]Spec{}
)

// Register регистрирует slash-команду. Фичи вызывают его из своего init();
// остальному коду достаточно импортировать пакет-фичу. Дубль имени —
// паника на старте: конфликт вайринга, а не рантайм-сюрприз.
func Register(name, description string, h Handler) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || h == nil {
		panic("actions: empty name or nil handler")
	}
	mu.Lock()
	defer mu.Unlock()
	if _, dup := reg[name]; dup {
		panic(fmt.Sprintf("actions: duplicate command %q", name))
	}
	reg[name] = Spec{Name: name, Description: description, Handler: h}
}

// Lookup возвращает команду по имени (регистронезависимо).
func Lookup(name string) (Spec, bool) {
	mu.RLock()
	defer mu.RUnlock()
	spec, ok := reg[strings.ToLower(strings.TrimSpace(name))]
	return spec, ok
}

// Known — зарегистрирована ли команда («это наша команда?» в диспетчерах).
func Known(name string) bool {
	_, ok := Lookup(name)
	return ok
}

// List — снапшот спецификаций, отсортированный по имени (для /help, меню
// Telegram и инспекторов).
func List() []Spec {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Spec, 0, len(reg))
	for _, s := range reg {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
