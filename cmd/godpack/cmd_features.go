package main

// cmd_features.go — `godpack features`: строка «godpack
// features: …» в SessionStart-выводе выглядела как команда, но такой
// подкоманды не было — слово уходило в fallback отправки сообщения.
// Теперь команда есть: фичи текущего проекта с источником (project/
// global/default) по internal/features.

import (
	"fmt"
	"os"

	"github.com/MaximShalankin/godpack/internal/features"
)

func cmdFeatures(_ []string) {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "features: %v\n", err)
		os.Exit(1)
	}
	var defaults map[string]bool
	if cfg, err := loadConfigQuiet(); err == nil && cfg != nil {
		defaults = cfg.Features.Defaults
	}
	st := features.Resolve(cwd, defaults)
	fmt.Printf("Фичи проекта %s:\n", cwd)
	for _, f := range features.All() {
		mark := "✗ off"
		if st.Enabled[f.ID] {
			mark = "✓ on "
		}
		fmt.Printf("  %s  %-16s (%s) — %s\n", mark, f.ID, st.Source[f.ID], f.Title)
	}
	if len(st.Unknown) > 0 {
		fmt.Printf("  ⚠ неизвестные в проекте: %v\n", st.Unknown)
	}
	if st.ConfigError != "" {
		fmt.Printf("  ⚠️ .godpack.features.json: %s\n", st.ConfigError)
	}
}
