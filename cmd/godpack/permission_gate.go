package main

// permission_gate.go — gated-режим: применение ответов на
// разрешения из Telegram/web, клавиши в панель, событие в event log.
//
// Pending-store постоянный: ответ может прийти через час/сутки и после
// рестарта listener'а. Первый ответ побеждает (lock в store).

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

// permissionPendingDirGlobal — ~/.godpack/permissions/pending.
func permissionPendingDirGlobal() string {
	return filepath.Join(paths.Home(), ".godpack", "permissions", "pending")
}

// permissionPendingStoreForSession — store своей сессии: container-хук
// пишет pending в per-session gp-home.
func permissionPendingStoreForSession(session string) *permissions.PendingStore {
	if containerSessionInfo(session) != nil {
		_, gpHome, _ := container.SessionDirs(paths.Home(), session)
		return permissions.NewPendingStore(filepath.Join(gpHome, ".godpack", "permissions", "pending"))
	}
	return permissions.NewPendingStore(permissionPendingDirGlobal())
}

// permissionPendingStores — глобальный стор + сторы всех container-сессий.
func permissionPendingStores() []*permissions.PendingStore {
	stores := []*permissions.PendingStore{permissions.NewPendingStore(permissionPendingDirGlobal())}
	cfg := currentConfig()
	if cfg == nil {
		return stores
	}
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		stores = append(stores, permissionPendingStoreForSession(name))
	}
	return stores
}

// findPermissionPending — pending по ID в любом сторе (кнопки Telegram/web
// не несут session, только id).
func findPermissionPending(id string) (*permissions.PendingStore, permissions.Pending, error) {
	var lastErr error = permissions.ErrPendingNotFound
	for _, store := range permissionPendingStores() {
		p, err := store.Get(id)
		if err == nil {
			return store, p, nil
		}
		lastErr = err
	}
	return nil, permissions.Pending{}, lastErr
}

// permissionStoreByID — стор, где лежит pending ("" store при ошибке).
func permissionStoreByID(id string) *permissions.PendingStore {
	store, _, err := findPermissionPending(id)
	if err != nil {
		return nil
	}
	return store
}

// permissionAllowKey / permissionDenyKey — клавиши обычного диалога
// Claude Code. Переопределяются env для spike/нестандартного CLI.
func permissionAllowKey() string {
	if v := strings.TrimSpace(os.Getenv("GODPACK_PERMISSION_ALLOW_KEY")); v != "" {
		return v
	}
	return "1"
}

func permissionDenyKey() string {
	if v := strings.TrimSpace(os.Getenv("GODPACK_PERMISSION_DENY_KEY")); v != "" {
		return v
	}
	// Live-проверка 2026-11-10: в диалоге Claude Code
	// 1 Yes · 2 always allow · 3 auto mode · 4 No
	// «3» включает auto mode, а не запрет — deny обязан быть 4.
	return "4"
}

// answerPermissionRequest — единая точка ответа (Telegram/web/pane).
// Возвращает pending и сентинельную ошибку: ErrPendingStale (нужно
// подтверждение), ErrPendingClosed (уже ответили), ErrPendingExpired
// (панель исчезла), ErrPendingNotFound.
func answerPermissionRequest(id, decision, by string) (permissions.Pending, error) {
	store, p, err := findPermissionPending(id)
	if err != nil {
		return p, err
	}
	if p.Status != permissions.PendingPending {
		return p, permissions.ErrPendingClosed
	}
	tmuxName := hooks.ResolveTmuxSessionName(p.Session, p.Cwd)
	if !tmuxx.SessionExists(tmuxName) {
		closed, _ := store.MarkExpired(id)
		return closed, permissions.ErrPendingExpired
	}
	started := time.Now()
	p, err = store.MarkAnswered(id, decision, by)
	if err != nil {
		return p, err
	}
	if p.Status == permissions.PendingAnswered {
		key := permissionAllowKey()
		if decision == "deny" {
			key = permissionDenyKey()
		}
		if err := tmuxx.SendKeys(tmuxName, key); err != nil {
			logDebug("permission: keys %s → %s: %v", p.ID, tmuxName, err)
			return p, err
		}
		// Карточка в Telegram закрывается при ответе из ЛЮБОГО канала
		// (web/telegram), иначе кнопки остаются и «не актуальны» при
		// повторном нажатии (live, 2026-11-10).
		if cfg := currentConfig(); cfg != nil && p.MessageID != 0 {
			label := "✅ Разрешено"
			if decision == "deny" {
				label = "⛔ Запрещено"
			}
			editPermissionCard(cfg, p, label)
		}
	}
	logPermissionDecision(p, decision, by, started)
	return p, nil
}

func logPermissionDecision(p permissions.Pending, decision, by string, started time.Time) {
	src := eventlog.SourceUI
	switch by {
	case "telegram":
		src = eventlog.SourceTelegram
	case "pane":
		src = eventlog.SourceHook
	}
	actions.LogAction(src, p.Session, "permission:"+decision, started, nil)
	appendSessionEvent(p.Session, eventlog.Event{
		Source: src, Type: eventlog.TypeSystem, Role: eventlog.RoleSystem,
		Text: "permission " + decision + ": " + p.Tool,
		Meta: map[string]any{
			"kind": "permission_decision", "id": p.ID,
			"decision": decision, "by": by, "tool": p.Tool,
		},
	})
}

// handlePermissionCallback — кнопки perm:allow:<id> / perm:deny:<id>.
func handlePermissionCallback(config *Config, cb *CallbackQuery) {
	parts := strings.SplitN(strings.TrimPrefix(cb.Data, "perm:"), ":", 2)
	if len(parts) != 2 {
		return
	}
	decision, id := parts[0], parts[1]
	if decision != "allow" && decision != "deny" {
		return
	}
	p, err := answerPermissionRequest(id, decision, "telegram")
	switch {
	case err == nil:
		// Карточку редактирует answerPermissionRequest (единый путь для
		// web/telegram); здесь только подтверждаем callback.
	case errors.Is(err, permissions.ErrPendingStale):
		if cb.Message != nil {
			text := cb.Message.Text
			if !strings.Contains(text, "Запрос устарел") {
				text += "\n\n⚠️ Запрос устарел. Нажмите кнопку ещё раз для подтверждения."
				_ = editMessage(config, cb.Message.Chat.ID, int64(cb.Message.MessageID),
					cb.Message.MessageThreadID, text)
			}
		}
	case errors.Is(err, permissions.ErrPendingExpired), errors.Is(err, permissions.ErrPendingNotFound):
		if cb.Message != nil {
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
				cb.Message.Text+"\n\n⌛ Запрос больше не актуален")
		}
	case errors.Is(err, permissions.ErrPendingClosed):
		if cb.Message != nil {
			label := "⏹ Уже закрыт"
			if p.Decision != "" {
				label += " (" + p.Decision + ")"
			}
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
				cb.Message.Text+"\n\n"+label)
		}
	default:
		logDebug("permission: answer %s: %v", id, err)
		if cb.Message != nil {
			_ = editMessage(config, cb.Message.Chat.ID, int64(cb.Message.MessageID),
				cb.Message.MessageThreadID, cb.Message.Text+"\n\n⚠️ Не удалось: "+err.Error())
		}
	}
}
