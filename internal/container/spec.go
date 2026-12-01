package container

// spec.go — план контейнера сессии: имя, образ, mount'ы.
// Проект и все каталоги монтируются по ТЕМ ЖЕ абсолютным путям, что на
// хосте: cwd-резолв хуков (findSessionByCwd), транскрипты и ссылки
// работают без маппинга. GODPACK_HOME — per-session (никакого доступа к
// логам/токенам других сессий); фильтрованный конфиг лежит внутри него.

import (
	"path/filepath"
	"strconv"
	"strings"
)

// Дефолтные ресурсные лимиты контейнера: runaway-агент не
// должен исчерпать ресурсы хоста. Переопределяются через
// config.container.limits; пустые значения Spec = дефолты.
const (
	DefaultMemory    = "768m" //: измеренный минимум полноценной работы (pack W1–W3 в 1.2× базовой)
	DefaultCPUs      = "2"
	DefaultPidsLimit = 512
)

// Spec — параметры контейнера одной сессии.
type Spec struct {
	Name        string // имя сессии (короткое)
	Image       string
	WorkDir     string // проект; тот же абсолютный путь на хосте и внутри
	GodpackHome string // GODPACK_HOME сессии (per-session, тот же путь)
	SessionHome string // HOME агента (per-session, тот же путь)
	LinuxBinary string // host-путь godpack-linux-<arch>
	Memory      string // лимит памяти ("768m"); пусто = DefaultMemory
	CPUs        string // лимит CPU ("2"); пусто = DefaultCPUs
	PidsLimit   int64  // лимит pid'ов; 0 = DefaultPidsLimit
	Git         *GitMounts
	// SeccompProfile — host-путь seccomp-профиля (аудит beta
	// F1–F3); пусто = без профиля. Пишется prepareContainerState из
	// container.SeccompProfile; CLI передаёт содержимое демону.
	SeccompProfile string
	// Egress — сетевая политика: nil = прежнее поведение
	// (дефолтный bridge, egress открыт); задано = internal-сеть агентов +
	// proxy-env. Fail-closed гарантирует вызывающий (EnsureEgress до
	// spawn): сеть без живого прокси = сессия без сети.
	Egress *EgressNetSpec
}

// EgressNetSpec — сетевые параметры контейнера в режиме egress=proxy.
type EgressNetSpec struct {
	Network  string // internal-сеть агентов (godpack-agents)
	ProxyURL string // http://godpack-egress:3128 (имя резолвит DNS сети)
}

// GitMounts — mount'ы mother-репозитория для работы git в контейнере
// (сужение —). Worktree ребёнка — это checkout с
// .git-gitfile на <common>/worktrees/<child>; без mount'ов любой git-вызов
// падает. Монтируем по тем же абсолютным путям, что на хосте
// (gitfile/commondir резолвятся без изменений), минимальный набор:
//
//	rw: собственный gitdir (index/HEAD/config.worktree), objects
//
// (content-addressed store — commit пишет сюда; осознанный tradeoff),
// каталог своей ветки (refs/heads/inst — commit делает lock+rename
// внутри каталога, single-file mount не подходит: rename на
// mountpoint запрещён), файл своего reflog (append без rename).
//
//	ro: HEAD, config, info, hooks-гейт, symref-маски sibling refs.
//	не монтируется: refs-дерево целиком (чужие ветки/tags матери),
//
// packed-refs (может содержать чужие refs; см.),
// logs-дерево и чужие reflog'и, worktrees/* (чужие gitdir'ы),
// hooks/, modules/.
//
// Sibling refs внутри каталога своей ветки (refs/heads/inst/<другой>)
// маскируются bind-mount'ами symref-файлов «ref: refs/godpack-masked/x»
// поверх rw-каталога: enumeration (for-each-ref/branch/log --all) молча
// пропускает dangling symref, прямой доступ (git show) ошибается, а
// удаление/перезапись sibling'а упираются в mountpoint (EBUSY) — это и
// write-граница, не только read.
type GitMounts struct {
	GitDir    string   // <common>/worktrees/<child> (rw)
	CommonDir string   // mother .git
	RefDir    string   // относительно CommonDir, напр. refs/heads/inst (rw; каталог ветки)
	RefName   string   // полное имя своей ветки (refs/heads/inst/<child>) — для reflog
	MaskDir   string   // host-каталог symref-масок sibling refs (ro поверх RefDir)
	MaskRefs  []string // имена маскируемых sibling-файлов внутри RefDir (плоские)
	HooksDir  string   // <common>/godpack-hooks/<child> (ro); пусто = нет
	HasInfo   bool     // монтировать info ro (exclude)
}

