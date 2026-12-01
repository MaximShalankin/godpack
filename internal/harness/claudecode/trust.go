package claudecode

// trust.go — trust-диалог Claude Code: первый запуск claude в
// папке без записи в ~/.claude.json встаёт на «Is this a project you
// trust?», а после таймаута/отмены процесс умирает — pane остаётся в bash
// и сообщения из Telegram уходят в шелл (2026-10-31: /new создал сессию,
// она была мертва с рождения). MarkTrusted вызывается
// перед каждым запуском claude (ExecInteractive/ExecHeadless).

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// MarkTrusted — projects.<path>.hasTrustDialogAccepted=true в
// ~/.claude.json. Идемпотентно (уже true → без записи), остальные ключи
// сохраняются. Ошибки не фатальны для запуска — вызывающий логирует.
func MarkTrusted(projectPath string) error {
	if projectPath == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".claude.json")

	root := map[string]interface{}{}
	if data, err := os.ReadFile(cfgPath); err == nil {
		if json.Unmarshal(data, &root) != nil {
			return nil // битый ~/.claude.json не чиним — не наше дело
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	projects, _ := root["projects"].(map[string]interface{})
	if projects == nil {
		projects = map[string]interface{}{}
	}
	// Claude ключует проекты и по логическому, и по resolved-пути
	// (на macOS /tmp → /private/tmp). Пишем оба, иначе trust-диалог
	// появляется, несмотря на запись (2026-11-10, live).
	keys := []string{projectPath}
	if resolved, rerr := filepath.EvalSymlinks(projectPath); rerr == nil && resolved != projectPath {
		keys = append(keys, resolved)
	}
	changed := false
	for _, key := range keys {
		entry, _ := projects[key].(map[string]interface{})
		if entry == nil {
			entry = map[string]interface{}{}
		}
		if v, _ := entry["hasTrustDialogAccepted"].(bool); v {
			continue
		}
		entry["hasTrustDialogAccepted"] = true
		projects[key] = entry
		changed = true
	}
	if !changed {
		return nil // уже доверен — не трогаем диск
	}
	root["projects"] = projects

	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	// Атомарно: ~/.claude.json параллельно пишут живые claude-процессы.
	tmp := cfgPath + ".godpack-tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, cfgPath)
}
