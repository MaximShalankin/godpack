package main

// pins_git_hook.go — продюсер in.git.hook: pre-commit и
// pre-merge-commit инстансов. Best-effort: git не блокируется
// недоступным listener'ом (emitHookPin — 300 мс, fail-open).

import (
	"path/filepath"

	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

// emitGitHookPin публикует событие git-хука. Сессия — по cwd worktree
// (child/mother), fallback — имя каталога репозитория.
func emitGitHookPin(cfg *Config, root, kind string, extra map[string]any) {
	if cfg == nil || !cfg.PinsEnabled() || root == "" {
		return
	}
	session := ""
	if name, _, ok := sessions.FindByCwd(cfg, root); ok {
		session = name
	}
	if session == "" {
		session = filepath.Base(root)
	}
	payload := map[string]any{"hook": kind, "repo": filepath.Base(root)}
	for k, v := range extra {
		payload[k] = v
	}
	emitHookPin(cfg, hooks.PinEvent{
		Pin: "in.git.hook", Session: session, Source: "git", Payload: payload,
	})
}
