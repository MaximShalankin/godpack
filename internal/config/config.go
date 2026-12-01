package config

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// Path returns the config file location (~/.godpack.json, или
// $GODPACK_HOME/.godpack.json Р3.2).
func Path() string {
	return paths.File(".godpack.json")
}

// LegacyPath returns the pre-rename config location (~/.tgtmux.json).
// It is read-only: LoadTo falls back to it, but never rewrites it.
func LegacyPath() string {
	return paths.LegacyFile(".tgtmux.json")
}

// CurrentConfigVersion — актуальная версия схемы конфига. Шаги миграций
// живут в migrations ниже: migrations[i] переводит версию i → i+1.
// Рецепт добавления ключа с миграцией — в доке контрибьютора
// (Phase 4). Шаг обязан быть идемпотентным: повторный прогон
// на уже мигрированном конфиге ничего не меняет.
const CurrentConfigVersion = 1

// migrationStep переводит конфиг с версии i на i+1. Работает по сырым
// полям (raw) и исходному JSON (data), т.к. старые форматы могут не
// распаковываться в текущие типы. Возвращает true, если что-то изменило
// файл (требуется сохранение).
type migrationStep func(cfg *Config, raw map[string]json.RawMessage, data []byte, logw io.Writer) bool

// migrations[0]: до версионирования → v1. Переносит легаси-сессии
// исходного проекта "ccc" (map[name]topic_id → map[name]*SessionInfo)
// и штампует config_version=1 (один раз для существующих установок).
var migrations = []migrationStep{migrateV0ToV1}

// migrateV0ToV1 распознаёт старый формат сессий (значения — положительные
// int64 topic-ID; новый формат — объекты, в int64 не распаковываются) и
// восстанавливает пути. Идемпотентен: на новом формате ничего не делает.
func migrateV0ToV1(cfg *Config, raw map[string]json.RawMessage, data []byte, logw io.Writer) bool {
	sessionsRaw, ok := raw["sessions"]
	if !ok {
		return false
	}
	var oldSessions map[string]int64
	if err := json.Unmarshal(sessionsRaw, &oldSessions); err != nil {
		return false // значения — объекты: уже новый формат
	}
	legacy := false
	for _, v := range oldSessions {
		if v > 0 {
			legacy = true
			break
		}
	}
	if !legacy {
		return false
	}
	fmt.Fprintf(logw, "[config] legacy ccc sessions detected (topic_id map), migrating\n")

	// Базовые поля могли не распарситься из-за сессий — берём частичным парсом.
	var partial struct {
		ProjectsDir string `json:"projects_dir"`
	}
	json.Unmarshal(data, &partial)
	if cfg.ProjectsDir == "" {
		cfg.ProjectsDir = partial.ProjectsDir
	}

	home, _ := os.UserHomeDir()
	cfg.Sessions = make(map[string]*SessionInfo, len(oldSessions))
	for name, topicID := range oldSessions {
		// For old sessions, try to figure out the path
		var sessionPath string
		if strings.HasPrefix(name, "/") {
			// Absolute path
			sessionPath = name
		} else if strings.HasPrefix(name, "~/") {
			// Home-relative path
			sessionPath = filepath.Join(home, name[2:])
		} else if cfg.ProjectsDir != "" {
			// Use projects_dir if set
			projectsDir := cfg.ProjectsDir
			if strings.HasPrefix(projectsDir, "~/") {
				projectsDir = filepath.Join(home, projectsDir[2:])
			}
			sessionPath = filepath.Join(projectsDir, name)
		} else {
			sessionPath = filepath.Join(home, name)
		}
		cfg.Sessions[name] = &SessionInfo{
			TopicID: topicID,
			Path:    sessionPath,
		}
	}
	return true
}

// Load reads the config with stderr diagnostics.
func Load() (*Config, error) { return LoadTo(os.Stderr) }

// LoadQuiet — без диагностики: watcher опрашивает конфиг каждые 10с.
func LoadQuiet() (*Config, error) { return LoadTo(io.Discard) }

