package main

// container_session.go — вайринг Docker-сессий: план
// контейнера, фильтрованный конфиг, сидинг per-session HOME, запуск pane
// через tmuxx.CreateContainerSession, stop-helper и doctor-сверка.
//
// Host-сессии (Container == nil/false) идут прежним путём без изменений.
// GODPACK_HOME контейнера — per-session: логи/состояние других сессий и
// токены других бэкендов в контейнер не попадают (Q3).

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

// containerGodpackPath — путь godpack внутри контейнера (ro-mount).
const containerGodpackPath = "/usr/local/bin/godpack"

// linuxGodpackPath — host-путь кросс-собранного Linux-бинаря; deploy.sh
// кладёт его рядом с host-бинарей (~/bin).
func linuxGodpackPath() string {
	dir := filepath.Dir(godpackPath)
	if dir == "." || dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "bin")
		}
	}
	return filepath.Join(dir, container.LinuxBinaryName(runtime.GOARCH))
}

// containerSpecFor собирает план контейнера для сессии.
func containerSpecFor(cfg *Config, name, workDir string) (container.Spec, error) {
	if cfg == nil {
		return container.Spec{}, fmt.Errorf("container: no config")
	}
	info := cfg.Sessions[name]
	if info == nil || !info.ContainerEnabled() {
		return container.Spec{}, fmt.Errorf("container: сессия %q не в контейнерном режиме", name)
	}
	image := cfg.Container.Image
	if image == "" {
		image = container.DefaultImage
	}
	_, gpHome, sessionHome := container.SessionDirs(paths.Home(), name)
	base := filepath.Dir(gpHome)
	spec := container.Spec{
		Name:        container.SafeName(name),
		Image:       image,
		WorkDir:     workDir,
		GodpackHome: gpHome,
		SessionHome: sessionHome,
		LinuxBinary: linuxGodpackPath(),
		Memory:      cfg.Container.Limits.Memory,
		CPUs:        cfg.Container.Limits.CPUs,
		PidsLimit:   cfg.Container.Limits.Pids,
		//: seccomp-профиль (audit's beta F1–F3). Файл пишется
		// в prepareContainerState; docker CLI передаёт содержимое демону.
		SeccompProfile: filepath.Join(base, container.SeccompProfileName),
	}
	//: egress=proxy — контейнер во внутренней сети агентов,
	// наружу через squid-прокси (спека прокси — egressSpecFor).
	if cfg.ContainerEgressMode() == "proxy" {
		egress := egressSpecFor(cfg).WithDefaults()
		spec.Egress = &container.EgressNetSpec{
			Network:  egress.Network,
			ProxyURL: egress.ProxyURL(),
		}
	}
	return spec, nil
}

// prepareContainerState создаёт per-session каталоги, фильтрованный
// конфиг и сидирует .claude.json (onboarding/trust) ДО первого запуска:
// иначе pane встаёт на first-run диалогах (P0 finding).
func prepareContainerState(cfg *Config, name string, spec container.Spec) error {
	for _, dir := range []string{
		spec.GodpackHome,
		spec.SessionHome,
		filepath.Join(spec.GodpackHome, ".godpack-logs"),
		filepath.Join(spec.SessionHome, "bin"),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("container: mkdir %s: %w", dir, err)
		}
	}
	//: цель ro-mount'а linux-бинаря для commit-хуков
	// ("$HOME/bin/godpack") — файл-заглушка обязан существовать до
	// docker run, иначе docker создаст на его месте каталог.
	stub := filepath.Join(spec.SessionHome, "bin", "godpack")
	if _, err := os.Stat(stub); os.IsNotExist(err) {
		if err := os.WriteFile(stub, nil, 0600); err != nil {
			return fmt.Errorf("container: stub %s: %w", stub, err)
		}
	}
	//: seccomp-профиль сессии (идемпотентно; содержимое —
	// константа пакета container).
	if spec.SeccompProfile != "" {
		if err := os.WriteFile(spec.SeccompProfile, []byte(container.SeccompProfile), 0600); err != nil {
			return fmt.Errorf("container: seccomp profile: %w", err)
		}
	}
	if err := writeContainerConfig(cfg, name, filepath.Join(spec.GodpackHome, ".godpack.json")); err != nil {
		return err
	}
	if err := seedContainerClaudeHome(spec.SessionHome, spec.WorkDir); err != nil {
		return err
	}
	return installContainerHooks(spec.SessionHome)
}

