package main

// cmd_migrate.go — one-time перенос legacy tgtmux-состояния в godpack-пути
//. Копирование, не перемещение: старые файлы остаются,
// повторный запуск идемпотентен (существующие цели пропускаются).

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
)

type migrateItem struct {
	old    string
	new    string
	dir    bool
	config bool // JSON config: merge when the target already exists
}

func legacyMigrationItems(root string) []migrateItem {
	file := func(oldName, newName string) migrateItem {
		return migrateItem{old: filepath.Join(root, oldName), new: filepath.Join(root, newName)}
	}
	config := func(oldName, newName string) migrateItem {
		return migrateItem{old: filepath.Join(root, oldName), new: filepath.Join(root, newName), config: true}
	}
	dir := func(oldName, newName string) migrateItem {
		return migrateItem{old: filepath.Join(root, oldName), new: filepath.Join(root, newName), dir: true}
	}
	return []migrateItem{
		config(".tgtmux.json", ".godpack.json"),
		file(".tgtmux-inbox-state.json", ".godpack-inbox-state.json"),
		file(".tgtmux-automation-state.json", ".godpack-automation-state.json"),
		file(".tgtmux-status.json", ".godpack-status.json"),
		dir(".tgtmux-logs", ".godpack-logs"),
		dir(".tgtmux-outbox", ".godpack-outbox"),
		dir(".tgtmux-addons", ".godpack-addons"),
		dir(".tgtmux-instances", ".godpack-instances"),
	}
}

// migrateOptions controls a migrate run.
type migrateOptions struct {
	dryRun       bool
	preferLegacy bool // field conflicts: legacy value wins over the target
	configOnly   bool // only merge .tgtmux.json into .godpack.json
}

func cmdMigrate(args []string) {
	var opt migrateOptions
	for _, arg := range args {
		switch arg {
		case "--help", "-h", "help":
			fmt.Println("Usage: godpack migrate [--dry-run] [--prefer-legacy] [--config-only]")
			fmt.Println("  Copies legacy tgtmux config/state into godpack paths; originals are kept.")
			fmt.Println("  If ~/.godpack.json already exists, sessions from the legacy config are merged")
			fmt.Println("  in (target entries win on conflicts unless --prefer-legacy is given).")
			fmt.Println("  --config-only merges just the config, without copying logs/outbox/state dirs.")
			return
		case "--dry-run":
			opt.dryRun = true
		case "--prefer-legacy":
			opt.preferLegacy = true
		case "--config-only":
			opt.configOnly = true
		default:
			fmt.Fprintf(os.Stderr, "migrate: unknown argument %q\nUsage: godpack migrate [--dry-run] [--prefer-legacy] [--config-only]\n", arg)
			os.Exit(2)
		}
	}

	var (
		lines []string
		err   error
	)
	if opt.dryRun {
		lines, err = planLegacy(paths.Home(), opt)
	} else {
		lines, err = migrateLegacy(paths.Home(), opt)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "migrate: %v\n", err)
		os.Exit(1)
	}
	for _, line := range lines {
		fmt.Println(line)
	}
	if opt.dryRun {
		fmt.Println("dry-run: nothing copied")
		return
	}
	fmt.Println("done: legacy files are kept, nothing deleted")
}

// planLegacy reports what migrateLegacy would copy, without writing.
func planLegacy(root string, opt migrateOptions) ([]string, error) {
	var out []string
	for _, it := range legacyMigrationItems(root) {
		if opt.configOnly && !it.config {
			continue
		}
		if _, err := os.Stat(it.old); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return out, err
		}
		if it.dir {
			n, err := countMissingFiles(it.old, it.new)
			if err != nil {
				return out, fmt.Errorf("%s: %w", it.old, err)
			}
			out = append(out, fmt.Sprintf("dir  %s -> %s (%d new files)", it.old, it.new, n))
			continue
		}
		if _, err := os.Stat(it.new); err == nil {
			if it.config {
				line, err := mergeLegacyConfig(it.old, it.new, opt.preferLegacy, true)
				if err != nil {
					return out, fmt.Errorf("%s: %w", it.old, err)
				}
				out = append(out, line)
				continue
			}
			out = append(out, fmt.Sprintf("skip %s (exists)", it.new))
			continue
		}
		out = append(out, fmt.Sprintf("file %s -> %s", it.old, it.new))
	}
	return out, nil
}

// countMissingFiles counts files in src that do not exist in dst.
func countMissingFiles(src, dst string) (int, error) {
	n := 0
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(dst, rel)); err == nil {
			return nil
		}
		n++
		return nil
	})
	return n, err
}

