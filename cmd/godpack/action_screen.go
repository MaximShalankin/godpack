// action_screen.go — /screen: текущий экран tmux-панели.
// Нужен generic-сессиям: у них нет хуков/транскриптов, и это
// единственный способ увидеть ответ в Telegram.
package main

import (
	"strings"

	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

const (
	screenMaxLines = 40
	screenMaxRunes = 3200
)

func actionScreen(ctx *ActionContext, _ string) error {
	tmuxName, err := tmuxSessionFor(ctx)
	if err != nil {
		return err
	}
	screen, err := tmuxx.CapturePane(tmuxName, 0)
	if err != nil {
		return ctx.Errorf("❌ Не удалось снять экран: %v", err)
	}
	screen = strings.TrimRight(screen, "\n")
	if strings.TrimSpace(screen) == "" {
		return ctx.Errorf("❌ Экран пуст (панель не отрисована?)")
	}
	lines := strings.Split(screen, "\n")
	if len(lines) > screenMaxLines {
		lines = lines[len(lines)-screenMaxLines:]
	}
	text := strings.Join(lines, "\n")
	text = strings.ReplaceAll(text, "```", "'''")
	if r := []rune(text); len(r) > screenMaxRunes {
		text = string(r[:screenMaxRunes]) + "\n…"
	}
	ctx.Infof("🖥 %s\n```\n%s\n```", ctx.Session, text)
	return nil
}
