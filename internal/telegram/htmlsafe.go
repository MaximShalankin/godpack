package telegram

// htmlsafe.go — валидный Telegram HTML (срез 2):
// - normalizeTelegramHTML делает вложенность тегов корректной
// (regex-конвертер умеет выдавать пересекающиеся теги);
// - splitHTMLMessage режет HTML на части, закрывая открытые теги в
// конце части и переоткрывая их в следующей, — тег не рвётся границей.

import "strings"

// allowedHTMLTags — теги, которые генерирует MarkdownToTelegramHTML.
var allowedHTMLTags = map[string]bool{
	"b": true, "i": true, "s": true, "code": true, "pre": true, "a": true,
}

type htmlOpenTag struct {
	name string
	full string // полный opening tag (с атрибутами), чтобы переоткрыть
}

// parseHTMLTag разбирает тег; ok=false для не-тегов и неизвестных тегов.
func parseHTMLTag(tag string) (name string, closing, ok bool) {
	if len(tag) < 3 || tag[0] != '<' || tag[len(tag)-1] != '>' {
		return "", false, false
	}
	inner := tag[1 : len(tag)-1]
	if strings.HasPrefix(inner, "/") {
		closing = true
		inner = inner[1:]
	}
	if i := strings.IndexAny(inner, " \t\n"); i >= 0 {
		inner = inner[:i]
	}
	name = strings.ToLower(inner)
	if !allowedHTMLTags[name] {
		return "", false, false
	}
	return name, closing, true
}

// normalizeTelegramHTML перестраивает теги так, чтобы они корректно
// вкладывались: при закрытии внешнего тега внутренние закрываются и
// переоткрываются после него; непарные закрывающие теги отбрасываются;
// незакрытые в конце — закрываются.
func normalizeTelegramHTML(s string) string {
	matches := htmlTagRE.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	var stack []htmlOpenTag
	last := 0

	for _, m := range matches {
		b.WriteString(s[last:m[0]])
		last = m[1]
		tag := s[m[0]:m[1]]
		name, closing, ok := parseHTMLTag(tag)
		if !ok {
			b.WriteString(tag)
			continue
		}
		if !closing {
			stack = append(stack, htmlOpenTag{name: name, full: tag})
			b.WriteString(tag)
			continue
		}
		idx := -1
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].name == name {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue // висячий closing — отбрасываем
		}
		// Закрываем всё, что выше найденного тега.
		for i := len(stack) - 1; i > idx; i-- {
			b.WriteString("</" + stack[i].name + ">")
		}
		b.WriteString("</" + name + ">")
		reopen := append([]htmlOpenTag(nil), stack[idx+1:]...)
		stack = stack[:idx]
		for _, t := range reopen {
			b.WriteString(t.full)
			stack = append(stack, t)
		}
	}

	b.WriteString(s[last:])
	for i := len(stack) - 1; i >= 0; i-- {
		b.WriteString("</" + stack[i].name + ">")
	}
	return b.String()
}

// insideHTMLTag — позиция pos попадает внутрь незакрытого тега.
func insideHTMLTag(s string, pos int) bool {
	if pos <= 0 || pos > len(s) {
		return false
	}
	prefix := s[:pos]
	lt := strings.LastIndex(prefix, "<")
	if lt < 0 {
		return false
	}
	return lt > strings.LastIndex(prefix, ">")
}

// trimToTagBoundary отодвигает границу назад, если она попала внутрь тега.
func trimToTagBoundary(s string, limit int) int {
	for limit > 0 && insideHTMLTag(s, limit) {
		lt := strings.LastIndex(s[:limit], "<")
		if lt <= 0 {
			return limit
		}
		limit = lt
	}
	return limit
}

// chooseHTMLSplitPoint ищет newline/space до limit, не попадая внутрь
// тега (пробелы бывают в атрибутах ссылок).
func chooseHTMLSplitPoint(s string, limit, maxLen int) int {
	idx := strings.LastIndex(s[:limit], "\n")
	for idx >= 0 && insideHTMLTag(s, idx) {
		idx = strings.LastIndex(s[:idx], "\n")
	}
	if idx >= 0 && telegramTextLen(s[:idx+1]) > maxLen/2 {
		return idx + 1
	}

	idx = strings.LastIndex(s[:limit], " ")
	for idx >= 0 && insideHTMLTag(s, idx) {
		idx = strings.LastIndex(s[:idx], " ")
	}
	if idx >= 0 && telegramTextLen(s[:idx+1]) > maxLen/2 {
		return idx + 1
	}
	return limit
}

// openHTMLTags — стек открытых тегов в префиксе (с учётом вложенности).
func openHTMLTags(prefix string) []htmlOpenTag {
	var stack []htmlOpenTag
	for _, m := range htmlTagRE.FindAllStringIndex(prefix, -1) {
		tag := prefix[m[0]:m[1]]
		name, closing, ok := parseHTMLTag(tag)
		if !ok {
			continue
		}
		if !closing {
			stack = append(stack, htmlOpenTag{name: name, full: tag})
			continue
		}
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].name == name {
				stack = stack[:i]
				break
			}
		}
	}
	return stack
}

func closeHTMLTags(stack []htmlOpenTag) string {
	var b strings.Builder
	for i := len(stack) - 1; i >= 0; i-- {
		b.WriteString("</" + stack[i].name + ">")
	}
	return b.String()
}

func reopenHTMLTags(stack []htmlOpenTag) string {
	var b strings.Builder
	for _, t := range stack {
		b.WriteString(t.full)
	}
	return b.String()
}

// splitHTMLMessage режет уже нормализованный HTML на части по UTF-16
// units, не разрывая теги. Открытые на границе теги закрываются в конце
// части и переоткрываются в начале следующей.
func splitHTMLMessage(text string, maxLen int) []string {
	if telegramTextLen(text) <= maxLen {
		return []string{text}
	}

	var messages []string
	remaining := text
	for telegramTextLen(remaining) > maxLen {
		limit := utf16ByteLimit(remaining, maxLen)
		limit = trimToTagBoundary(remaining, limit)
		if limit <= 0 {
			// Тег длиннее бюджета — быть не должно; режем по units.
			limit = utf16ByteLimit(remaining, maxLen)
		}
		splitAt := chooseHTMLSplitPoint(remaining, limit, maxLen)
		stack := openHTMLTags(remaining[:splitAt])
		body := strings.TrimRight(remaining[:splitAt], " \n")
		messages = append(messages, body+closeHTMLTags(stack))
		remaining = reopenHTMLTags(stack) + remaining[splitAt:]
	}
	if remaining != "" {
		messages = append(messages, remaining)
	}
	return messages
}
