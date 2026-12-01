package telegram

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

// Precompile regexes for performance
var (
	// Match code blocks: ```optional_lang\ncode\n```
	reCodeBlock = regexp.MustCompile("(?ms)^```(\\w*)\\n?(.*?)```$")
	// Match inline code: `text`
	reInlineCode = regexp.MustCompile("`([^`]+)`")
	// Match bold: **text** or __text__ (two patterns)
	reBold1 = regexp.MustCompile(`\*\*([^\*]+)\*\*`)
	reBold2 = regexp.MustCompile(`__([^_]+)__`)
	// Match italic: _text_ or *text* (two patterns)
	reItalic1 = regexp.MustCompile(`_([^_]+)_`)
	reItalic2 = regexp.MustCompile(`\*([^*]+)\*`)
	// Match strikethrough: ~text~ or ~~text~~
	reStrikethrough = regexp.MustCompile(`~~([^~]+)~~`)
	// Match list items: - text or * text or 1. text
	reListItem = regexp.MustCompile(`(?m)^(\s*)([-*]|\d+\.)\s+(.*)$`)
	// Match headers: # or ## or ### (at start of line)
	reHeader = regexp.MustCompile(`(?m)^#{1,6}\s+(.*)$`)
	// Match links: [text](url)
	reLink = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	// Match horizontal rules: --- or *** or ___
	reHorizontalRule = regexp.MustCompile(`(?m)^\s*(---|\*\*\*|___)\s*$`)
	// Match blockquotes: > text
	reBlockquote = regexp.MustCompile(`(?m)^>\s*(.*)$`)
)

const (
	// Use Unicode Private Use Area characters (U+E000-U+F8FF) for placeholders
	// These are guaranteed not to appear in normal text
	placeholderPrefix = "\uE000"
	placeholderSuffix = "\uE001"
)

// MarkdownToTelegramHTML converts Claude's Markdown to Telegram-safe HTML
// Uses placeholder pipeline to protect code blocks from transformation
//
// Pipeline:
// 1. Extract code blocks → placeholders
// 2. Extract inline code → placeholders
// 3. Process links (BEFORE escaping HTML!)
// 4. Escape remaining text (html.EscapeString)
// 5. Apply formatting to safe text
// 6. Restore code blocks
func MarkdownToTelegramHTML(text string) string {
	var protected []string

	// Step 1: Extract code blocks (```...```)
	// Replace with placeholder to protect from escape/formatting
	text = reCodeBlock.ReplaceAllStringFunc(text, func(match string) string {
		parts := reCodeBlock.FindStringSubmatch(match)
		codeContent := ""
		if len(parts) > 2 {
			codeContent = parts[2]
		}

		// Escape HTML entities in code
		safeCode := html.EscapeString(codeContent)
		wrapped := fmt.Sprintf("<pre><code>%s</code></pre>", safeCode)

		protected = append(protected, wrapped)
		return fmt.Sprintf("%s%d%s", placeholderPrefix, len(protected)-1, placeholderSuffix)
	})

	// Step 1b: Extract inline code (`...`)
	text = reInlineCode.ReplaceAllStringFunc(text, func(match string) string {
		content := match[1 : len(match)-1] // Remove backticks

		safeContent := html.EscapeString(content)
		wrapped := fmt.Sprintf("<code>%s</code>", safeContent)

		protected = append(protected, wrapped)
		return fmt.Sprintf("%s%d%s", placeholderPrefix, len(protected)-1, placeholderSuffix)
	})

	// Step 2: Process links BEFORE HTML escaping.
	// [text](url) -> <a href="url">text</a>, но сам якорь уходит в
	// placeholder: иначе html.EscapeString на шаге 5 экранирует <a>, а
	// formatting-пассы вставляют теги внутрь URL (например, «_» в пути).
	text = reLink.ReplaceAllStringFunc(text, func(match string) string {
		parts := reLink.FindStringSubmatch(match)
		if len(parts) < 3 {
			return match
		}
		linkText := html.EscapeString(parts[1])
		linkURL := html.EscapeString(parts[2]) // Escape URL to be safe
		wrapped := fmt.Sprintf("<a href=\"%s\">%s</a>", linkURL, linkText)
		protected = append(protected, wrapped)
		return fmt.Sprintf("%s%d%s", placeholderPrefix, len(protected)-1, placeholderSuffix)
	})

	// Step 3: Remove horizontal rules
	text = reHorizontalRule.ReplaceAllString(text, "")

	// Step 4: Remove blockquote markers
	text = reBlockquote.ReplaceAllString(text, "$1")

	// Step 5: Escape ALL remaining text
	// This makes < > & safe in user text
	text = html.EscapeString(text)

	// Step 6: Apply formatting to safe text
	// Headers: # text -> **text** (Telegram has no <h1>-<h6>)
	text = reHeader.ReplaceAllString(text, "<b>$1</b>")

	// Bold: **text** or __text__ -> <b>text</b>
	text = reBold1.ReplaceAllString(text, "<b>$1</b>")
	text = reBold2.ReplaceAllString(text, "<b>$1</b>")

	// Italic: _text_ or *text* -> <i>text</i>
	// Apply italic AFTER bold to avoid conflicts
	text = reItalic1.ReplaceAllString(text, "<i>$1</i>")
	text = reItalic2.ReplaceAllString(text, "<i>$1</i>")

	// Strikethrough: ~text~ -> <s>text</s>
	text = reStrikethrough.ReplaceAllString(text, "<s>$1</s>")

	// Lists: "- item" or "* item" -> "• item", "1. item" -> "1. item"
	// For bullet lists, use visual bullet. For numbered, keep the number.
	text = reListItem.ReplaceAllStringFunc(text, func(match string) string {
		parts := reListItem.FindStringSubmatch(match)
		if len(parts) >= 4 {
			indent := parts[1]
			marker := parts[2]
			content := parts[3]
			// Check if it's a numbered list
			if regexp.MustCompile(`^\d+\.$`).MatchString(marker) {
				return indent + marker + " " + content
			}
			// Bullet list
			return indent + "• " + content
		}
		return match
	})

	// Step 7: Restore protected fragments (code blocks и ссылки)
	for i, block := range protected {
		placeholder := fmt.Sprintf("%s%d%s", placeholderPrefix, i, placeholderSuffix)
		text = strings.Replace(text, placeholder, block, 1)
	}

	// Step 8: Сделать вложенность тегов валидной для Telegram: regex-пассы
	// выше могут дать пересекающиеся теги, например
	// `**a _b** c_` -> `<b>a <i>b</b> c</i>`.
	return normalizeTelegramHTML(text)
}