// migrateLegacy copies missing files/dirs from the pre-rename locations.
// Returns one human-readable line per item.
func migrateLegacy(root string, opt migrateOptions) ([]string, error) {
	var out []string
	for _, it := range legacyMigrationItems(root) {
		if opt.configOnly && !it.config {
			continue
		}
		if _, err := os.Stat(it.old); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return out, err
		}
		if it.dir {
			copied, err := copyMissingTree(it.old, it.new)
			if err != nil {
				return out, fmt.Errorf("%s: %w", it.old, err)
			}
			out = append(out, fmt.Sprintf("dir  %s -> %s (%d new files)", it.old, it.new, copied))
			continue
		}
		if _, err := os.Stat(it.new); err == nil {
			if it.config {
				line, err := mergeLegacyConfig(it.old, it.new, opt.preferLegacy, false)
				if err != nil {
					return out, fmt.Errorf("%s: %w", it.old, err)
				}
				out = append(out, line)
				continue
			}
			out = append(out, fmt.Sprintf("skip %s (exists)", it.new))
			continue
		}
		if err := migrateCopyFile(it.old, it.new); err != nil {
			return out, fmt.Errorf("%s: %w", it.old, err)
		}
		out = append(out, fmt.Sprintf("file %s -> %s", it.old, it.new))
	}
	return out, nil
}

// configMergeReport summarises a legacy→target config merge.
type configMergeReport struct {
	added     []string // sessions present only in the legacy config
	changed   []string // "session.field" taken from legacy
	conflicts []string // "session.field" left as target (unless --prefer-legacy)
}

func (r configMergeReport) changedAny() bool {
	return len(r.added)+len(r.changed) > 0
}

// mergeLegacyConfig folds sessions (plus core fields missing from the target)
// from the legacy config into an existing target config. Never deletes
// sessions or target-only fields: migration must not lose what the new
// binary has already written. Field conflicts keep the target value unless
// preferLegacy is set. The target is backed up before being rewritten; the
// legacy file is never touched. With dryRun it only reports.
//
// Why this exists: `godpack migrate` used to skip an existing
// target entirely. During the 2026-11-07 rename rollout the target existed
// (copied earlier), so sessions created afterwards — sub-harness instances
// i006/i008/i009 — lived only in ~/.tgtmux.json. The new binary did not see
// them and routed their events/hooks to an unrelated $HOME session.
func mergeLegacyConfig(legacyPath, targetPath string, preferLegacy, dryRun bool) (string, error) {
	legacyData, err := os.ReadFile(legacyPath)
	if err != nil {
		return "", err
	}
	targetData, err := os.ReadFile(targetPath)
	if err != nil {
		return "", err
	}

	var legacy, target config.Config
	if err := json.Unmarshal(legacyData, &legacy); err != nil {
		return "", fmt.Errorf("parse legacy config: %w", err)
	}
	if err := json.Unmarshal(targetData, &target); err != nil {
		return "", fmt.Errorf("parse target config: %w", err)
	}
	var targetRaw map[string]json.RawMessage
	if err := json.Unmarshal(targetData, &targetRaw); err != nil {
		return "", fmt.Errorf("parse target config: %w", err)
	}

	report := mergeConfigs(&target, &legacy, targetRaw, preferLegacy)

	line := fmt.Sprintf("merge %s <- %s: +%d sessions, %d field changes, %d conflicts (target wins=%v)",
		targetPath, legacyPath, len(report.added), len(report.changed), len(report.conflicts), !preferLegacy)
	if len(report.added) > 0 {
		line += "; added: " + strings.Join(clipList(report.added, 5), ", ")
	}
	if len(report.conflicts) > 0 {
		line += "; conflicts: " + strings.Join(clipList(report.conflicts, 5), ", ")
	}
	if dryRun || !report.changedAny() {
		return line, nil
	}

	backup := targetPath + ".bak-" + time.Now().Format("20060102-150405")
	if err := os.WriteFile(backup, targetData, 0o600); err != nil {
		return "", fmt.Errorf("backup target: %w", err)
	}
	out, err := json.MarshalIndent(&target, "", "  ")
	if err != nil {
		return "", err
	}
	tmp := targetPath + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, targetPath); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return line + "; backup: " + backup, nil
}