// installContainerHooks ставит godpack-хуки в per-session HOME до первого
// запуска. Без них Claude в контейнере работает, но ответы не уходят в
// Telegram/event log (P0 ставил их вручную `godpack install`).
func installContainerHooks(sessionHome string) error {
	oldHome, hadHome := os.LookupEnv("HOME")
	if err := os.Setenv("HOME", sessionHome); err != nil {
		return fmt.Errorf("container: set HOME for hooks: %w", err)
	}
	defer func() {
		if hadHome {
			_ = os.Setenv("HOME", oldHome)
		} else {
			_ = os.Unsetenv("HOME")
		}
	}()
	if err := claudecode.InstallHooks(containerGodpackPath, hookSpecTable()); err != nil {
		return fmt.Errorf("container: install hooks: %w", err)
	}
	// skipDangerousModePermissionPrompt — тот же флаг, что в host
	// ~/.claude/settings.json: без него --dangerously-skip-permissions
	// показывает диалог подтверждения bypass-режима.
	settingsPath := filepath.Join(sessionHome, ".claude", "settings.json")
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return fmt.Errorf("container: read settings: %w", err)
	}
	settings := map[string]interface{}{}
	if err := json.Unmarshal(data, &settings); err != nil {
		return fmt.Errorf("container: parse settings: %w", err)
	}
	settings["skipDangerousModePermissionPrompt"] = true
	data, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("container: marshal settings: %w", err)
	}
	if err := os.WriteFile(settingsPath, data, 0600); err != nil {
		return fmt.Errorf("container: write settings: %w", err)
	}
	return nil
}

// containerHostGateway — hostname, через который контейнер достаёт
// loopback хоста. Docker Desktop (macOS) пробрасывает host.docker.internal
// на loopback-сервисы хоста (проверено live 2026-11-22: LiteLLM на
// 127.0.0.1:4000 отвечает из контейнера). Listener работает только на
// macOS, поэтому Linux-семантика (--add-host host-gateway) не требуется.
const containerHostGateway = "host.docker.internal"

// rewriteLoopbackEnv — loopback URL в env backend'а из контейнера
// недостижимы (127.0.0.1 внутри = сам контейнер): переписываем host на
// host.docker.internal. Возвращает копию env и
// список переписанных ключей (для лога). Не-URL и не-loopback значения не
// трогаются (токены, имена моделей).
func rewriteLoopbackEnv(env map[string]string) (map[string]string, []string) {
	var rewritten []string
	out := make(map[string]string, len(env))
	for k, v := range env {
		out[k] = v
		if !config.IsLoopbackURL(v) {
			continue
		}
		u, err := url.Parse(strings.TrimSpace(v))
		if err != nil || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		host := containerHostGateway
		if port != "" {
			host += ":" + port
		}
		u.Host = host
		out[k] = u.String()
		rewritten = append(rewritten, k)
	}
	return out, rewritten
}

