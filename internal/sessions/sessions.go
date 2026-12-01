// Package sessions — реестр сессий и резолвинг бэкендов:
// чистые lookup-функции над конфигом. Никогда не вызывают saveConfig —
// только читают (правило «Защита конфига» из CLAUDE.md). Скаффолд проекта
// и жизненный цикл сессий (startSession/startDetached) остаются в main до
// отдельных волн.
package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/instances"
)

// Name converts a short session name into its tmux session name.
func Name(name string) string {
	// Replace dots with underscores - tmux interprets dots as window/pane separators
	safeName := strings.ReplaceAll(name, ".", "_")
	return "claude-" + safeName
}

// ByTopic returns the session key bound to a Telegram topic ("" if none).
// Обёртка над ByAddress: TG-совместимость поверх
// транспорт-нейтральной модели адреса.
func ByTopic(config *tconfig.Config, topicID int64) string {
	return ByAddress(config, "telegram", "", strconv.FormatInt(topicID, 10))
}

// ByAddress возвращает ключ сессии по транспорт-нейтральному адресу
// ("" если нет;). Сопоставление — по refs сессии: пустой
// channel в запросе = любой канал (эпоха одного TG-чата), transport —
// без учёта регистра; thread сравнивается точно (пусто = без треда).
// Сессии без refs участвуют через TG-эквивалент {GroupID, TopicID} —
// как синтезированный в LoadTo, так и на лету для ручных конфигов.
func ByAddress(config *tconfig.Config, transport, channel, thread string) string {
	if config == nil || transport == "" {
		return ""
	}
	for name, info := range config.Sessions {
		if info == nil {
			continue
		}
		for _, ref := range effectiveRefs(config, info) {
			if !strings.EqualFold(ref.Transport, transport) {
				continue
			}
			if channel != "" && ref.Channel != channel {
				continue
			}
			if ref.Thread != thread {
				continue
			}
			return name
		}
	}
	return ""
}

// effectiveRefs — сохранённые refs сессии либо синтезированный
// TG-эквивалент {GroupID, TopicID} (для конфигов, собранных мимо
// LoadTo — тесты, ручное построение).
func effectiveRefs(config *tconfig.Config, info *tconfig.SessionInfo) []tconfig.ChannelRef {
	if len(info.Refs) > 0 {
		return info.Refs
	}
	if info.TopicID == 0 && config.GroupID == 0 {
		return nil
	}
	channel := ""
	if config.GroupID != 0 {
		channel = strconv.FormatInt(config.GroupID, 10)
	}
	return []tconfig.ChannelRef{{
		Transport: "telegram",
		Channel:   channel,
		Thread:    strconv.FormatInt(info.TopicID, 10),
	}}
}

// RefFor — исходящая резолюция: адрес сессии в
// транспорте. Возвращает сохранённый/синтезированный ref; ok=false,
// если у сессии нет адреса в этом транспорте (транспорт без топиков —
// unsupported, не имитируем).
func RefFor(config *tconfig.Config, info *tconfig.SessionInfo, transport string) (tconfig.ChannelRef, bool) {
	if config == nil || info == nil {
		return tconfig.ChannelRef{}, false
	}
	for _, ref := range effectiveRefs(config, info) {
		if strings.EqualFold(ref.Transport, transport) {
			return ref, true
		}
	}
	return tconfig.ChannelRef{}, false
}

// Find finds a session by short name or by matching path.
// Returns (sessionName, sessionInfo, found).
func Find(config *tconfig.Config, shortName string, cwd string) (string, *tconfig.SessionInfo, bool) {
	// First try exact match by short name
	if info, exists := config.Sessions[shortName]; exists && info != nil {
		return shortName, info, true
	}

	// Then try to find by path match
	for name, info := range config.Sessions {
		if info == nil {
			continue
		}
		// Check if the stored path matches current directory
		if info.Path == cwd {
			return shortName, info, true
		}
		// Also check if the key is a full path ending with shortName
		if strings.HasSuffix(name, "/"+shortName) {
			return shortName, info, true
		}
	}

	return "", nil, false
}

// Exists checks if a session exists by short name or by path suffix match.
// This is used in Telegram commands where we only have the name, not the full path.
func Exists(config *tconfig.Config, name string) bool {
	// Direct match
	if _, exists := config.Sessions[name]; exists {
		return true
	}
	// If name is an absolute path, also check its basename
	if short := ShortName(name); short != name {
		if _, exists := config.Sessions[short]; exists {
			return true
		}
	}
	// Check if any session key ends with /name (full path case)
	for key := range config.Sessions {
		if strings.HasSuffix(key, "/"+name) {
			return true
		}
	}
	return false
}

// ShortName returns the display name for a session key.
// If key is an absolute path, returns filepath.Base; otherwise returns as-is.
func ShortName(key string) string {
	if strings.HasPrefix(key, "/") {
		return filepath.Base(key)
	}
	return key
}

