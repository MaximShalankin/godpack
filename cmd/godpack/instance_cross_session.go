package main

// instance_cross_session.go — политика Claude Code cross-session messaging
// для sub-harness. Источник истины для запуска — manifest
// экземпляра в worktree; у mother манифеста нет, поэтому parent не
// ограничивается. Legacy-ребёнок без поля считается off (безопасный
// дефолт).

import (
	"encoding/json"
	"path/filepath"

	"github.com/MaximShalankin/godpack/internal/instances"
)

type instanceManifest struct {
	CrossSession string `json:"cross_session"`
}

// instanceCrossSessionForCwd возвращает on для обычного проекта и
// off/inbound/on для worktree экземпляра.
func instanceCrossSessionForCwd(cwd string) string {
	for d := filepath.Clean(cwd); ; {
		data, err := instances.ReadManifest(d)
		if err == nil {
			var m instanceManifest
			if json.Unmarshal(data, &m) != nil {
				return instances.CrossSessionOff
			}
			if m.CrossSession == "" {
				return instances.CrossSessionOff
			}
			return instances.NormalizeCrossSession(m.CrossSession)
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	return instances.CrossSessionOn
}