// writeContainerConfig — фильтрованный ro-конфиг контейнера: только эта
// сессия и её backend, без токенов других бэкендов и без чужих сессий.
// BotToken с НЕ копируется: доставка уведомлений из
// контейнера идёт через pins call-мост (container_pins_bridge.go) на
// host, где токен настоящий; ChatID/GroupID остаются как идентичность
// и адресация. Loopback URL backend'а переписываются на
// host.docker.internal — иначе панель молча мёртвая.
func writeContainerConfig(cfg *Config, name, path string) error {
	info := cfg.Sessions[name]
	if info == nil {
		return fmt.Errorf("container: session %q not found", name)
	}
	backend := info.Backend
	if backend == "" {
		backend = cfg.DefaultBackend
	}
	var backends map[string]map[string]string
	if backend != "" {
		// Градация: внутрь контейнера едет уже смерженный env
		// под полным адресом "qwen/flash" — models-карта в filtered-конфиг
		// не копируется.
		if env := config.ResolveBackendEnvByName(cfg, backend); env != nil {
			filtered, rewritten := rewriteLoopbackEnv(env)
			if len(rewritten) > 0 {
				log.Printf("[godpack] container %s: backend %q loopback URL → %s (%s)",
					name, backend, containerHostGateway, strings.Join(rewritten, ","))
			}
			backends = map[string]map[string]string{backend: filtered}
		}
	}
	clone := *info
	if info.Container != nil {
		c := *info.Container
		clone.Container = &c
	}
	//: политика gated должна доехать до контейнера — иначе
	// runClaudeRaw внутри видит дефолт full и включает bypass. Копируем
	// только owner + политику своего проекта (без чужих проектов).
	perms := config.PermissionsConfig{Owner: cfg.Permissions.Owner}
	if pp, ok := permissionPolicyForSession(cfg, name); ok {
		perms.Projects = map[string]config.ProjectPermissions{name: pp}
	}
	filtered := &Config{
		// BotToken не копируем: боевой токен не покидает host.
		ChatID:         cfg.ChatID,
		GroupID:        cfg.GroupID,
		Enabled:        cfg.Enabled,
		DefaultBackend: backend,
		Backends:       backends,
		Sessions:       map[string]*SessionInfo{name: &clone},
		Instance:       cfg.Instance,
		Interpreter:    cfg.Interpreter,
		Permissions:    perms,
	}
	data, err := json.MarshalIndent(filtered, "", "  ")
	if err != nil {
		return fmt.Errorf("container: marshal filtered config: %w", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("container: write filtered config: %w", err)
	}
	return nil
}

// seedContainerClaudeHome — .claude.json на чистом HOME: onboarding
// (theme/security notes) и trust проекта. Существующие ключи сохраняются.
func seedContainerClaudeHome(sessionHome, workDir string) error {
	path := filepath.Join(sessionHome, ".claude.json")
	root := map[string]interface{}{}
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &root) != nil {
			root = map[string]interface{}{}
		}
	}
	root["hasCompletedOnboarding"] = true
	root["lastOnboardingVersion"] = container.ClaudeCLIVersion
	// P0 finding: --dangerously-skip-permissions в контейнере показывает
	// диалог подтверждения bypass-режима. Флаг принятия живёт в user
	// config; без него pane стоит на диалоге и промпт не доходит.
	root["bypassPermissionsModeAccepted"] = true
	projects, _ := root["projects"].(map[string]interface{})
	if projects == nil {
		projects = map[string]interface{}{}
	}
	entry, _ := projects[workDir].(map[string]interface{})
	if entry == nil {
		entry = map[string]interface{}{}
	}
	entry["hasTrustDialogAccepted"] = true
	projects[workDir] = entry
	root["projects"] = projects
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return fmt.Errorf("container: marshal .claude.json: %w", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("container: write .claude.json: %w", err)
	}
	return nil
}

// containerHarnessError — контейнерная сессия в P1.3 поддерживает только
// claudecode. Проверка обязана стоять ДО generic/opencode-веток в путях
// старта (review P1.3): иначе такой harness молча запустится на хосте,
// мимо startContainerPane-гварда.
func containerHarnessError(info *SessionInfo) error {
	return containerHarnessErrorFor(info, "")
}

// containerHarnessErrorFor учитывает и явный requested harness (аргумент
// start/spawn), а не только поле сессии: иначе container+claudecode можно
// обойти вызовом `godpack start … generic` / spawn с req.Harness=generic.
func containerHarnessErrorFor(info *SessionInfo, requested string) error {
	if info == nil || !info.ContainerEnabled() {
		return nil
	}
	h := requested
	if h == "" {
		h = sessionHarness(info)
	}
	// P3: generic в контейнере поддержан (свой путь старта); opencode
	// (server-режим) требует портов — отказ v2.
	if h == "opencode" {
		return fmt.Errorf("container: opencode в контейнере не поддерживается (v2, harness=%q)", h)
	}
	return nil
}

// startClaudePane — ЕДИНАЯ точка старта claudecode-панели: container
// (docker exec) или host tmux. Сюда обязаны ходить все claudecode-пути
// (spawn, restart, auto-start из Telegram, CLI start), иначе container-
// сессия поднимется host-панелью (review P1.3, блокер 1). Host-сессия —
// прежний createTmuxSession без изменений.
// Seams для тестов маршрутизации (review P1.3, блокер 1).
var (
	startContainerPaneFn = startContainerPane
	createTmuxSessionFn  = createTmuxSession
	containerStopFn      = container.Stop
	containerAvailableFn = container.Available
	//: шов ensure прокси для тестов гварда (без реального
	// LiteLLM).
	proxyEnsureSessionFn = proxyEnsureSession
	//: шов fail-closed ensure egress-прокси (P3).
	containerEnsureEgressFn = container.EnsureEgress
	//: шов spawn-гейта «уровень применён» (reconcile).
	egressSpawnGateFn = applyEgressForSpawn
)

// newContainerRef — контейнерный профиль для sugar-поверхности
// (`/new docker:NAME`, `godpack start --docker`).
func newContainerRef() *config.ContainerRef {
	return &config.ContainerRef{Enabled: true}
}