// LoadTo reads, migrates and normalizes the config file. Domain
// validations (peak windows / interpreter / automations) are NOT run
// here — the main-package wrapper adds them on top.
func LoadTo(logw io.Writer) (*Config, error) {
	path := Path()
	data, err := os.ReadFile(path)
	legacy := false
	if err != nil && os.IsNotExist(err) {
		if old, oerr := os.ReadFile(LegacyPath()); oerr == nil {
			data, err = old, nil
			legacy = true
			path = LegacyPath()
			fmt.Fprintf(logw, "[config] WARNING: using legacy %s — run `godpack migrate`\n", path)
		}
	}
	if err != nil {
		return nil, err
	}

	fmt.Fprintf(logw, "[config] Loading from %s\n", path)

	var rawConfig map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawConfig); err != nil {
		return nil, err
	}

	// Новый формат может не распаковаться целиком (легаси-сессии "ccc");
	// тогда базовые поля берём частичным парсом, сессии построит миграция.
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		var partial struct {
			BotToken    string `json:"bot_token"`
			ChatID      int64  `json:"chat_id"`
			GroupID     int64  `json:"group_id"`
			ProjectsDir string `json:"projects_dir"`
			Away        bool   `json:"away"`
			Enabled     bool   `json:"enabled"`
		}
		if perr := json.Unmarshal(data, &partial); perr != nil {
			return nil, err
		}
		config.BotToken = partial.BotToken
		config.ChatID = partial.ChatID
		config.GroupID = partial.GroupID
		config.ProjectsDir = partial.ProjectsDir
		config.Away = partial.Away
		config.Enabled = partial.Enabled
	}

	// Цепочка миграций (Р3.4): v0 → … → CurrentConfigVersion.
	version := 0
	if v, ok := rawConfig["config_version"]; ok {
		if err := json.Unmarshal(v, &version); err != nil {
			version = 0
		}
	}
	changed := false
	for version < CurrentConfigVersion && version < len(migrations) {
		migrations[version](&config, rawConfig, data, logw)
		version++
		config.ConfigVersion = version
		changed = true
		fmt.Fprintf(logw, "[config] Migrated to config_version=%d\n", version)
	}

	if config.Sessions == nil {
		config.Sessions = make(map[string]*SessionInfo)
	}

	// Normalize absolute-path keys to short names (e.g. "/Users/x/GIT/foo" -> "foo")
	// Do NOT touch relative keys like "money/shop"
	normalized := false
	for name, info := range config.Sessions {
		if info == nil {
			continue
		}
		//: legacy-ключи вида "Users/<user>/Desktop/..." (без
		// ведущего "/") тоже нормализуем в short name. Иначе такой ключ
		// остаётся путём и может дублировать другой session с тем же path.
		if !strings.HasPrefix(name, "/") && !LooksLikeAbsolutePath(name) {
			continue
		}
		shortName := filepath.Base(name)
		if shortName != name {
			delete(config.Sessions, name)
			// Don't overwrite if short key already exists
			if _, exists := config.Sessions[shortName]; !exists {
				config.Sessions[shortName] = info
			}
			normalized = true
		}
	}
	if normalized {
		changed = true
		fmt.Fprintf(logw, "[config] Normalized full-path session keys to short names\n")
	}
	//: пути сессий с "~" раскрываются один раз при загрузке.
	// tmux получает уже раскрытый путь, а хуки сравнивают cwd с Path —
	// литерал "~/…" не совпал бы, и события ушли бы в чужой топик.
	expandedPaths := false
	for _, info := range config.Sessions {
		if info == nil || info.Path == "" {
			continue
		}
		if expanded := ExpandPath(info.Path); expanded != info.Path {
			info.Path = expanded
			expandedPaths = true
		}
	}
	if expandedPaths {
		changed = true
		fmt.Fprintf(logw, "[config] Expanded ~ in session paths\n")
	}
	//: generic harness paths — bin может быть "~/bin/codex",
	// transcript_dir — "~/.codex/sessions". Bare-имена бинарей не трогаем.
	harnessPathsExpanded := false
	if v := config.Harness.Generic.Bin; strings.HasPrefix(v, "~") {
		if expanded := ExpandPath(v); expanded != v {
			config.Harness.Generic.Bin = expanded
			harnessPathsExpanded = true
		}
	}
	if v := config.Harness.Generic.TranscriptDir; strings.HasPrefix(v, "~") {
		if expanded := ExpandPath(v); expanded != v {
			config.Harness.Generic.TranscriptDir = expanded
			harnessPathsExpanded = true
		}
	}
	if harnessPathsExpanded {
		changed = true
		fmt.Fprintf(logw, "[config] Expanded ~ in harness.generic paths\n")
	}
	//: один path = одна сессия. Дубль делает FindByCwd
	// недетерминированным (map iteration), события расходятся по темам.
	// С1: рецепт-сессии (info.Recipe != "") — законный
	// сожитель пути: прогон по построению работает в каталоге проекта;
	// pane-резолвер различает их по tmux-идентичности.
	seenPaths := make(map[string]string, len(config.Sessions))
	for name, info := range config.Sessions {
		if info == nil || info.Path == "" || info.Recipe != "" {
			continue
		}
		if prev, ok := seenPaths[info.Path]; ok {
			fmt.Fprintf(logw, "[config] WARNING: sessions %q and %q share path %q — hooks may route nondeterministically\n",
				prev, name, info.Path)
			continue
		}
		seenPaths[info.Path] = name
	}
	//: явная область автоматики. Старые записи без scope
	// получают project, если action.session указывает на известную сессию,
	// иначе personal. Неизвестный scope трактуется как personal
	// (fail-closed: в чужом проекте автоматика не появится).
	scopesChanged := false
	for i := range config.Automations {
		a := &config.Automations[i]
		scope := strings.ToLower(strings.TrimSpace(a.Scope))
		project := strings.TrimSpace(a.Project)
		switch scope {
		case "":
			if a.Action.Session != "" {
				scope = AutomationScopeProject
				if project == "" {
					project = a.Action.Session
				}
			} else {
				scope = AutomationScopePersonal
			}
		case AutomationScopeProject:
			if project == "" && a.Action.Session != "" {
				project = a.Action.Session
			}
		case AutomationScopePersonal:
			project = ""
		default:
			fmt.Fprintf(logw, "[config] WARNING: automation %q: unknown scope %q — treated as personal\n", a.Name, a.Scope)
			scope = AutomationScopePersonal
			project = ""
		}
		if a.Scope != scope || a.Project != project {
			a.Scope = scope
			a.Project = project
			scopesChanged = true
		}
	}
	if scopesChanged {
		changed = true
		fmt.Fprintf(logw, "[config] Normalized automation scope/project\n")
	}
	// Сохранение после миграции/нормализации — атомарное, без мьютекса:
	// LoadTo может выполняться под writeMu (Update) — рекурсия недопустима.
	// Legacy-конфиг не перезаписываем: новые записи идут в ~/.godpack.json
	// только после явного `godpack migrate` или сохраняющего действия.
	if changed {
		if legacy {
			fmt.Fprintf(logw, "[config] migration not saved: legacy config is read-only (run `godpack migrate`)\n")
		} else {
			SaveAtomic(&config)
		}
	}

	// Validate backends config (warn-only, see). Адрес может
	// быть градией "qwen/flash": unknown alias — тоже WARNING.
	if config.DefaultBackend != "" && !BackendKnown(&config, config.DefaultBackend) {
		fmt.Fprintf(logw, "[config] WARNING: default_backend %q not in backends map\n", config.DefaultBackend)
	}
	for sname, info := range config.Sessions {
		if info == nil || info.Backend == "" {
			continue
		}
		if !BackendKnown(&config, info.Backend) {
			fmt.Fprintf(logw, "[config] WARNING: session %q backend %q not in backends map\n", sname, info.Backend)
		}
	}

	//: egress levels — СТРОГАЯ валидация: неизвестное значение =
	// ошибка загрузки (не молчаливый off/open). Опечатка в уровне сессии не
	// должна тихо менять её сетевую границу — владелец чинит конфиг явно.
	if err := ValidateEgressLevel(config.Container.EgressLevel); err != nil {
		return nil, fmt.Errorf("container.%w", err)
	}
	for sname, info := range config.Sessions {
		if info == nil {
			continue
		}
		if err := ValidateEgressLevel(info.EgressLevel); err != nil {
			return nil, fmt.Errorf("sessions.%s.%w", sname, err)
		}
	}

	//: defensive — пересечение observer_chat_id с
	// chat_id/group_id (ручная правка JSON мимо `godpack config
	// observer-chat`) глушило бы входящие владельца: observer-гейт стоит
	// раньше owner-гейта. Контур выключаем в памяти + warn в лог; файл не
	// трогаем.
	if config.ObserverChatConflict(config.ObserverChatID) {
		fmt.Fprintf(logw, "[config] WARNING: observer_chat_id=%d совпадает с chat_id/group_id — observer-контур отключён\n",
			config.ObserverChatID)
		config.ObserverChatID = 0
	}

	// Default to enabled if not explicitly set in JSON (only in memory)
	// Check if "enabled" key exists in raw config - if not, default to true
	if _, hasEnabled := rawConfig["enabled"]; !hasEnabled {
		config.Enabled = true
		fmt.Fprintf(logw, "[config] 'enabled' key not found in JSON, defaulting to true\n")
	}

	fmt.Fprintf(logw, "[config] Loaded: enabled=%v\n", config.Enabled)

	//: синтез ChannelRef в памяти — сессии без refs
	// получают telegram-эквивалент {GroupID, TopicID}. На диск НЕ
	// пишется (changed не трогаем): 100+ существующих сессий не
	// мигрируют, TopicID остаётся TG-адресом.
	SynthesizeRefs(&config)

	return &config, nil
}

