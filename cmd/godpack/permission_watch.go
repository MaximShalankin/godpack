package main

// permission_watch.go — детект ответа прямо в панели:
// если диалог разрешения исчез, а pending ещё открыт, считаем, что
// владелец ответил в tmux; карточка в Telegram закрывается. Если панель
// исчезла — запрос помечается expired.
//
// Эвристика: несколько тиков подряд в панели нет маркеров диалога. Это
// страховка от «карточка осталась висеть»; основной путь — ответ из
// TG/web. Маркеры уточняются spike'ом.

import (
	"fmt"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

const (
	permissionWatchInterval = 5 * time.Second
	permissionWatchMisses   = 5 // ~25 с без диалога → ответ в панели
	permissionWatchGrace    = 10 * time.Second
	permissionRemindAfter   = 10 * time.Minute // мягкое напоминание
)

func startPermissionWatcher() {
	go func() {
		ticker := time.NewTicker(permissionWatchInterval)
		defer ticker.Stop()
		misses := map[string]int{}
		for range ticker.C {
			watchPendingPermissions(misses)
		}
	}()
}

// watchPendingPermissions — один тик; misses переживает тики.
func watchPendingPermissions(misses map[string]int) {
	var list []permissions.Pending
	for _, store := range permissionPendingStores() {
		l, err := store.ListAll()
		if err != nil {
			continue
		}
		list = append(list, l...)
	}
	cfg := currentConfig()
	live := make(map[string]bool, len(list))
	for _, p := range list {
		if p.Status != permissions.PendingPending {
			continue
		}
		live[p.ID] = true
		if time.Since(p.CreatedAt) < permissionWatchGrace {
			continue
		}
		// Мягкое напоминание: запрос висит >10 мин и ещё не напоминали.
		if p.RemindedAt == nil && time.Since(p.CreatedAt) > permissionRemindAfter {
			if cfg != nil && cfg.GroupID != 0 {
				text := fmt.Sprintf("⏰ Разрешение %s для %s ждёт ответа уже %s",
					p.Tool, p.Session, ageLabel(time.Since(p.CreatedAt)))
				if err := sendNotify(cfg, cfg.GroupID, p.TopicID, text); err != nil {
					logDebug("permission: remind %s: %v", p.ID, err)
				}
			}
			if store := permissionStoreByID(p.ID); store != nil {
				if _, err := store.MarkReminded(p.ID); err != nil {
					logDebug("permission: mark reminded %s: %v", p.ID, err)
				}
			}
		}
		tmuxName := hooks.ResolveTmuxSessionName(p.Session, p.Cwd)
		if !tmuxx.SessionExists(tmuxName) {
			if store := permissionStoreByID(p.ID); store != nil {
				if _, err := store.MarkExpired(p.ID); err == nil {
					editPermissionCard(cfg, p, "⌛ Запрос больше не актуален")
				}
			}
			continue
		}
		// Только видимая область: диалог должен быть на экране; история
		// (scrollback) содержит старые диалоги и дала бы ложные «ещё тут».
		content, err := tmuxx.CapturePane(tmuxName, 0)
		if err != nil {
			continue
		}
		if permissionDialogVisible(content) {
			misses[p.ID] = 0
			continue
		}
		misses[p.ID]++
		if misses[p.ID] < permissionWatchMisses {
			continue
		}
		store := permissionStoreByID(p.ID)
		if store == nil {
			continue
		}
		if closed, err := store.MarkAnsweredByPane(p.ID); err == nil {
			logDebug("permission: %s отвечен в панели (%s)", p.ID, p.Session)
			appendSessionEvent(p.Session, eventlog.Event{
				Source: eventlog.SourceTmux, Type: eventlog.TypeSystem, Role: eventlog.RoleSystem,
				Text: "permission answered in pane: " + p.Tool,
				Meta: map[string]any{
					"kind": "permission_decision", "id": p.ID,
					"decision": "pane", "by": "pane", "tool": p.Tool,
				},
			})
			editPermissionCard(cfg, closed, "✅ Ответ дан в панели")
		}
	}
	for id := range misses {
		if !live[id] {
			delete(misses, id)
		}
	}
}

func editPermissionCard(cfg *Config, p permissions.Pending, label string) {
	if cfg == nil || p.MessageID == 0 || cfg.GroupID == 0 {
		return
	}
	editMessageRemoveKeyboard(cfg, cfg.GroupID, int(p.MessageID),
		"🔐 Разрешение: "+p.Tool+"\n"+p.Session+"\n\n"+label)
}

// ageLabel — человеческий возраст запроса для напоминания.
func ageLabel(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d с", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d мин", int(d.Minutes()))
	default:
		return fmt.Sprintf("%d ч", int(d.Hours()))
	}
}

// permissionDialogVisible — маркеры диалога разрешения Claude Code.
// Только текст диалога: имя инструмента (Bash) остаётся в видимой
// истории и после ответа — из-за него watcher никогда не закрывал
// карточку (live, 2026-11-10).
func permissionDialogVisible(content string) bool {
	lower := strings.ToLower(content)
	for _, needle := range []string{
		"do you want to proceed",
		"do you want to allow",
		"yes, allow",
		"no, and tell claude",
		"allow this",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