// preconfigureContainerSession — sugar `--docker`: включить контейнерный
// профиль ДО создания топика/сессии. Docker недоступен → ошибка без
// побочных эффектов.
func preconfigureContainerSession(name string) error {
	if name == "" {
		return fmt.Errorf("docker: пустое имя сессии")
	}
	if err := containerAvailableFn(); err != nil {
		return err
	}
	return withConfigUpdate(func(c *Config) error {
		if c.Sessions == nil {
			c.Sessions = make(map[string]*SessionInfo)
		}
		info := c.Sessions[name]
		if info == nil {
			info = &SessionInfo{}
			c.Sessions[name] = info
		}
		info.Container = newContainerRef()
		return nil
	})
}

// parseStartArgs — `godpack start [--docker] <name> <dir> <prompt> [harness]`.
func parseStartArgs(args []string) (docker bool, rest []string) {
	if len(args) > 0 && args[0] == "--docker" {
		return true, args[1:]
	}
	return false, args
}

// parseNewArgs — `/new [docker:][gen:|oc:]<name>` (sugar поверх канона
// `sessions.<name>.container`). Возвращает rest (имя/путь), docker и
// harness.
func parseNewArgs(raw string) (rest string, docker bool, harness string) {
	rest = strings.TrimSpace(raw)
	harness = "claudecode"
	if strings.HasPrefix(rest, "docker:") {
		docker = true
		rest = strings.TrimPrefix(rest, "docker:")
	}
	switch {
	case strings.HasPrefix(rest, "oc:"):
		harness = "opencode"
		rest = strings.TrimPrefix(rest, "oc:")
	case strings.HasPrefix(rest, "gen:"):
		harness = "generic"
		rest = strings.TrimPrefix(rest, "gen:")
	}
	return rest, docker, harness
}

// inheritContainerProfile — child наследует контейнерный профиль parent'а
// : контейнерный mother не должен порождать host-ребёнка.
// Явно заданный профиль ребёнка (Container != nil) не перетирается; копия
// глубокая, чтобы правки ребёнка не меняли parent.
func inheritContainerProfile(child, parent *SessionInfo) {
	if child == nil || parent == nil || parent.Container == nil || child.Container != nil {
		return
	}
	c := *parent.Container
	child.Container = &c
}

func startClaudePane(cfg *Config, name, workDir, tmuxName string, continueSession bool) error {
	if cfg != nil {
		if info := cfg.Sessions[name]; info != nil && info.ContainerEnabled() {
			return startContainerPaneFn(cfg, name, workDir, continueSession)
		}
	}
	// Единая точка P2: все host-панели (7 вызовов) поднимают шлюз до pane.
	if err := proxyEnsureSession(cfg, name); err != nil {
		return fmt.Errorf("backend proxy: %w", err)
	}
	return createTmuxSessionFn(tmuxName, name, workDir, continueSession)
}

// transcriptPathForSession — единый резолвер транскрипта для host и
// container-сессии (P1.3: хост-команды читают per-session Claude HOME).
func transcriptPathForSession(name string, info *SessionInfo) string {
	if info == nil || info.Path == "" {
		return ""
	}
	if info.ContainerEnabled() {
		_, _, home := container.SessionDirs(paths.Home(), name)
		return claudecode.FindTranscriptPathInHome(info.Path, home)
	}
	// C: точный указатель, записанный SessionStart/Stop-хуком.
	// findTranscriptPath (самый свежий *.jsonl в каталоге проекта) —
	// только fallback: при двух сессиях с одним cwd он может вернуть
	// чужой транскрипт.
	if p := readTranscriptPointer(name); p != "" {
		return p
	}
	return findTranscriptPath(info.Path)
}

// gitRefMaskContent — содержимое symref-маски sibling ref:
// dangling symref enumeration молча пропускает (проверено на git 2.50:
// for-each-ref/branch/log --all без warning), прямой доступ падает
// («bad revision»), перезапись/удаление упираются в mountpoint (EBUSY).
const gitRefMaskContent = "ref: refs/godpack-masked/x\n"