// SynthesizeRefs — в памяти досыпает сессиям адреса:
// без refs — telegram-эквивалент {GroupID, TopicID}; поверх (любым
// сессиям без явного mattermost-ref) — MM-адрес из MMChannel /
// default_channel. На диск НЕ пишется (changed не
// трогаем): stripSynthesizedRefs выкидывает синтез перед Save.
func SynthesizeRefs(cfg *Config) {
	if cfg == nil {
		return
	}
	channel := ""
	if cfg.GroupID != 0 {
		channel = strconv.FormatInt(cfg.GroupID, 10)
	}
	for _, info := range cfg.Sessions {
		if info == nil {
			continue
		}
		if len(info.Refs) == 0 {
			if info.TopicID == 0 && channel == "" {
				continue
			}
			info.Refs = []ChannelRef{{
				Transport: "telegram",
				Channel:   channel,
				Thread:    strconv.FormatInt(info.TopicID, 10),
			}}
		}
		//: MM-синтез по образцу TG — сессиям без явного
		// mattermost-ref (явный ref с channel id не трогаем).
		if name := mmSynthChannel(cfg, info); name != "" {
			if _, hasMM := info.Ref("mattermost"); !hasMM {
				info.Refs = append(info.Refs, ChannelRef{Transport: "mattermost", Channel: name})
			}
		}
	}
}

