// generic_harness.go — мост между конфигом `harness.generic` и
// internal/harness/generic. Валидация — warn-only при
// загрузке; запуск сессии — ниже, в generic_session.go.
package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/MaximShalankin/godpack/internal/harness/generic"
)

// genericProfile собирает проверенный профиль из конфига. Ошибка —
// понятная пользователю: generic-сессия не стартует без ready_regex.
func genericProfile(cfg *Config) (generic.Profile, error) {
	if cfg == nil {
		return generic.Profile{}, fmt.Errorf("config недоступен")
	}
	g := cfg.Harness.Generic
	if strings.TrimSpace(g.Bin) == "" {
		return generic.Profile{}, fmt.Errorf("harness.generic.bin не задан в ~/.godpack.json")
	}
	return generic.NewProfile(g.Bin, g.Args, g.ReadyRegex, g.StartupRegex, g.StartupKeys, g.TranscriptDir)
}

// validateGenericHarnessConfig — warn-only (как interpreter/automations):
// битый профиль не валит listener, но виден в логе загрузки.
func validateGenericHarnessConfig(cfg *Config, logw io.Writer) {
	if cfg == nil {
		return
	}
	g := cfg.Harness.Generic
	if strings.TrimSpace(g.Bin) == "" && strings.TrimSpace(g.ReadyRegex) == "" &&
		len(g.Args) == 0 && len(g.StartupKeys) == 0 {
		return
	}
	if strings.TrimSpace(g.Bin) == "" {
		fmt.Fprintf(logw, "[config] WARNING: harness.generic: bin is required\n")
		return
	}
	if _, err := generic.NewProfile(g.Bin, g.Args, g.ReadyRegex, g.StartupRegex, g.StartupKeys, g.TranscriptDir); err != nil {
		fmt.Fprintf(logw, "[config] WARNING: %v\n", err)
	}
}