// CwdMatch — результат FindByCwd с диагностикой (S1):
// Ambiguous=true, когда cwd заматчился на несколько сессий (дубль
// path) — потребитель fallback'а (hooks.resolveSession) логирует такие
// случаи, а не молча угадывает.
type CwdMatch struct {
	Name      string
	TopicID   int64
	Found     bool
	Ambiguous bool
}

// FindByCwd finds a session by matching cwd against saved paths.
// Returns (shortName, topicID, found).
// Lookup is deterministic: exact path match > longest prefix match > suffix match.
// Symlinks are resolved on both sides, so a config path that is a symlink to
// the real project directory (e.g. on an external drive) still matches when
// hooks report the resolved cwd.
//
// Две сессии могут делить один path (/: рецепт-сессия и
// главная в одном каталоге). Дубли разрешаются детерминированно —
// предпочитается сессия без recipe-маркера (S1, прецедент
// /pickCanonical), при равенстве — лексикографический порядок
// ключей. Точную сессию хука даёт tmux-pane-резолвер
// (hooks.resolveSession); FindByCwd — fallback вне tmux.
func FindByCwd(config *tconfig.Config, cwd string) (string, int64, bool) {
	m := FindByCwdDetailed(config, cwd)
	return m.Name, m.TopicID, m.Found
}

// FindByCwdDetailed — FindByCwd с признаком неоднозначности (см. CwdMatch).
func FindByCwdDetailed(config *tconfig.Config, cwd string) CwdMatch {
	resolvedCwd := ResolvePath(cwd)
	names := sortedNames(config)

	// Resolve each session path once (EvalSymlinks does syscalls)
	resolved := make(map[string]string, len(config.Sessions))
	for _, name := range names {
		info := config.Sessions[name]
		if info == nil {
			continue
		}
		resolved[name] = ResolvePath(info.Path)
	}

	// Pass 1: exact path match. Дубли путей — канонический tie-break:
	// non-recipe > lexical (S1: fallback вне tmux обслуживает
	// основную сессию; вывод рецепт-сессии доходит через pane-резолв).
	var exact []string
	for _, name := range names {
		info := config.Sessions[name]
		if info == nil {
			continue
		}
		if resolved[name] != "" && resolvedCwd == resolved[name] {
			exact = append(exact, name)
		}
	}
	if len(exact) > 0 {
		name := PickNonRecipe(exact, config)
		return CwdMatch{Name: ShortName(name), TopicID: config.Sessions[name].TopicID,
			Found: true, Ambiguous: len(exact) > 1}
	}

	// Pass 2: longest prefix match (cwd is a subdirectory of a saved path).
	//
	// Two safety rails: a miss here used to be silent and routed
	// a whole sub-harness session to an unrelated topic.
	// - an instance worktree is authoritative: if it carries a manifest
	// but the registry has no exact entry, fail closed instead of
	// letting an ancestor (usually $HOME) session swallow its events;
	// - a session whose path is $HOME is never a prefix match: every
	// unregistered project lives under home, and picking the home
	// session for them hijacks their Telegram topic. Exact match at
	// $HOME itself still works.
	if instances.HasManifest(resolvedCwd) {
		return CwdMatch{}
	}
	home, _ := os.UserHomeDir()
	resolvedHome := ResolvePath(home)
	var bestName string
	var bestInfo *tconfig.SessionInfo
	var bestLen int
	var bestTied int
	for _, name := range names {
		info := config.Sessions[name]
		if info == nil {
			continue
		}
		resolvedPath := resolved[name]
		if resolvedPath == "" {
			continue
		}
		if resolvedHome != "" && resolvedPath == resolvedHome {
			continue
		}
		if !strings.HasPrefix(resolvedCwd, resolvedPath+"/") {
			continue
		}
		// Равная длина префикса: non-recipe > lexical (S1);
		// names уже отсортированы, поэтому lexically-first уже стоит в
		// best — вытеснить его может только non-recipe кандидат.
		switch {
		case len(resolvedPath) > bestLen:
			bestName, bestInfo, bestLen, bestTied = name, info, len(resolvedPath), 1
		case len(resolvedPath) == bestLen && markedRecipe(config, bestName) && !markedRecipe(config, name):
			bestName, bestInfo = name, info
			bestTied++
		case len(resolvedPath) == bestLen:
			bestTied++
		}
	}
	if bestInfo != nil {
		return CwdMatch{Name: ShortName(bestName), TopicID: bestInfo.TopicID,
			Found: true, Ambiguous: bestTied > 1}
	}

	// Pass 3: suffix match (key matches end of cwd)
	for _, name := range names {
		info := config.Sessions[name]
		if info == nil {
			continue
		}
		if strings.HasSuffix(cwd, "/"+name) {
			return CwdMatch{Name: ShortName(name), TopicID: info.TopicID, Found: true}
		}
	}

	return CwdMatch{}
}