// ContainerName — имя контейнера: godpack-<session> (санитайз — у
// вызывающего).
func (s Spec) ContainerName() string { return ContainerName(s.Name) }

// ContainerName возвращает имя контейнера для сессии.
func ContainerName(session string) string { return "godpack-" + session }

// RunArgs — argv для `docker run -d` (без самих "run -d"). Программу
// контейнера задаёт вызывающий (sleep infinity).
//
// Безопасность: capabilities сброшены полностью (агенту —
// node, git, npm — capabilities не нужны), no-new-privileges, дефолтные
// ресурсные лимиты. Rootfs остаётся rw: агент пишет в кэши npm/claude
// внутри образа; user — из образа (node), чтобы не ломать custom-образы.
func (s Spec) RunArgs() []string {
	memory := s.Memory
	if memory == "" {
		memory = DefaultMemory
	}
	cpus := s.CPUs
	if cpus == "" {
		cpus = DefaultCPUs
	}
	pids := s.PidsLimit
	if pids <= 0 {
		pids = DefaultPidsLimit
	}
	args := []string{
		"--init",
		"--name", s.ContainerName(),
		"--label", SessionLabel + "=" + s.Name,
		"--restart=unless-stopped",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges:true",
		"--memory", memory,
		"--cpus", cpus,
		"--pids-limit", strconv.FormatInt(pids, 10),
		"-e", "HOME=" + s.SessionHome,
		"-e", "GODPACK_HOME=" + s.GodpackHome,
		"-e", "GODPACK_CONTAINER=1",
		"-v", mount(s.WorkDir, s.WorkDir),
		"-v", mount(s.SessionHome, s.SessionHome),
		"-v", mount(s.GodpackHome, s.GodpackHome),
	}
	//: seccomp-профиль (unshare/bpf/io_uring/keyctl/
	// userfaultfd/perf → EPERM). Файл на хосте; CLI передаёт содержимое
	// демону. Пусто = без профиля.
	if s.SeccompProfile != "" {
		args = append(args, "--security-opt", "seccomp="+s.SeccompProfile)
	}
	//: egress=proxy — контейнер во внутренней сети без прямого
	// egress'а, наружу через squid. proxy-env в ОБОИХ регистрах: curl
	// игнорирует UPPERCASE HTTP_PROXY, часть софта — lowercase (P0 грабля
	// 2). NO_PROXY — только loopback: host.docker.internal (gateway)
	// обязан идти ЧЕРЕЗ прокси — напрямую он из internal-сети недоступен.
	// Внешние DNS-имена клиент не резолвит: hostname уходит в прокси
	// (CONNECT/absolute-URI), DNS-утечки нет by design.
	if e := s.Egress; e != nil {
		args = append(args, "--network", e.Network)
		for _, kv := range []string{
			"http_proxy=" + e.ProxyURL,
			"https_proxy=" + e.ProxyURL,
			"all_proxy=" + e.ProxyURL,
			"HTTP_PROXY=" + e.ProxyURL,
			"HTTPS_PROXY=" + e.ProxyURL,
			"ALL_PROXY=" + e.ProxyURL,
			"no_proxy=localhost,127.0.0.1,::1",
			"NO_PROXY=localhost,127.0.0.1,::1",
		} {
			args = append(args, "-e", kv)
		}
	}
	// Linux-бинарь godpack — ro; тот же коммит, что listener
	// (build-hash handshake на spawn'е). Пусто = не монтировать
	// (generic harness не запускает godpack в контейнере).
	if s.LinuxBinary != "" {
		args = append(args, "-v", mountRO(s.LinuxBinary, "/usr/local/bin/godpack"))
		//: commit-хуки инстансов вызывают "$HOME/bin/godpack"
		// (скрипт общий для host и контейнера) — тот же бинарь и туда.
		// Файл-заглушка создаётся на хосте в prepareContainerState.
		args = append(args, "-v", mountRO(s.LinuxBinary,
			filepath.Join(s.SessionHome, "bin", "godpack")))
	}
	///162: git в контейнере (worktree-gitfile). Минимальный
	// набор: refs-дерево и logs-дерево целиком НЕ монтируются (чужие
	// ветки/tags/reflog'и матери невидимы); packed-refs не монтируется
	// (может содержать чужие refs). Порядок: каталог ветки rw раньше
	// symref-масок sibling'ов (маски ro поверх rw-каталога).
	if g := s.Git; g != nil {
		args = append(args,
			"-v", mount(g.GitDir, g.GitDir),
			"-v", mount(filepath.Join(g.CommonDir, "objects"), filepath.Join(g.CommonDir, "objects")),
			"-v", mountRO(filepath.Join(g.CommonDir, "HEAD"), filepath.Join(g.CommonDir, "HEAD")),
			"-v", mountRO(filepath.Join(g.CommonDir, "config"), filepath.Join(g.CommonDir, "config")),
		)
		if g.HasInfo {
			args = append(args, "-v", mountRO(filepath.Join(g.CommonDir, "info"), filepath.Join(g.CommonDir, "info")))
		}
		if g.RefDir != "" {
			// rw — каталог своей ветки: commit обновляет ref через
			// lock+rename внутри каталога, single-file mount не подходит
			// (rename на mountpoint запрещён — EBUSY).
			args = append(args,
				"-v", mount(filepath.Join(g.CommonDir, g.RefDir), filepath.Join(g.CommonDir, g.RefDir)))
			// Sibling refs — symref-маски ro поверх rw-каталога.
			for _, sib := range g.MaskRefs {
				mask := filepath.Join(g.MaskDir, sib)
				target := filepath.Join(g.CommonDir, g.RefDir, sib)
				args = append(args, "-v", mountRO(mask, target))
			}
			// Свой reflog — rw файл (append без rename, single-file mount
			// достаточно); чужие reflog'и не монтируются.
			if g.RefName != "" {
				args = append(args, "-v", mount(
					filepath.Join(g.CommonDir, "logs", g.RefName),
					filepath.Join(g.CommonDir, "logs", g.RefName)))
			}
		}
		if g.HooksDir != "" {
			args = append(args, "-v", mountRO(g.HooksDir, g.HooksDir))
		}
	}
	args = append(args, s.Image, "sleep", "infinity")
	return args
}

// SessionDirs — каталоги per-session состояния под <godpackHome>/.godpack-containers/<name>.
func SessionDirs(godpackHome, session string) (base, gpHome, sessionHome string) {
	base = filepath.Join(godpackHome, ".godpack-containers", SafeName(session))
	gpHome = filepath.Join(base, "gp-home")
	sessionHome = filepath.Join(base, "home")
	return
}

// SafeName — имя сессии, безопасное как имя контейнера/каталога.
func SafeName(session string) string {
	s := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '_'
	}, session)
	if s == "" {
		return "session"
	}
	return s
}

func mount(src, dst string) string   { return src + ":" + dst }
func mountRO(src, dst string) string { return mount(src, dst) + ":ro" }