// mergeConfigs mutates dst with legacy data. targetRaw is used to distinguish
// "false by default" from an explicit boolean the user already wrote.
func mergeConfigs(dst, src *config.Config, targetRaw map[string]json.RawMessage, preferLegacy bool) configMergeReport {
	var rep configMergeReport

	// Core fields the target might be missing entirely (e.g. it was created
	// as an empty file by a stray run before migrate).
	if dst.BotToken == "" {
		dst.BotToken = src.BotToken
	}
	if dst.ChatID == 0 {
		dst.ChatID = src.ChatID
	}
	if dst.GroupID == 0 {
		dst.GroupID = src.GroupID
	}
	if dst.ProjectsDir == "" {
		dst.ProjectsDir = src.ProjectsDir
	}
	if dst.OAuthToken == "" {
		dst.OAuthToken = src.OAuthToken
	}
	if dst.DefaultBackend == "" {
		dst.DefaultBackend = src.DefaultBackend
	}
	if _, ok := targetRaw["enabled"]; !ok {
		dst.Enabled = src.Enabled
	}
	if _, ok := targetRaw["away"]; !ok {
		dst.Away = src.Away
	}
	adoptIfZero(&dst.Backends, src.Backends)
	adoptIfZero(&dst.PeakWindows, src.PeakWindows)
	adoptIfZero(&dst.Automations, src.Automations)
	adoptIfZero(&dst.Interpreter, src.Interpreter)
	adoptIfZero(&dst.Feed, src.Feed)
	adoptIfZero(&dst.UI, src.UI)
	adoptIfZero(&dst.Addons, src.Addons)
	adoptIfZero(&dst.Instance, src.Instance)

	if dst.Sessions == nil {
		dst.Sessions = make(map[string]*config.SessionInfo, len(src.Sessions))
	}
	names := make([]string, 0, len(src.Sessions))
	for name := range src.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s := src.Sessions[name]
		if s == nil {
			continue
		}
		d, ok := dst.Sessions[name]
		if !ok || d == nil {
			cp := *s
			dst.Sessions[name] = &cp
			rep.added = append(rep.added, name)
			continue
		}
		changed, conflicts := mergeSessionInfo(d, s, preferLegacy)
		for _, f := range changed {
			rep.changed = append(rep.changed, name+"."+f)
		}
		for _, f := range conflicts {
			rep.conflicts = append(rep.conflicts, name+"."+f)
		}
	}
	return rep
}

// mergeSessionInfo fills empty target fields from the legacy session. When
// both sides carry a different non-empty value, the target wins unless
// preferLegacy is set; conflicts are reported either way.
func mergeSessionInfo(dst, src *config.SessionInfo, preferLegacy bool) (changed, conflicts []string) {
	str := func(field string, d *string, s string) {
		if s == "" || s == *d {
			return
		}
		if *d == "" || preferLegacy {
			*d = s
			changed = append(changed, field)
			return
		}
		conflicts = append(conflicts, field)
	}
	int64Field := func(field string, d *int64, s int64) {
		if s == 0 || s == *d {
			return
		}
		if *d == 0 || preferLegacy {
			*d = s
			changed = append(changed, field)
			return
		}
		conflicts = append(conflicts, field)
	}
	intField := func(field string, d *int, s int) {
		if s == 0 || s == *d {
			return
		}
		if *d == 0 || preferLegacy {
			*d = s
			changed = append(changed, field)
			return
		}
		conflicts = append(conflicts, field)
	}

	int64Field("topic_id", &dst.TopicID, src.TopicID)
	str("path", &dst.Path, src.Path)
	str("claude_session_id", &dst.ClaudeSessionID, src.ClaudeSessionID)
	str("backend", &dst.Backend, src.Backend)
	str("harness", &dst.Harness, src.Harness)
	str("agent_session_id", &dst.AgentSessionID, src.AgentSessionID)
	intField("agent_port", &dst.AgentPort, src.AgentPort)
	str("inbox_mode", &dst.InboxMode, src.InboxMode)
	return changed, conflicts
}

// adoptIfZero copies src into dst when dst carries no value yet.
func adoptIfZero[T any](dst *T, src T) {
	if reflect.ValueOf(*dst).IsZero() {
		*dst = src
	}
}

func clipList(xs []string, n int) []string {
	if len(xs) <= n {
		return xs
	}
	out := append([]string{}, xs[:n]...)
	return append(out, fmt.Sprintf("… +%d", len(xs)-n))
}

// copyMissingTree copies src into dst, creating directories and copying
// only files that do not exist in dst yet (merge, never overwrite).
func copyMissingTree(src, dst string) (int, error) {
	copied := 0
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if _, err := os.Stat(target); err == nil {
			return nil
		}
		if err := migrateCopyFile(path, target); err != nil {
			return err
		}
		copied++
		return nil
	})
	return copied, err
}

func migrateCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if st, err := in.Stat(); err == nil {
		mode = st.Mode().Perm()
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}