// PickNonRecipe — детерминированный выбор из кандидатов с равными правами
// (дубль path): сессия без Recipe-маркера, при равенстве —
// лексикографически первый (: рецепт-сессии транзитны, канон
// проекта и fallback-атрибуция обслуживают основную). Общий tie-break
// для FindByCwd (S1) и inbox-канона; slice не мутирует.
func PickNonRecipe(names []string, config *tconfig.Config) string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	for _, n := range sorted {
		if !markedRecipe(config, n) {
			return n
		}
	}
	return sorted[0]
}

// markedRecipe — ключ помечен как рецепт-сессия (нет записи = нет).
func markedRecipe(config *tconfig.Config, name string) bool {
	info := config.Sessions[name]
	return info != nil && info.Recipe != ""
}

// sortedNames — ключи сессий в детерминированном порядке (:
// итерация Go-map для дублей путей давала случайный выбор).
func sortedNames(config *tconfig.Config) []string {
	names := make([]string, 0, len(config.Sessions))
	for name := range config.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ResolvePath resolves symlinks in a path, falling back to the cleaned
// path when resolution fails (e.g. the path no longer exists — unmounted drive).
func ResolvePath(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// Info retrieves session info by name, with fallback to path suffix match.
func Info(config *tconfig.Config, name string) *tconfig.SessionInfo {
	// Direct match
	if info, exists := config.Sessions[name]; exists {
		return info
	}
	// Try path suffix match
	for key, info := range config.Sessions {
		if strings.HasSuffix(key, "/"+name) && info != nil {
			return info
		}
	}
	return nil
}

// ResolveBackendEnv returns the env vars to inject for the backend that should
// be used in the given session, or nil if no backend is configured.
// Rules (see):
// 1. cfg.Sessions[shortName].Backend (if non-empty; may be a graded
// "qwen/flash" address —)
// 2. otherwise cfg.DefaultBackend (if non-empty)
// 3. otherwise nil — caller should not inject anything, Claude reads its own settings
//
// Returns a fresh map; safe for the caller to mutate. Does NOT call saveConfig.
// If the resolved backend name is not in cfg.Backends, returns nil (loadConfig
// is responsible for warning about the misconfiguration).
func ResolveBackendEnv(cfg *tconfig.Config, shortName string) map[string]string {
	if cfg == nil {
		return nil
	}
	name := cfg.DefaultBackend
	if info, ok := cfg.Sessions[shortName]; ok && info != nil && info.Backend != "" {
		name = info.Backend
	}
	if name == "" {
		return nil
	}
	env := tconfig.ResolveBackendEnvByName(cfg, name)
	if len(env) == 0 {
		return nil
	}
	return env
}

// ResolveBackendEnvForCwd resolves the backend env map for the session that runs
// in cwd, by matching cwd against saved session paths (SessionInfo.Path). It
// falls back to DefaultBackend when no session matches or the matched session
// carries no backend tag. Returns nil when no backend applies.
//
// This is the config-side counterpart used by runClaudeRaw: the in-tmux
// `godpack run` process reads the backend straight off ~/.godpack.json instead of
// inheriting env vars injected through the tmux tty, which corrupted model names
// containing special characters. Pure lookup — does NOT call saveConfig.
func ResolveBackendEnvForCwd(cfg *tconfig.Config, cwd string) map[string]string {
	if cfg == nil {
		return nil
	}
	name := cfg.DefaultBackend
	for _, info := range cfg.Sessions {
		if info != nil && cwd != "" && info.Path == cwd && info.Backend != "" {
			name = info.Backend
			break
		}
	}
	if name == "" {
		return nil
	}
	env := tconfig.ResolveBackendEnvByName(cfg, name)
	if len(env) == 0 {
		return nil
	}
	return env
}

// DescribeBackend returns a one-line human-readable description of the backend
// effective for the given session. Used in Telegram replies (e.g. /backend).
func DescribeBackend(cfg *tconfig.Config, shortName string) string {
	if cfg == nil {
		return "(no config)"
	}
	name := cfg.DefaultBackend
	source := "default"
	if info, ok := cfg.Sessions[shortName]; ok && info != nil && info.Backend != "" {
		name = info.Backend
		source = "session"
	}
	if name == "" {
		return "(none — using ~/.claude/settings.json)"
	}
	env := tconfig.ResolveBackendEnvByName(cfg, name)
	if env == nil {
		return fmt.Sprintf("%s (MISSING from backends map, source=%s)", name, source)
	}
	baseURL := env["ANTHROPIC_BASE_URL"]
	model := env["ANTHROPIC_DEFAULT_SONNET_MODEL"]
	if model == "" {
		model = env["ANTHROPIC_MODEL"]
	}
	return fmt.Sprintf("%s — %s (%s) [source=%s]", name, baseURL, model, source)
}

// EncodeProjectPath — шим: Claude-специфичное кодирование путей переехало
// в internal/harness/claudecode.
func EncodeProjectPath(path string) string { return claudecode.EncodeProjectPath(path) }
