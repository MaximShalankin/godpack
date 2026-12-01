package hooks

// resolve.go — резолвинг сессии для hook-события.
//
// Раньше все хуки звали sessions.FindByCwd: при двух сессиях с одним path
// (рецепт-сессия и главная в одном проекте) выбор был случайным (итерация
// Go-map) — финалы и события уходили в чужой топик. Теперь источник
// идентичности — tmux-pane: хук-процесс запускается внутри pane Claude'а и
// наследует TMUX_PANE; `tmux display-message -p -t <pane> '#S'` даёт имя
// tmux-сессии `claude-<key>`, однозначно привязанное к сессии реестра.
//
// cwd-резолв остаётся fallback'ом (вне tmux: CLI-тесты, контейнер) и
// детерминирован (sessions.FindByCwd — сортировка ключей).

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

// paneTmuxSession — имя tmux-сессии текущего pane'а. Шов для тестов:
// подменяется, чтобы не зависеть от реального tmux.
var paneTmuxSession = func() (string, bool) {
	pane := strings.TrimSpace(os.Getenv("TMUX_PANE"))
	if pane == "" {
		return "", false
	}
	bin := tmuxx.Bin()
	if bin == "" {
		tmuxx.Init()
		bin = tmuxx.Bin()
	}
	if bin == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "display-message", "-p", "-t", pane, "#S").Output()
	if err != nil {
		// S1: редкий сбой tmux-вызова под штормом
		// хуков — единственный триггер неверного cwd-fallback'а; делаем
		// его видимым.
		logDebug("resolve:pane tmux display-message %s: %v", pane, err)
		return "", false
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return "", false
	}
	return name, true
}

// resolveSession — единая точка резолва для всех hook-хендлеров.
// Возвращает (shortName, topicID, found).
func resolveSession(config *tconfig.Config, cwd string) (string, int64, bool) {
	paneName, paneInfo, why, ok := sessionByPane(config, cwd)
	if ok {
		return paneName, runTopicOverride(paneName, paneInfo.TopicID), true
	}
	m := sessions.FindByCwdDetailed(config, cwd)
	// S1: неоднозначный fallback (дубль path, pane сбойнул) —
	// видимая строка в debug-логе с причиной сбоя pane. Однозначный
	// fallback (вне tmux: CLI/контейнер, cwd матчится на одну сессию)
	// не логируем — это штатный путь без угадывания.
	if m.Ambiguous {
		logDebug("resolve:fallback ambiguous: pane failed (%s), cwd=%s — дубль path, выбрана non-recipe %s",
			why, cwd, m.Name)
	}
	if m.Found {
		m.TopicID = runTopicOverride(m.Name, m.TopicID)
	}
	return m.Name, m.TopicID, m.Found
}

// policyProjectForCwd — policy-only резолв по cwd:
// самый длинный path зарегистрированной сессии, содержащий cwd (path уже
// нормализованы в loadConfig; симлинки снимаются на обеих сторонах —
// sessions.ResolvePath). В отличие от FindByCwdDetailed это НЕ
// маршрутизация: топик и события не подменяются — только применение
// политик проекта (tool policy, instance-zone), когда обычный резолв
// промахнулся (симлинк/смена path/docker-mount, rail манифеста экземпляра).
// Детерминирован: имена отсортированы, строго более длинный префим побеждает.
func policyProjectForCwd(config *tconfig.Config, cwd string) (string, bool) {
	if config == nil || cwd == "" {
		return "", false
	}
	resolvedCwd := sessions.ResolvePath(cwd)
	if resolvedCwd == "" {
		return "", false
	}
	names := make([]string, 0, len(config.Sessions))
	for name := range config.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)
	best := ""
	bestLen := -1
	for _, name := range names {
		info := config.Sessions[name]
		if info == nil || info.Path == "" {
			continue
		}
		rp := sessions.ResolvePath(info.Path)
		if rp == "" {
			continue
		}
		if resolvedCwd != rp && !strings.HasPrefix(resolvedCwd, rp+"/") {
			continue
		}
		if len(rp) > bestLen {
			best, bestLen = sessions.ShortName(name), len(rp)
		}
	}
	return best, best != ""
}

// runTopicOverride — сессия сейчас ведёт прогон рецепта с собственным
// топиком (run.notify=own) → сессионный вывод адресуем в топик прогона
// (шов ActiveRunTopic; 0 — без изменений). Прогон закрылся — адресация
// возвращается к топику сессии.
func runTopicOverride(session string, topicID int64) int64 {
	if t := ActiveRunTopic(session); t != 0 {
		return t
	}
	return topicID
}

// sessionByPane матчит tmux-сессию pane'а на ключ реестра и валидирует
// path: pane авторитетен только если каталог хука совпадает с path сессии.
// Иначе — fallback на FindByCwd (конфиг мог измениться после старта pane).
// При ok=false reason объясняет, почему pane не сработал (для
// resolve:fallback-лога, S1).
func sessionByPane(config *tconfig.Config, cwd string) (string, *tconfig.SessionInfo, string, bool) {
	if config == nil {
		return "", nil, "no config", false
	}
	tmuxName, ok := paneTmuxSession()
	if !ok {
		return "", nil, "tmux pane недоступен (нет TMUX_PANE или ошибка вызова; детали — resolve:pane)", false
	}
	resolvedCwd := sessions.ResolvePath(cwd)

	names := make([]string, 0, len(config.Sessions))
	for name := range config.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		info := config.Sessions[name]
		if info == nil || sessions.Name(name) != tmuxName {
			continue
		}
		if resolvedCwd == "" || sessions.ResolvePath(info.Path) != resolvedCwd {
			continue
		}
		return sessions.ShortName(name), info, "", true
	}
	return "", nil, fmt.Sprintf("pane %q не найден в реестре или path не совпал", tmuxName), false
}