// resolveContainerGitMounts — план git-mount'ов для контейнера
// (сужение —). Plain-репозиторий (.git — каталог
// внутри WorkDir) уже работает через mount проекта → nil. Worktree
// (.git — gitfile на <common>/worktrees/<child>) получает минимальный
// набор mount'ов mother .git: rw — свой gitdir, objects, каталог своей
// ветки и файл своего reflog; ro — HEAD/config/info/hooks; sibling refs
// маскируются symref-файлами. refs/logs-деревья и packed-refs НЕ
// монтируются: чужие ветки/tags/reflog'и невидимы (packed-refs может
// содержать чужие refs — поведение при его наличии: запакованные refs
// невидимы в контейнере, своя ветка ре-лоосится).
// Побочные эффекты на хосте: rw-каталоги своей ветки (refs/logs), файл
// своего reflog, re-loosen своей ветки при packed-refs, per-session
// каталог масок.
func resolveContainerGitMounts(name, workDir string) (*container.GitMounts, error) {
	fi, err := os.Stat(filepath.Join(workDir, ".git"))
	if err != nil {
		// Не git-проект вовсе — git не нужен, ошибкой не считается.
		return nil, nil
	}
	if fi.IsDir() {
		return nil, nil // plain repo: .git внутри WorkDir mount
	}
	gitdir, err := gitOutput(workDir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("git rev-parse --absolute-git-dir: %w", err)
	}
	common, err := gitOutput(workDir, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("git rev-parse --git-common-dir: %w", err)
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(workDir, common)
	}
	// Safety: монтируем только worktree-gitdir внутри common/worktrees —
	// иначе это не та топология, которую мы умеем изолировать.
	if filepath.Dir(gitdir) != filepath.Join(common, "worktrees") {
		return nil, fmt.Errorf("gitdir %q вне %s/worktrees", gitdir, common)
	}
	gm := &container.GitMounts{GitDir: gitdir, CommonDir: common}
	// rw — только каталог своей ветки (refs/heads/inst) и файл её reflog.
	// Detached HEAD: rw-каталога нет, commit упадёт явно (не молча).
	if ref, serr := gitOutput(workDir, "symbolic-ref", "-q", "HEAD"); serr == nil && ref != "" {
		gm.RefDir = filepath.Dir(ref)
		gm.RefName = ref
		//: packed-refs в контейнер не монтируется — своя ветка
		// обязана быть loose, иначе в контейнере она невидима (HEAD не
		// резолвится). Re-loosen только СВОЕЙ ветки прямой записью
		// loose-файла (update-ref тем же значением — no-op, loose-файл не
		// создаётся, проверено на git 2.50); чужие refs остаются
		// запакованными и невидимыми.
		looseRef := filepath.Join(common, ref)
		if fileExists(filepath.Join(common, "packed-refs")) && !fileExists(looseRef) {
			sha, rerr := gitOutput(workDir, "rev-parse", "--verify", ref)
			if rerr != nil || sha == "" {
				return nil, fmt.Errorf("re-loosen %s: rev-parse: %w", ref, rerr)
			}
			if err := os.MkdirAll(filepath.Dir(looseRef), 0o755); err != nil {
				return nil, fmt.Errorf("mkdir %s: %w", filepath.Dir(looseRef), err)
			}
			if err := os.WriteFile(looseRef, []byte(sha+"\n"), 0o644); err != nil {
				return nil, fmt.Errorf("re-loosen %s: %w", ref, err)
			}
		}
		for _, d := range []string{
			filepath.Join(common, gm.RefDir),
			filepath.Join(common, "logs", gm.RefDir),
		} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return nil, fmt.Errorf("mkdir %s: %w", d, err)
			}
		}
		// Файл своего reflog обязан существовать до docker run: bind-mount
		// файла требует источник (иначе docker создаст на его месте
		// каталог — как со stub-бинарём в prepareContainerState).
		reflog := filepath.Join(common, "logs", ref)
		if !fileExists(reflog) {
			if err := os.WriteFile(reflog, nil, 0o644); err != nil {
				return nil, fmt.Errorf("reflog %s: %w", reflog, err)
			}
		}
		// Sibling refs — loose-файлы в каталоге своей ветки: маскируем
		// symref-mount'ами. Читаем каталог (а не for-each-ref), чтобы
		// маскировать только реально существующие файлы: bind-mount на
		// несуществующую цель заставил бы docker создать её в общем
		// refs-каталоге. Вложенные подкаталоги (ветки вида inst/a/b —
		// instanceNameRE таких не даёт) не маскируются.
		entries, rerr := os.ReadDir(filepath.Join(common, gm.RefDir))
		if rerr != nil {
			return nil, fmt.Errorf("read %s: %w", gm.RefDir, rerr)
		}
		for _, e := range entries {
			if e.IsDir() || filepath.Join(gm.RefDir, e.Name()) == ref {
				continue
			}
			gm.MaskRefs = append(gm.MaskRefs, e.Name())
		}
		if len(gm.MaskRefs) > 0 {
			base, _, _ := container.SessionDirs(paths.Home(), name)
			gm.MaskDir = filepath.Join(base, "git-refs-mask")
			// Маски пересоздаём с нуля: устаревшая маска удалённого
			// sibling'а — тот же риск создания цели docker'ом.
			if err := os.RemoveAll(gm.MaskDir); err != nil {
				return nil, fmt.Errorf("clean mask dir: %w", err)
			}
			if err := os.MkdirAll(gm.MaskDir, 0o700); err != nil {
				return nil, fmt.Errorf("mask dir: %w", err)
			}
			for _, sib := range gm.MaskRefs {
				if err := os.WriteFile(filepath.Join(gm.MaskDir, sib),
					[]byte(gitRefMaskContent), 0o600); err != nil {
					return nil, fmt.Errorf("mask %s: %w", sib, err)
				}
			}
		}
	}
	if hooks := filepath.Join(common, "godpack-hooks", filepath.Base(workDir)); dirExists(hooks) {
		gm.HooksDir = hooks
	}
	if dirExists(filepath.Join(common, "info")) {
		gm.HasInfo = true
	}
	return gm, nil
}

