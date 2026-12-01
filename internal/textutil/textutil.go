// Package textutil — текстовые выжимки для событий и UI.
//
// Вынесено из internal/harness/claudecode/hooks: view-слой
// (sessionview) не должен зависеть от harness-пакета ради одной функции.
package textutil

import "strings"

// TextPreview — короткая однострочная выжимка для Text tool-события.
func TextPreview(text string, max int) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	if max > 0 {
		r := []rune(text)
		if len(r) > max {
			return string(r[:max]) + "…"
		}
	}
	return text
}
