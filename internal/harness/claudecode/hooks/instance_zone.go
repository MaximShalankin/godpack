package hooks

// instance_zone.go — PreToolUse-гейт контракта экземпляров:
// запись в проект разрешена только внутри write-зон claim’а. Bash-записи
// ловятся отдельным commit-гейтом (следующая порция).

import (
	"fmt"
	"path/filepath"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
)

// assessInstanceZoneGate — Assess-часть гейта write-зон (расщепление
// ): чистый вердикт поверх instanceZoneVerdict; применение —
// единый pre-tool pipeline (deny → exit 2 до записи tool-событий).
func assessInstanceZoneGate(cfg *tconfig.Config, hd *HookData, sessionName string) *gateVerdict {
	if ok, msg := instanceZoneVerdict(cfg, hd, sessionName); !ok {
		return &gateVerdict{Gate: "instance-zone", Verdict: "deny", Reason: "[instance-zone] DENY: " + msg}
	}
	return nil
}

// instanceZoneVerdict — чистая проверка для тестов. true = пропустить.
func instanceZoneVerdict(cfg *tconfig.Config, hd *HookData, sessionName string) (bool, string) {
	if cfg != nil && cfg.InstanceMode() == "open" {
		return true, "" // open: full-write, advisory claim
	}
	if hd == nil || hd.HookEventName != "PreToolUse" {
		return true, ""
	}
	if !strings.Contains(sessionName, "--") {
		return true, "" // mother/legacy — не наш контракт
	}
	switch hd.ToolName {
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
	default:
		return true, ""
	}
	fp, _ := hd.ToolInput.Raw["file_path"].(string)
	if fp == "" {
		return true, ""
	}
	if !filepath.IsAbs(fp) {
		fp = filepath.Join(hd.Cwd, fp)
	}
	root, err := instanceGitRoot(hd.Cwd)
	if err != nil {
		return true, "" // вне git — нечего проверять
	}
	store := instances.NewClaimStore(root)
	claim, ok, err := store.Get(sessionName)
	if err != nil || !ok {
		return true, "" // legacy-ребёнок без claim: не блокируем миграцию
	}
	if claim.Status != instances.ClaimActive && claim.Status != instances.ClaimFinishing {
		return false, fmt.Sprintf("instance %s is %s; writes are disabled", claim.Instance, claim.Status)
	}
	worktree := claim.Worktree
	if worktree == "" {
		worktree = root
	}
	rel, err := filepath.Rel(worktree, fp)
	if err != nil || strings.HasPrefix(rel, "..") {
		return true, "" // вне worktree (например /tmp) — не проектный файл
	}
	rel = filepath.ToSlash(rel)
	if err := instances.ValidatePath(claim, rel); err != nil {
		return false, fmt.Sprintf("instance %s: path %q outside write zone %v; update claim via parent (contract v1)",
			claim.Instance, rel, claim.Zones.Write)
	}
	active, err := store.Active()
	if err == nil {
		for id, other := range active {
			if id == sessionName || (other.Status != instances.ClaimActive && other.Status != instances.ClaimFinishing) {
				continue
			}
			for _, z := range other.Zones.Write {
				if instances.ZoneContains(z, rel) {
					return false, fmt.Sprintf("instance %s: path %q is in write zone of %s; coordinate via parent",
						claim.Instance, rel, other.Instance)
				}
			}
		}
	}
	return true, ""
}
