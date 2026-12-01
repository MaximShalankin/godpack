package hooks

// instance_spawn.go — PostToolUse-адаптер маркера sub-harness (
// §11.10/§12). Родительский агент пишет .godpack/spawn.request.json
// (legacy .tgtmux/ тоже принимается); hook только валидирует и кладёт
// instance.requested в outbox. Создание делает listener-воркер, чтобы не
// блокировать hook и получить ретраи/аудит.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

type instanceSpawnRequest struct {
	Reason       string `json:"reason"`
	Ref          string `json:"ref"`
	RequestID    string `json:"request_id"`
	CrossSession string `json:"cross_session"`
	Zones        struct {
		Write []string `json:"write"`
		Read  []string `json:"read"`
		Full  bool     `json:"full"`
	} `json:"zones"`
}

// handleInstanceSpawnMarker returns true when the event is a spawn-marker
// write and has been handled (or intentionally rejected).
func handleInstanceSpawnMarker(config *tconfig.Config, hd *HookData) bool {
	if hd == nil || hd.ToolName == "" {
		return false
	}
	switch hd.ToolName {
	case "Write", "Edit", "MultiEdit":
	default:
		return false
	}
	fp, _ := hd.ToolInput.Raw["file_path"].(string)
	if fp == "" {
		return false
	}
	slashPath := filepath.ToSlash(fp)
	if !strings.HasSuffix(slashPath, ".godpack/spawn.request.json") &&
		!strings.HasSuffix(slashPath, ".tgtmux/spawn.request.json") {
		return false
	}
	if !filepath.IsAbs(fp) {
		fp = filepath.Join(hd.Cwd, fp)
	}

	sessionName, topicID, found := resolveSession(config, hd.Cwd)
	if !found || sessionName == "" {
		logDebug("instance-spawn: no session for cwd=%s", hd.Cwd)
		return true
	}
	reject := func(msg string) bool {
		logDebug("instance-spawn: %s", msg)
		if config.GroupID != 0 && topicID != 0 {
			_ = NotifyAsync(config, config.GroupID, topicID, "❌ spawn: "+msg, "")
		}
		return true
	}
	if strings.Contains(sessionName, "--") {
		return reject("дочерний экземпляр не может создавать детей (один уровень)")
	}

	data, err := os.ReadFile(fp)
	if err != nil {
		return reject(fmt.Sprintf("маркер не прочитан: %v", err))
	}
	var req instanceSpawnRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return reject(fmt.Sprintf("маркер не JSON: %v", err))
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
		return reject("нужно поле reason")
	}
	if len(req.Zones.Write) == 0 && config.InstanceMode() != "open" {
		return reject("нужно zones.write (guarded mode)")
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		ref = "HEAD"
	}
	if req.RequestID == "" {
		// Идемпотентность на случай, если маркер не удалось удалить:
		// повторная обработка того же файла (mtime) не создаст дубль.
		if fi, err := os.Stat(fp); err == nil {
			req.RequestID = fmt.Sprintf("hook-%s-%d", sessionName, fi.ModTime().UnixNano())
		}
	}
	parentPath := hd.Cwd
	if p := config.Sessions[sessionName]; p != nil && p.Path != "" {
		parentPath = p.Path
	}
	root, err := instanceGitRoot(parentPath)
	if err != nil {
		return reject(fmt.Sprintf("cwd не git-репозиторий: %v", err))
	}
	project := filepath.Base(root)
	if strings.Contains(project, "--") {
		return reject("spawn разрешён только из mother-репозитория")
	}

	cross := req.CrossSession
	if cross == "" {
		cross = config.InstanceCrossSession()
	}
	cross = instances.NormalizeCrossSession(cross)
	svc := instances.NewService(paths.Home())
	id, err := svc.Request(instances.Request{
		Project:       project,
		ProjectPath:   root,
		Actor:         "hook",
		Reason:        req.Reason,
		Ref:           ref,
		RequestID:     req.RequestID,
		ParentSession: sessionName,
		ParentPath:    parentPath,
		Zones:         instances.Zones{Write: req.Zones.Write, Read: req.Zones.Read, Full: req.Zones.Full, CrossSession: cross},
		CrossSession:  cross,
	})
	if err != nil {
		return reject(fmt.Sprintf("outbox: %v", err))
	}
	if err := os.Remove(fp); err != nil {
		logDebug("instance-spawn: remove marker: %v", err)
	}
	logDebug("instance-spawn: queued %s/%s reason=%q", project, id, req.Reason)
	if config.GroupID != 0 && topicID != 0 {
		_ = NotifyAsync(config, config.GroupID, topicID,
			fmt.Sprintf("📦 instance %s queued: %s", id, req.Reason), "")
	}
	return true
}

type instanceManifest struct {
	Project       string `json:"project"`
	Instance      string `json:"instance"`
	Session       string `json:"session"`
	Branch        string `json:"branch"`
	Cwd           string `json:"cwd"`
	ParentSession string `json:"parent_session"`
	Task          string `json:"task"`
	Reason        string `json:"reason"`
}

// instanceSessionLines — контекст ребёнка для SessionStart-хука. Печатается
// в stdout, поэтому агент видит его при каждом старте/рестарте, без ручного
// первого сообщения.
func instanceSessionLines(cwd string) []string {
	if cwd == "" {
		return nil
	}
	data, err := instances.ReadManifest(cwd)
	if err != nil {
		return nil
	}
	var m instanceManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return []string{"## Sub-harness", "⚠️ " + instances.ManifestName + " битый: " + err.Error()}
	}
	if m.Session == "" && m.Instance == "" {
		return nil
	}
	task := strings.TrimSpace(m.Task)
	if task == "" {
		task = strings.TrimSpace(m.Reason)
	}
	lines := []string{
		"## Sub-harness",
		fmt.Sprintf("instance %s of %s; branch %s; parent %s.", m.Session, m.Project, m.Branch, m.ParentSession),
	}
	if task != "" {
		lines = append(lines, "task: "+task)
	} else {
		lines = append(lines, "task: НЕ ЗАДАНА — уточни у parent/пользователя")
	}
	if m.Cwd != "" {
		lines = append(lines, "worktree: "+m.Cwd)
		if instanceFileExists(filepath.Join(m.Cwd, "uv.lock")) || instanceFileExists(filepath.Join(m.Cwd, "requirements.txt")) {
			if !instanceFileExists(filepath.Join(m.Cwd, ".venv")) {
				lines = append(lines, "env: .venv отсутствует — настрой окружение по README/CLAUDE.md")
			}
		}
	}
	lines = append(lines, "rules: пиши только в свою write-зону claim; не создавай дочерних экземпляров; коммиты вне зоны блокируются; при завершении — итог в topic.")
	return lines
}

func instanceFileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// instanceClaimsLines — активные claims репозитория для SessionStart.
func instanceClaimsLines(cwd string) []string {
	root, err := instanceGitRoot(cwd)
	if err != nil {
		return nil
	}
	active, err := instances.NewClaimStore(root).Active()
	if err != nil || len(active) == 0 {
		return nil
	}
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	lines := []string{"## Instance claims"}
	for _, id := range ids {
		c := active[id]
		lines = append(lines, fmt.Sprintf("- %s [%s]: write=%s read=%s local=%s",
			c.Instance, c.Status, strings.Join(c.Zones.Write, ","), strings.Join(c.Zones.Read, ","),
			strings.Join(c.Zones.Local, ",")))
	}
	return lines
}

func instanceGitRoot(dir string) (string, error) {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