func dirExists(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// startContainerPane — ensure контейнер + tmux-pane с docker exec.
// Docker недоступен/бинарь не той сборки → понятная ошибка, host-сессии
// не затрагиваются.
func startContainerPane(cfg *Config, name, workDir string, continueSession bool) error {
	//: delete-гонка — deliver-автостарт не должен
	// пересоздавать контейнер удаляемой/удалённой сессии.
	if err := containerStartGuard(cfg, name); err != nil {
		return err
	}
	spec, err := containerSpecFor(cfg, name, workDir)
	if err != nil {
		return err
	}
	// P1.3 supports claudecode only: generic/opencode в контейнере не
	// должны молча стартовать claudecode (review P1.3, блокер 2).
	if h := sessionHarness(cfg.Sessions[name]); h != "claudecode" {
		return fmt.Errorf("container: P1.3 поддерживает только claudecode (harness=%q)", h)
	}
	//: loopback-backend'ы (gateway на LiteLLM или direct
	// вроде omlx) из контейнера достижимы через host.docker.internal —
	// filtered config переписывает URL (writeContainerConfig). Gateway:
	// поднять прокси ДО старта панели. Orphan (loopback без прокси и без
	// direct-маркера): честный отказ — гарантировать сервис некому.
	// Без rewrite это был режим «молча мёртвая панель».
	if err := proxyEnsureSessionFn(cfg, name); err != nil {
		return fmt.Errorf("container: backend proxy: %w", err)
	}
	if err := containerAvailableFn(); err != nil {
		return err
	}
	//: egress=proxy — fail-closed: без живого прокси агент в
	// internal-сети останется без сети, поэтому spawn отказываем ДО
	// prepare/EnsureRunning (P3). Режим off — прежнее поведение.
	if err := ensureEgressBeforeContainer(cfg, spec); err != nil {
		return err
	}
	if err := container.CheckBinary(spec.LinuxBinary, buildHash); err != nil {
		return err
	}
	//: worktree-ребёнок (.git — gitfile) без mount'ов mother
	// .git не может пользоваться git. Ошибка резолва не блокирует spawn —
	// это поведение «как до 153» (контейнер без git), но с предупреждением.
	if gm, err := resolveContainerGitMounts(name, workDir); err != nil {
		log.Printf("[godpack] WARNING: container %s: git mounts: %v (git в контейнере может не работать)", name, err)
	} else {
		spec.Git = gm
	}
	if err := prepareContainerState(cfg, name, spec); err != nil {
		return err
	}
	if err := container.EnsureRunning(spec.RunArgs()); err != nil {
		return err
	}
	//: fail-closed расширение — уровень сессии обязан
	// примениться к прокси ДО старта pane (иначе агент без сети или с
	// чужой политикой). Режим off — no-op.
	if err := egressSpawnGateFn(cfg, name); err != nil {
		return err
	}
	return tmuxx.CreateContainerSession(sessionName(name), name, workDir,
		spec.ContainerName(), containerGodpackPath, continueSession)
}

// stopContainerForTmux — после kill tmux погасить контейнер сессии:
// процесс внутри контейнера переживает смерть exec-клиента (P0), поэтому
// одного tmux kill недостаточно. Ошибки — best-effort с логом.
func stopContainerForTmux(tmuxName string, cfg *Config) {
	if cfg == nil {
		return
	}
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		if sessionName(name) == tmuxName {
			if err := containerStopFn(container.SafeName(name)); err != nil {
				log.Printf("[godpack] WARNING: container stop %s: %v", name, err)
			}
			return
		}
	}
}

