// Package contracts — тонкий вызов валидатора vault-core (
// порция 2): единственный источник правил для tickets/ и inbox/ — спеки
// пакета vault-core; хук godpack — тонкий вызов, не копия правил.
//
// Контракт вызова (inbox-запрос vault-core 2026-11-02, решение
// владельца): exit 0 — пропустить (warnings — мягко); exit 1 — deny
// (problems); команда не найдена / другой код / таймаут — фолбэк:
// пропустить с предупреждением (недоступный валидатор не должен
// блокировать запись в 97 проектах).
//
// Стейджинг: контент пишется во временный файл ПОД ФИНАЛЬНЫМ ИМЕНЕМ
// (имя участвует в валидации) во временном каталоге + --kind (каталог
// временный); --new, если файла ещё нет. content=nil — валидация по
// финальному пути (PostToolUse/Edit).
package contracts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

// Verdict — итог валидации одного файла.
type Verdict struct {
	Deny []string // проблемы (exit 1) — блокировать
	Warn []string // предупреждения (exit 0) — не блокируют
	// Fallback — валидатор недоступен: пропущено с предупреждением.
	Fallback bool
	Reason   string // почему фолбэк (для лога)
}

// checkResult — строка JSON-вывода `vault-core check --json`.
type checkResult struct {
	Valid    bool     `json:"valid"`
	Problems []string `json:"problems"`
	Warnings []string `json:"warnings"`
}

// execCheck — шов для тестов (подмена вызова).
var execCheck = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, bin, args...).Output()
}

// binPath — CLI контрактов на PATH; listener под launchd имеет урезанный
// PATH, поэтому фолбэк — ~/bin. Принимаются оба имени пакета: vault-core
// и vault-agents (публичная поставка ставит шим vault-agents).
func binPath() (string, error) {
	for _, name := range []string{"vault-core", "vault-agents"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			continue
		}
		p := filepath.Join(home, "bin", name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("валидатор контрактов не найден (vault-core/vault-agents)")
}

// BinResolver — шов резолва бинаря (тесты подменяют отсутствие
// vault-core: фолбэк-контракт — критичная ветка).
var BinResolver = binPath

// Check — валидация content под именем finalPath (basename) по контракту
// kind (ticket|inbox). isNew → --new (строгие гейты создания).
func Check(kind, finalPath string, content []byte, isNew bool) Verdict {
	bin, err := BinResolver()
	if err != nil {
		return Verdict{Fallback: true, Reason: err.Error()}
	}

	target := finalPath
	if content != nil {
		dir, err := os.MkdirTemp("", "godpack-contracts-*")
		if err != nil {
			return Verdict{Fallback: true, Reason: "tmp: " + err.Error()}
		}
		defer os.RemoveAll(dir)
		target = filepath.Join(dir, filepath.Base(finalPath))
		if err := os.WriteFile(target, content, 0o644); err != nil {
			return Verdict{Fallback: true, Reason: "stage: " + err.Error()}
		}
	}

	args := []string{"check", "--kind", kind, "--json"}
	if isNew {
		args = append(args, "--new")
	}
	args = append(args, target)

	// Таймаут запасной: vault-core (python-шим) под нагрузкой
	// (параллельный go test ./..., бёрст хуков) не укладывался в 3с и
	// гейт уходил в fallback (PAPERCUTS 2026-11-22). Fallback-политика
	// «недоступный валидатор не блокирует» остаётся страховкой.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := execCheck(ctx, bin, args...)
	if err == nil {
		// exit 0: пропустить; warnings — мягко.
		var res []checkResult
		if jerr := json.Unmarshal(out, &res); jerr != nil || len(res) == 0 {
			return Verdict{Fallback: true, Reason: "нечитаемый вывод check: " + truncate(string(out), 200)}
		}
		return Verdict{Warn: res[0].Warnings}
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		// deny: структурированные problems, при битом JSON — сырой вывод.
		var res []checkResult
		if jerr := json.Unmarshal(out, &res); jerr == nil && len(res) > 0 && len(res[0].Problems) > 0 {
			return Verdict{Deny: res[0].Problems, Warn: res[0].Warnings}
		}
		return Verdict{Deny: []string{truncate(string(out), 400)}}
	}
	// Любой другой код / таймаут / запуск — фолбэк.
	return Verdict{Fallback: true, Reason: "check завершился нештатно: " + err.Error()}
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// ProjectForPath — канонический ключ проекта реестра, чей
// <path>/<subdir> содержит p (зеркало inbox.OwnerForPath для
// контрактных каталогов: tickets/, inbox/). Пусто — путь вне реестра.
func ProjectForPath(cfg *tconfig.Config, p, subdir string) string {
	if cfg == nil || p == "" {
		return ""
	}
	rp := paths.ResolveBestEffort(p)
	for name, info := range cfg.Sessions {
		if info == nil || info.Path == "" {
			continue
		}
		rs := sessions.ResolvePath(info.Path)
		if rs == "" {
			continue
		}
		dir := filepath.Join(rs, subdir)
		if rp == dir || strings.HasPrefix(rp, dir+string(filepath.Separator)) {
			return name
		}
	}
	return ""
}
