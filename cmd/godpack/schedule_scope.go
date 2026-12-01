package main

// schedule_scope.go — область видимости автоматик в /schedule
//.
//
// Telegram-топик проекта видит только свои project-автоматики и может
// их запускать/включать-выключать. Личные автоматики и ритуалы чужих
// проектов доступны только в личке (и в web UI, который owner-only).

import (
	"fmt"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// scheduleAccess — контекст вызова /schedule.
type scheduleAccess struct {
	Admin   bool   // личка или owner-only web UI: видно и можно всё
	Project string // топик проекта; "" — General/непривязанный топик
}

func scheduleAccessForContext(ctx *ActionContext) scheduleAccess {
	if ctx == nil {
		return scheduleAccess{}
	}
	if ctx.Source == eventlog.SourceUI {
		return scheduleAccess{Admin: true}
	}
	if ctx.Config != nil && ctx.ChatID == ctx.Config.ChatID {
		return scheduleAccess{Admin: true}
	}
	return scheduleAccess{Project: ctx.Session}
}

func scheduleAccessForCallback(config *Config, cb *CallbackQuery) scheduleAccess {
	if config == nil || cb == nil || cb.Message == nil {
		return scheduleAccess{}
	}
	if cb.Message.Chat.ID == config.ChatID {
		return scheduleAccess{Admin: true}
	}
	project := ""
	if cb.Message.MessageThreadID > 0 {
		project = getSessionByTopic(config, cb.Message.MessageThreadID)
	}
	return scheduleAccess{Project: project}
}

func (a scheduleAccess) visible(x Automation) bool {
	return a.Admin || automation.VisibleInProject(x, a.Project)
}

func (a scheduleAccess) manage() bool { return a.Admin }

func scheduleScopeError(x Automation) error {
	if x.Scope == config.AutomationScopeProject && x.Project != "" {
		return fmt.Errorf("🔒 Автоматика «%s» — ритуал проекта «%s»; доступна только в его топике", x.Name, x.Project)
	}
	return fmt.Errorf("🔒 Автоматика «%s» — личная; управление только в личке", x.Name)
}