// containerDiagnostics — сверка контейнеров с конфигом для doctor.
// Возвращает строки проблем и ok=false, если что-то не так. Зависимости
// инжектятся (available/list) — тестируется без docker.
func containerDiagnostics(cfg *Config, available func() error, list func() ([]string, error)) (lines []string, ok bool) {
	var configured []string
	if cfg != nil {
		for name, info := range cfg.Sessions {
			if info != nil && info.ContainerEnabled() {
				configured = append(configured, container.SafeName(name))
			}
		}
	}
	if len(configured) == 0 {
		return nil, true
	}
	if err := available(); err != nil {
		return []string{"❌ " + err.Error()}, false
	}
	have, err := list()
	if err != nil {
		return []string{"❌ " + err.Error()}, false
	}
	orphans, missing := container.Classify(have, configured)
	if len(orphans) == 0 && len(missing) == 0 {
		return nil, true
	}
	if len(orphans) > 0 {
		lines = append(lines, "⚠️  контейнер без сессии: "+strings.Join(orphans, ", "))
	}
	if len(missing) > 0 {
		lines = append(lines, "⚠️  сессия без контейнера: "+strings.Join(missing, ", "))
	}
	return lines, false
}

// checkContainers — doctor-секция контейнерных сессий. Host-only установка
// (нет container-сессий) — молча, docker не требуется.
func checkContainers() bool {
	cfg := currentConfig()
	active := false
	if cfg != nil {
		for _, info := range cfg.Sessions {
			if info != nil && info.ContainerEnabled() {
				active = true
				break
			}
		}
	}
	if !active {
		return true
	}
	lines, ok := containerDiagnostics(cfg, container.Available, container.ListSessions)
	if ok {
		fmt.Println("containers......... ✅")
		return true
	}
	for _, line := range lines {
		fmt.Printf("containers......... %s\n", line)
	}
	return false
}

// ensureEgressBeforeContainer — общий fail-closed гейт egress (
// P3): при spec.Egress != nil прокси обязан быть жив ДО
// prepare/EnsureRunning, иначе контейнер в internal-сети останется без
// сети (тихий no-network вместо понятного отказа). Единый для
// claudecode- и generic-путей спавна; режим off (Egress == nil) — no-op.
func ensureEgressBeforeContainer(cfg *Config, spec container.Spec) error {
	if spec.Egress == nil {
		return nil
	}
	if err := containerEnsureEgressFn(egressSpecFor(cfg)); err != nil {
		return fmt.Errorf("container: egress-прокси недоступен: %w", err)
	}
	return nil
}

// egressSpecFor — спека прокси из конфига. Имя/сеть не
// настраиваются (константы пакета); образ/порт — из container.egress_*.
// LogDir — всегда host-каталог ~/.godpack-logs/egress (P5: access.log
// должен переживать контейнер и читаться watcher'ом/doctor).
// ConfDir — каталог сгенерированной политики рядом с
// логами; монтируется ro в прокси.
func egressSpecFor(cfg *Config) container.EgressSpec {
	spec := container.EgressSpec{LogDir: egressLogDir(), ConfDir: egressConfDir()}
	if cfg != nil {
		spec.Image = cfg.Container.EgressImage
		spec.Port = cfg.Container.EgressPort
	}
	return spec
}

// egressDiagnostics — статус egress-прокси для doctor.
// Read-only; зависимость инжектится — тестируется без docker.
func egressDiagnostics(cfg *Config, status func(container.EgressSpec) container.EgressStatus) (lines []string, ok bool) {
	st := status(egressSpecFor(cfg))
	if st.NetworkOK && st.Running && st.Healthy {
		return nil, true
	}
	// B4: у контейнеров --restart=unless-stopped — после
	// ребута docker поднимает агентов и прокси мимо godpack-гейта; если
	// прокси не healthy, спавны блокируются (fail-closed), а поднятые
	// ребутом агенты сидят без сети. Авто-ремедиации нет — только
	// предупреждение.
	return []string{"❌ " + st.Detail,
		"⚠️  прокси не healthy — спавны заблокированы; после ребута docker проверьте egress до рестарта сессий"}, false
}

// containerNetworkMismatches — запущенные контейнеры сессий не в сети
// агентов (миграция: созданы до egress=proxy на bridge;
// EnsureRunning живой контейнер не пересоздаёт — только doctor видит).
// Ошибки docker (недоступен/контейнер пропал) — молча пропускаем: основной
// статус прокси уже показан egressDiagnostics.
func containerNetworkMismatches(cfg *Config, list func() ([]string, error), networks func(string) ([]string, error)) []string {
	have, err := list()
	if err != nil {
		return nil
	}
	var mismatched []string
	for _, s := range have {
		nets, err := networks(container.ContainerName(s))
		if err != nil {
			continue
		}
		inAgents := false
		for _, n := range nets {
			if n == container.AgentsNetwork {
				inAgents = true
				break
			}
		}
		if !inAgents {
			mismatched = append(mismatched, s)
		}
	}
	return mismatched
}

