package answers

// card.go — единый билдер карточек вопросов (: сегодня ДВЕ
// сборки кнопок — hooks/permission.go и hooks/hooks.go — с обрезкой 64
// байт; здесь одна, транспорт-нейтральная).
//
// Card — модель вопроса; Rows рендерит сетку кнопок для каналов с
// кнопками (data-фабрика даёт каналу сгенерировать свой callback data),
// TextBody — карточку текстом для каналов без кнопок (MM, fallback):
// нумерованный список опций + «ответьте текстом: <номер или текст>».

import (
	"fmt"
	"strconv"
	"strings"
)

// Option — один вариант ответа.
type Option struct {
	Label       string
	Description string
}

// Card — карточка вопроса (ask/permission/…).
type Card struct {
	Header   string
	Question string
	// MultiSelect — чекбоксы + Submit; иначе одна кнопка на опцию.
	MultiSelect bool
	Options     []Option
	// Skip — добавить ⏭ Skip в конец.
	Skip bool

	// selected — отмеченные опции MultiSelect (снихронится через
	// WithSelection; marked читает).
	selected []int
}

// CardFromAsk — Card из AskPayload.
func CardFromAsk(p AskPayload) Card {
	c := Card{Header: p.Header, Question: p.Question, MultiSelect: p.MultiSelect}
	for i, l := range p.Labels {
		o := Option{Label: l}
		if i < len(p.Descriptions) {
			o.Description = p.Descriptions[i]
		}
		c.Options = append(c.Options, o)
	}
	return c
}

// Button — нейтральная кнопка.
type Button struct {
	Text string
	// Choice — значение выбора: индекс опции строкой, "submit" или
	// "skip"; канальный callback data строит фабрика данных.
	Choice string
	// Data — готовый callback data канала (из фабрики Rows).
	Data string
	// Checked — отмеченная опция MultiSelect (чекбокс в тексте кнопки).
	Checked bool
}

// Rows — сетка кнопок. data — фабрика callback data (например
// "ans:<id>:<choice>" для TG); nil → Choice используется как data.
func (c Card) Rows(data func(choice string) string) [][]Button {
	var rows [][]Button
	for i, opt := range c.Options {
		if opt.Label == "" {
			continue
		}
		choice := strconv.Itoa(i)
		b := Button{Text: opt.Label, Choice: choice}
		if c.MultiSelect {
			b.Text = checkbox(c.marked(i), opt.Label)
		}
		b.Checked = c.marked(i)
		d := choice
		if data != nil {
			d = data(choice)
		}
		b.Data = d
		rows = append(rows, []Button{b})
	}
	if c.MultiSelect {
		d := "submit"
		if data != nil {
			d = data("submit")
		}
		rows = append(rows, []Button{{Text: "✓ Submit", Choice: "submit", Data: d}})
	}
	if c.Skip {
		d := "skip"
		if data != nil {
			d = data("skip")
		}
		rows = append(rows, []Button{{Text: "⏭ Skip", Choice: "skip", Data: d}})
	}
	return rows
}

// TextBody — текст карточки для канала без кнопок: вопрос + нумерованный
// список опций + подсказка текстового ответа (обязательный fallback,
// ).
func (c Card) TextBody() string {
	var b strings.Builder
	if c.Header != "" {
		fmt.Fprintf(&b, "❓ %s\n\n", c.Header)
	}
	b.WriteString(c.Question)
	if len(c.Options) > 0 {
		b.WriteString("\n\n")
		for i, opt := range c.Options {
			if opt.Label == "" {
				continue
			}
			if opt.Description != "" {
				fmt.Fprintf(&b, "%d. %s — %s\n", i+1, opt.Label, opt.Description)
			} else {
				fmt.Fprintf(&b, "%d. %s\n", i+1, opt.Label)
			}
		}
		if c.MultiSelect {
			b.WriteString("\nОтветьте текстом: номера вариантов через запятую (например: 1,3).")
		} else {
			b.WriteString("\nОтветьте текстом: номер варианта или свой ответ.")
		}
	}
	return b.String()
}

// marked — отмечена ли опция MultiSelect. Отметки приходят из состояния
// вопроса (Payload.Selected), Card их не хранит — канал передаёт через
// WithSelection.
func (c Card) marked(optIdx int) bool {
	for _, v := range c.selected {
		if v == optIdx {
			return true
		}
	}
	return false
}

// WithSelection — копия карточки с отметками MultiSelect (перерисовка
// чекбоксов после toggle).
func (c Card) WithSelection(selected []int) Card {
	c.selected = append([]int{}, selected...)
	return c
}

func checkbox(on bool, label string) string {
	if on {
		return "☑ " + label
	}
	return "☐ " + label
}
