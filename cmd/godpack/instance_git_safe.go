package main

// instance_git_safe.go (аудит beta r3 H-1): репозиторий
// container-сессии смонтирован в контейнер rw вместе с .git — контейнер
// пишет hooks/, filter.*/core.fsmonitor в config и .gitattributes. Любой
// host-side git, материализующий файлы (worktree add, checkout, sparse,
// status, merge), исполнял этот код уже на macOS от имени пользователя.
//
// Правило: для путей внутри container-writable git-контуров (repo root
// сессии + sibling-каталог instances с worktree'ами, чей gitdir ведёт в
// container-writable common .git) git запускается только с
// санитизацией: hooksPath — host-owned per-session каталог (никогда не
// container .git/hooks), fsmonitor выключен, все filter.<name>.* из
// конфига репо перекрыты безобидными значениями (smudge/clean=cat —
// идентичность, process/required пусты). Флаги -c бьют любой конфиг
// (включая include.path), подмена после перечисления бессмысленна:
// перечисляем на каждый вызов.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// gitSandboxEnv — окружение для git в container-writable контуре:
// системный конфиг не читаем (гигиена), fsmonitor не наследуем.
var gitSandboxEnv = []string{"GIT_CONFIG_NOSYSTEM=1"}

// gitDirContainerSession — сессия-владелец container git-контура для
// dir или "". Сравнение по канонизированным путям.
func gitDirContainerSession(cfg *Config, dir string) string {
	if cfg == nil {
		return ""
	}
	canon, err := filepath.EvalSymlinks(dir)
	if err != nil {
		canon = dir
	}
	for _, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() || info.Path == "" {
			continue
		}
		root, err := filepath.EvalSymlinks(info.Path)
		if err != nil {
			root = info.Path
		}
		inst := filepath.Join(filepath.Dir(root), "instances")
		for _, base := range []string{root, inst} {
			if canon == base || strings.HasPrefix(canon, base+string(filepath.Separator)) {
				for name, si := range cfg.Sessions {
					if si == info {
						return name
					}
				}
			}
		}
	}
	return ""
}

// gitHostHooksDir — host-owned hooks-каталог для git-операций в
// container-контуре сессии: <container-base>/git-hooks/<leaf>.
// База контейнера (родитель смонтированных gp-home/home/workdir) —
// host-side, контейнер туда не пишет. Для repo root leaf = "_root"
// (каталог никогда не наполняется → хуков нет); для worktree-инстанса
// installInstanceCommitHook кладёт туда pre-commit сам.
func gitHostHooksDir(cfg *Config, dir string) string {
	session := gitDirContainerSession(cfg, dir)
	if session == "" {
		return ""
	}
	base, _, _ := container.SessionDirs(paths.Home(), session)
	leaf := "_root"
	root, err := filepath.EvalSymlinks(cfg.Sessions[session].Path)
	if err != nil {
		root = cfg.Sessions[session].Path
	}
	inst := filepath.Join(filepath.Dir(root), "instances")
	canon, err := filepath.EvalSymlinks(dir)
	if err != nil {
		canon = dir
	}
	if canon != root && strings.HasPrefix(canon, inst+string(filepath.Separator)) {
		leaf = filepath.Base(canon)
	}
	return filepath.Join(base, "git-hooks", leaf)
}

// gitSandboxFlags — флаги -c для git в container-контуре (пустой
// слайс = каталог доверенный, семантика прежняя). hooksPath — строго
// host-owned; fsmonitor off; каждый filter.<name> из конфига репо
// перекрыт: smudge/clean → cat (идентичность), process/required — off.
func gitSandboxFlags(cfg *Config, dir string) []string {
	hooksDir := gitHostHooksDir(cfg, dir)
	if hooksDir == "" {
		return nil
	}
	flags := []string{
		"-c", "core.hooksPath=" + hooksDir,
		"-c", "core.fsmonitor=false",
	}
	for _, name := range gitRepoFilterNames(dir) {
		flags = append(flags,
			"-c", "filter."+name+".smudge=cat",
			"-c", "filter."+name+".clean=cat",
			"-c", "filter."+name+".process=",
			"-c", "filter."+name+".required=false",
		)
	}
	return flags
}

// gitRepoFilterNames — имена filter.<name> из конфига репозитория
// (config --get-regexp резолвит include.path). Чтение конфига код не
// исполняет — вызов безопасен на недоверенном репо. Перечисляем на
// каждый git-вызов: контейнер может править конфиг в любой момент,
// кэш был бы TOCTOU-окном.
func gitRepoFilterNames(dir string) []string {
	cmd := exec.Command("git", "-C", dir, "config", "--get-regexp", `^filter\.`)
	cmd.Env = append(os.Environ(), gitSandboxEnv...)
	out, err := cmd.Output()
	if err != nil {
		return nil // нет фильтров или не репо — перекрывать нечего
	}
	seen := map[string]bool{}
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		key, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		rest, ok := strings.CutPrefix(key, "filter.")
		if !ok {
			continue
		}
		// Имя — между префиксом и известным суффиксом: Cut по первой
		// точке ломался бы на именах с точкой (filter.a.b.clean) и
		// давал бы обход перекрытия.
		name := ""
		for _, suffix := range []string{".smudge", ".clean", ".process", ".required"} {
			if n, ok := strings.CutSuffix(rest, suffix); ok {
				name = n
				break
			}
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}
