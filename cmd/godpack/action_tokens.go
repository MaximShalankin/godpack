// action_tokens.go — /tokens для Telegram и web.
package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/usage"
)

func actionTokens(ctx *ActionContext, args string) error {
	window := strings.TrimSpace(args)
	if window == "" {
		window = "today"
	}
	switch window {
	case "today", "7d", "30d", "all":
	default:
		return ctx.Errorf("usage: /tokens [today|7d|30d|all]")
	}
	rep, err := usage.BuildReport(usage.Dir(), window, time.Now())
	if err != nil {
		return ctx.Errorf("tokens: %v", err)
	}
	text := usage.FormatCompact(rep, 15)
	//A: остаток дневных бюджетов (только при budgets.enabled).
	if block := budgetStatusBlock(ctx.Config, window, rep.Items); block != "" {
		text += "\n\n" + block
	}
	//: usage строится только по Claude-транскриптам; сессии
	// opencode/generic в отчёт не попадают — честная сноска, иначе цифры
	// читаются как «полный расход флота» (см. матрицу docs/harness.md).
	if names := nonClaudeSessions(ctx.Config); len(names) > 0 {
		text += "\n\nℹ️ Не учитываются (нет транскрипт-учёта): " + strings.Join(names, ", ")
	}
	ctx.Infof("%s", text)
	return nil
}

// nonClaudeSessions — имена сессий реестра не на claudecode-harness'е
// (""/"claudecode" = Claude): их расход usage-воркер не видит.
func nonClaudeSessions(cfg *Config) []string {
	if cfg == nil {
		return nil
	}
	var out []string
	for name, info := range cfg.Sessions {
		if info == nil {
			continue
		}
		switch info.Harness {
		case "", "claudecode":
		default:
			out = append(out, fmt.Sprintf("%s (%s)", name, info.Harness))
		}
	}
	sort.Strings(out)
	return out
}