// writeMu serializes all config writes (подводные камни п.5):
// the automation worker, /schedule, /interp and session startups all write from
// different goroutines. NOTE: this mutex only makes individual writes
// non-interleaved; read-modify-write cycles across goroutines must use
// Update — raw Load→mutate→Save in new code is deprecated.
var writeMu sync.Mutex

// SaveAtomic writes the config via tmp file + rename (
// подводные камни п.5): a crash mid-write can no longer truncate the live
// config. Same-directory tmp keeps rename on one filesystem. Does NOT take
// writeMu — callers choose the locking level (this is what LoadTo's
// internal migration saves use, avoiding mutex recursion).
func SaveAtomic(config *Config) error {
	stripSynthesizedRefs(config)
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	path := Path()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// mmSynthChannel — имя MM-канала для синтеза ref сессии (
// P2a): MMChannel сессии, иначе default_channel транспорта.
func mmSynthChannel(cfg *Config, info *SessionInfo) string {
	if info != nil && info.MMChannel != "" {
		return info.MMChannel
	}
	if cfg != nil {
		return cfg.Transports.Mattermost.DefaultChannel
	}
	return ""
}

// stripSynthesizedRefs — выкидывает TG-refs, неотличимые от синтеза
// {GroupID, TopicID}: LoadTo досыпает их в память, и
// без фильтра первый же Save мигрировал бы refs на диск для 100+
// существующих сессий — инвариант «конфиг не пишется из синтеза».
// Явно сохранённый ref, совпадающий с синтезированным, тоже удаляется —
// это noop: LoadTo досыплет эквивалент при следующей загрузке.
func stripSynthesizedRefs(cfg *Config) {
	if cfg == nil {
		return
	}
	channel := ""
	if cfg.GroupID != 0 {
		channel = strconv.FormatInt(cfg.GroupID, 10)
	}
	for _, info := range cfg.Sessions {
		if info == nil || len(info.Refs) == 0 {
			continue
		}
		thread := strconv.FormatInt(info.TopicID, 10)
		//: MM-синтез {mattermost, <MMChannel/default>} тоже
		// не персистится (урок ревью i049, 88c70a9); явный ref с channel
		// id — выживает.
		mmName := mmSynthChannel(cfg, info)
		kept := make([]ChannelRef, 0, len(info.Refs))
		for _, ref := range info.Refs {
			if ref.Transport == "telegram" && ref.Channel == channel && ref.Thread == thread {
				continue
			}
			if ref.Transport == "mattermost" && mmName != "" && ref.Channel == mmName && ref.Thread == "" {
				continue
			}
			kept = append(kept, ref)
		}
		if len(kept) == 0 {
			info.Refs = nil
		} else {
			info.Refs = kept
		}
	}
}

// Save writes the config under writeMu.
func Save(config *Config) error {
	fmt.Fprintf(os.Stderr, "[config] Saving: enabled=%v\n", config.Enabled)
	writeMu.Lock()
	defer writeMu.Unlock()
	return SaveAtomic(config)
}

// Update performs a serialized read-modify-write cycle on the config:
// load → fn(mutate) → atomic save, all under writeMu. New writers
// (/schedule, automation-spawn, …) must use this instead of open-coding
// Load/Save, otherwise concurrent updates get lost
// (last-writer-wins on a stale snapshot).
//
// NOTE: Update loads via the package LoadTo, which does
// NOT run the domain validations that the main-package loadConfigTo wrapper
// adds (peak windows / interpreter / automations). Those validators run on
// every reader path today; unifying them into this package is Р3.1(в).
func Update(fn func(*Config) error) error {
	writeMu.Lock()
	defer writeMu.Unlock()

	// LoadTo may internally save (migration/normalization) via
	// SaveAtomic — no mutex recursion.
	config, err := Load()
	if err != nil {
		return err
	}
	if err := fn(config); err != nil {
		return err
	}
	return SaveAtomic(config)
}

// GetProjectsDir returns the base directory for projects
func GetProjectsDir(config *Config) string {
	if config.ProjectsDir != "" {
		// Expand ~ to home directory
		if strings.HasPrefix(config.ProjectsDir, "~/") {
			home, _ := os.UserHomeDir()
			return filepath.Join(home, config.ProjectsDir[2:])
		}
		return config.ProjectsDir
	}
	home, _ := os.UserHomeDir()
	return home
}

// ValidateProjectPath sanitizes and validates a project path to prevent path traversal attacks.
// It returns an error if the path would escape the base directory.
// For absolute paths, it checks they don't contain ".." components.
// For relative paths, it ensures the result stays within baseDir.
func ValidateProjectPath(baseDir, userPath string) (string, error) {
	// Get absolute base directory
	baseAbs, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}

	var fullPath string

	// Handle different path types
	if strings.HasPrefix(userPath, "/") || LooksLikeAbsolutePath(userPath) {
		// Absolute path (with or without leading /)
		absPath := userPath
		if !strings.HasPrefix(userPath, "/") {
			absPath = "/" + userPath
		}
		if strings.Contains(absPath, "..") {
			return "", fmt.Errorf("absolute paths cannot contain '..': %s", userPath)
		}
		fullPath = absPath
	} else if strings.HasPrefix(userPath, "~/") || userPath == "~" {
		// Home-relative path
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if userPath == "~" {
			fullPath = home
		} else {
			// Extract path after ~/ and sanitize
			relPath := filepath.Clean(userPath[2:])
			if strings.Contains(relPath, "..") {
				return "", fmt.Errorf("home-relative paths cannot escape home: %s", userPath)
			}
			fullPath = filepath.Join(home, relPath)
		}
	} else {
		// Relative path - join with baseDir
		// Use filepath.Base to extract just the directory name, preventing traversal
		cleanName := filepath.Base(filepath.Clean(userPath))
		if cleanName == "." || cleanName == ".." || cleanName == "" {
			return "", fmt.Errorf("invalid project name: %s", userPath)
		}
		// Also reject paths that originally contained .. (even if sanitized)
		if strings.Contains(userPath, "..") {
			return "", fmt.Errorf("path would escape base directory: %s", userPath)
		}
		fullPath = filepath.Join(baseAbs, cleanName)
	}

	// Clean the full path and verify it doesn't escape
	cleanPath := filepath.Clean(fullPath)

	// For relative paths, verify we stay within baseDir
	if !strings.HasPrefix(userPath, "/") && !strings.HasPrefix(userPath, "~") {
		rel, err := filepath.Rel(baseAbs, cleanPath)
		if err != nil {
			return "", fmt.Errorf("invalid path: %w", err)
		}
		if strings.HasPrefix(rel, "..") {
			return "", fmt.Errorf("path would escape base directory: %s", userPath)
		}
	}

	return cleanPath, nil
}