// egressLevelLines — уровни egress для doctor: глобальный
// дефолт и эффективный уровень каждой контейнерной сессии (override
// помечается). Чистая функция — тестируется без docker.
func egressLevelLines(cfg *Config) []string {
	if cfg == nil {
		return nil
	}
	def := cfg.ContainerEgressLevel()
	var overridden []string
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		eff := cfg.SessionEgressLevel(name)
		if info.EgressLevel != "" {
			overridden = append(overridden, fmt.Sprintf("%s=%s", name, eff))
		}
	}
	sort.Strings(overridden)
	line := "уровни: default=" + def
	if len(overridden) > 0 {
		line += "; override: " + strings.Join(overridden, ", ")
	}
	return []string{line}
}

// checkEgress — doctor-секция egress-прокси. Только в режиме
// proxy: при off поведение прежнее, проверять нечего. Неизвестное значение
// container.egress — предупреждение (действует безопасный off).
func checkEgress() bool {
	cfg := currentConfig()
	if cfg == nil {
		return true
	}
	if cfg.ContainerEgressMode() != "proxy" {
		if raw := cfg.Container.Egress; raw != "" && raw != "off" {
			fmt.Printf("egress............. ⚠️  неизвестный container.egress %q (действует off)\n", raw)
			return false
		}
		return true
	}
	okAll := true
	//: уровни egress сессий (none|locked|open) — часть
	// doctor-картины сетевой границы.
	for _, line := range egressLevelLines(cfg) {
		fmt.Printf("egress............. %s\n", line)
	}
	lines, ok := egressDiagnostics(cfg, container.EgressStatusOf)
	if ok {
		// P5: счётчик deny-хитов по хвосту access.log (наблюдаемость
		// попыток обхода границы). Лог ещё не создан — считаем нулём.
		denied, derr := countEgressDenied(egressAccessLogPath())
		if derr != nil {
			fmt.Printf("egress............. ✅ (access.log: %v)\n", derr)
		} else {
			fmt.Printf("egress............. ✅ (deny-хитов: %d)\n", denied)
		}
	} else {
		for _, line := range lines {
			fmt.Printf("egress............. %s\n", line)
		}
		okAll = false
	}
	// P6: миграция — живые контейнеры, созданные до egress=proxy, остаются
	// на старом bridge с открытым egress'ом (EnsureRunning не пересоздаёт).
	for _, s := range containerNetworkMismatches(cfg, container.ListSessions, container.ContainerNetworks) {
		fmt.Printf("egress............. ⚠️  контейнер %s не в сети %s (миграция): docker rm -f %s + restart\n",
			s, container.AgentsNetwork, container.ContainerName(s))
		okAll = false
	}
	return okAll
}

// permissionPolicyForSession — политика доступа для filtered config
// : container-child `<base>--iNNN` наследует политику
// mother-проекта, если собственной нет — gated не должен превращаться в
// bypass внутри контейнера ребёнка. Своя политика ребёнка приоритетна.
func permissionPolicyForSession(cfg *Config, name string) (config.ProjectPermissions, bool) {
	if cfg == nil {
		return config.ProjectPermissions{}, false
	}
	if pp, ok := cfg.Permissions.Projects[name]; ok {
		return pp, true
	}
	base := instanceBaseName(name)
	if base == "" {
		return config.ProjectPermissions{}, false
	}
	pp, ok := cfg.Permissions.Projects[base]
	if !ok {
		return config.ProjectPermissions{}, false
	}
	return inheritProjectPermissions(pp, base, name), true
}

// inheritProjectPermissions — копия политики base под именем child:
// project-поля (agent/pins) + session-override base → child. Live-конфиг не
// мутируется (map/slices копируются).
func inheritProjectPermissions(pp config.ProjectPermissions, base, child string) config.ProjectPermissions {
	out := pp
	out.Pins.Deny = append([]string(nil), pp.Pins.Deny...)
	out.Pins.Dangerous = append([]string(nil), pp.Pins.Dangerous...)
	if len(pp.Sessions) > 0 {
		out.Sessions = make(map[string]config.SessionPermissions, len(pp.Sessions)+1)
		for k, v := range pp.Sessions {
			out.Sessions[k] = v
		}
		if sp, ok := pp.Sessions[base]; ok {
			out.Sessions[child] = sp
		}
	}
	return out
}

// instanceBaseName — mother-имя для child-сессии `<base>--iNNN`
// (единый парсер — instances.BaseSession; P3: используется и policy-слоем).
func instanceBaseName(name string) string {
	return instances.BaseSession(name)
}