// ResolveProjectPath resolves the full path for a project
// If name starts with / or ~/, it's treated as absolute/home-relative path
// Otherwise, it's relative to projects_dir
func ResolveProjectPath(config *Config, name string) string {
	// Absolute path
	if strings.HasPrefix(name, "/") {
		return name
	}
	// Home-relative path (~/something or just ~)
	if strings.HasPrefix(name, "~/") || name == "~" {
		home, _ := os.UserHomeDir()
		if name == "~" {
			return home
		}
		return filepath.Join(home, name[2:])
	}
	// Path without leading / that looks like absolute (e.g. "Users/x/...")
	if LooksLikeAbsolutePath(name) {
		return "/" + name
	}
	// Relative to projects_dir
	return filepath.Join(GetProjectsDir(config), name)
}

// ExpandPath expands ~ to home directory
func ExpandPath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(path[1:], "/"))
	}
	return path
}

// ResolveProjectPathValidated resolves and validates a project path, preventing path traversal.
// It returns an error if the path is invalid or would escape the base directory.
// This should be used for user-provided paths (e.g., from Telegram commands).
func ResolveProjectPathValidated(config *Config, name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("project name cannot be empty")
	}
	return ValidateProjectPath(GetProjectsDir(config), name)
}

// LooksLikeAbsolutePath detects paths like "Users/x/..." that are missing the leading "/"
// This happens when Telegram sends a path without the leading slash.
func LooksLikeAbsolutePath(path string) bool {
	home, _ := os.UserHomeDir()
	// home is "/Users/<name>" — check if path starts with "Users/<name>/"
	homeWithoutSlash := home[1:]
	return strings.HasPrefix(path, homeWithoutSlash+"/") || path == homeWithoutSlash
}

// SanitizeFileName extracts just the filename from a path, preventing directory traversal.
// For example: "../../etc/passwd" becomes "passwd", "file.txt" becomes "file.txt"
func SanitizeFileName(fileName string) string {
	// Use filepath.Base to extract just the filename
	// This removes any directory components including ../
	return filepath.Base(filepath.Clean(fileName))
}
