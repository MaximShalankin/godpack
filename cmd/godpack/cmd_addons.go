package main

// cmd_addons.go — CLI управления аддонами.
//
// Подкоманды:
//
//	godpack addons install <git-url> [--name <id>] — клон в temp →
// валидация манифеста → проверка min_core_version → установка в
// ~/.godpack-addons/<id>/. Git-аутентификация — на пользователе
// (SSH/credential helper); env GODPACK_GIT_TOKEN подставляется как
// https://<token>@… только для HTTPS-URL.
//	godpack addons remove <id> — удаляет ~/.godpack-addons/<id>/.
//	godpack addons list — печатает встроенные + дисковые аддоны с
// пометкой (builtin|external), версией, min_core_version.
//	godpack addons services install <id> [--bin PATH] [--system] |
// remove <id> — сервис com.godpack.addon.<id> для внешнего Go-воркера
//: binary из --bin или worker.binary манифеста,
// bootstrap/bootout — через internal/platform (ensure-job паттерн).
// --system — LaunchDaemon в /Library/LaunchDaemons для
// headless-хостов (user-домены launchd там не принимают job'ы);
// remove догадывается о домене по наличию plist'ов (пробует оба).
//
// Отказы с понятным сообщением: невалидный манифест, коллизия <id>
// другого происхождения, недоступный URL, несовместимая версия ядра.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/platform"
	"github.com/MaximShalankin/godpack/internal/semver"
)

// addonsAllowedExts — что разрешено класть в дисковый аддон (
// §5.1 + install): JS/CSS/ассеты/манифест/README. Всё
// остальное — reject (защита от бинарников/скриптов в рантайм-каталоге).
var addonsAllowedExts = map[string]bool{
	".json": true, ".js": true, ".css": true,
	".png": true, ".jpg": true, ".jpeg": true, ".svg": true,
	".md": true, ".txt": true,
}

// addonsInstallExcludes — служебные файлы git-репозитория, не копируются
// в ~/.godpack-addons (как у любого нормального инсталлера).
var addonsInstallExcludes = map[string]bool{
	".git": true, ".github": true, ".gitignore": true,
}

const addonsUsage = "Usage: godpack addons install <git-url> [--name ID] | remove <id> | list | services install|remove <id> [--bin PATH] [--system]"

// cmdAddons — диспетчер `godpack addons …`.
func cmdAddons(args []string) {
	if len(args) == 0 {
		fmt.Println(addonsUsage)
		os.Exit(1)
	}
	var err error
	switch args[0] {
	case "install":
		err = addonsInstall(args[1:])
	case "remove", "uninstall":
		err = addonsRemove(args[1:])
	case "list", "ls":
		err = addonsList(args[1:])
	case "services":
		err = addonsServices(args[1:])
	case "--help", "-h", "help":
		fmt.Println(addonsUsage)
		fmt.Println()
		fmt.Println("  install <git-url>    — клон git-репозитория в ~/.godpack-addons/<id>/")
		fmt.Println("    --name <id>        — переопределить id (по умолчанию — имя репо")
		fmt.Println("                       из URL; kebab-case)")
		fmt.Println("    env GODPACK_GIT_TOKEN — подставляется в HTTPS-URL как")
		fmt.Println("                       https://<token>@host/... (своих хранилищ нет)")
		fmt.Println("  remove <id>          — удалить ~/.godpack-addons/<id>/")
		fmt.Println("  list                 — встроенные + дисковые аддоны")
		fmt.Println("  services install <id> [--bin PATH] [--system] — сервис внешнего")
		fmt.Println("                       воркера (com.godpack.addon.<id>; binary из")
		fmt.Println("                       --bin или worker.binary манифеста)")
		fmt.Println("    --system           — LaunchDaemon в системном домене для headless-")
		fmt.Println("                       хостов (/Library/LaunchDaemons, root:wheel 644,")
		fmt.Println("                       требует sudo -n; лог /var/log/godpack-addon-<id>.log)")
		fmt.Println("  services remove <id> — выгрузить (LaunchAgent или LaunchDaemon —")
		fmt.Println("                       по наличию plist'а) и удалить plist")
		return
	default:
		err = fmt.Errorf("неизвестная подкоманда %q", args[0])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "addons: %v\n", err)
		os.Exit(1)
	}
}

// addonsInstall — клон → валидация → установка.
func addonsInstall(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: godpack addons install <git-url> [--name ID]")
	}
	nameOverride := ""
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--name" && i+1 < len(args) {
			nameOverride = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--name=") {
			nameOverride = strings.TrimPrefix(args[i], "--name=")
			continue
		}
		rest = append(rest, args[i])
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: godpack addons install <git-url> [--name ID]")
	}
	url := rest[0]

	// кандидат id из URL (для ранних проверок формата); источник истины —
	// manifest.json аддона: репо может называться godpack-addon-<id>,
	// а пины/панели лежат в домене <id>.
	id := nameOverride
	if id == "" {
		id = addonIDFromURL(url)
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" || !externalAddonIDRe.MatchString(id) {
		return fmt.Errorf("id %q не соответствует kebab-case (%s)", id, externalAddonIDRe)
	}

	// clone в temp.
	tmp, err := os.MkdirTemp("", "godpack-addon-clone-*")
	if err != nil {
		return fmt.Errorf("temp dir: %w", err)
	}
	defer os.RemoveAll(tmp)
	cloneURL := applyGitToken(url)
	cloneDest := filepath.Join(tmp, "repo")
	cmd := exec.Command("git", "clone", "--depth=1", cloneURL, cloneDest)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone: %v (проверьте URL и доступ; для HTTPS env GODPACK_GIT_TOKEN подставляет токен)", err)
	}

	// чтение манифеста.
	manifestPath := filepath.Join(cloneDest, "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("manifest.json не найден в корне репозитория: %v", err)
	}
	var m addons.Manifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return fmt.Errorf("manifest.json битый: %v", err)
	}
	// id: --name > manifest.id > имя репозитория. Манифест — источник
	// истины (пины/панели аддона в его домене); --name — escape-hatch.
	if nameOverride == "" && m.ID != "" {
		id = strings.ToLower(strings.TrimSpace(m.ID))
	}
	if id == "" || !externalAddonIDRe.MatchString(id) {
		return fmt.Errorf("id %q не соответствует kebab-case (%s)", id, externalAddonIDRe)
	}
	m.ID = id // каталог установки = id (конвенция addons_disk.go)

	// collision: встроенный аддон с таким id — отказ.
	if addons.Known(id) {
		return fmt.Errorf("id %q уже занят (встроенный аддон или уже установлен)", id)
	}
	dest := filepath.Join(paths.AddonsD(), id)
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("каталог %s уже существует (используйте remove %s для переустановки)", dest, id)
	}

	// min_core_version.
	if m.MinCoreVersion != "" {
		if err := semver.CheckMin(version, m.MinCoreVersion); err != nil {
			return fmt.Errorf("аддон %q: %v", id, err)
		}
	}

	// валидация через addons.SyncExternal: если SyncExternal отвергнет —
	// покажем причину и не будем копировать.
	rejected := addons.SyncExternal([]addons.Manifest{m})
	if rerr, ok := rejected[id]; ok {
		return fmt.Errorf("валидация манифеста: %v", rerr)
	}
	// revert: синк добавит запись в external, но мы ещё не установили;
	// повторный SyncExternal без этого манифеста снимет её.
	addons.SyncExternal(nil)

	// копирование отфильтрованных файлов в dest.
	if err := os.MkdirAll(dest, 0700); err != nil {
		return fmt.Errorf("mkdir %s: %v", dest, err)
	}
	if err := copyAddonTree(cloneDest, dest); err != nil {
		_ = os.RemoveAll(dest)
		return fmt.Errorf("копирование: %v", err)
	}
	fmt.Printf("✅ аддон %q установлен в %s\n", id, dest)
	if m.MinCoreVersion != "" {
		fmt.Printf("   min_core_version: %s (текущий %s)\n", m.MinCoreVersion, version)
	}
	return nil
}

// addonIDFromURL — извлекает имя репозитория из git-URL
// (https://host/org/repo.git или git@host:org/repo.git).
func addonIDFromURL(url string) string {
	s := url
	// убираем схему и trailing .git.
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	} else if idx := strings.LastIndex(s, ":"); idx >= 0 {
		// git@host:org/repo
		s = s[idx+1:]
		if idx := strings.LastIndex(s, "/"); idx >= 0 {
			s = s[idx+1:]
		}
	}
	s = strings.TrimSuffix(s, ".git")
	return strings.ToLower(strings.TrimSpace(s))
}

var externalAddonIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// applyGitToken — для HTTPS-URL подставляет env GODPACK_GIT_TOKEN как
// https://<token>@host/...; остальные схемы (ssh, file) — без изменений.
// Своих хранилищ токенов нет — аутентификация на пользователе.
func applyGitToken(url string) string {
	tok := strings.TrimSpace(os.Getenv("GODPACK_GIT_TOKEN"))
	if tok == "" {
		return url
	}
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return url
	}
	// уже есть auth — не вмешиваемся.
	after := strings.TrimPrefix(url, "https://")
	after = strings.TrimPrefix(after, "http://")
	if strings.Contains(after, "@") {
		return url
	}
	scheme := "https://"
	if strings.HasPrefix(url, "http://") {
		scheme = "http://"
	}
	return scheme + tok + "@" + after
}

// copyAddonTree — перенос разрешённых файлов из src в dst с фильтрацией
// по расширениям и исключению служебных каталого (.git и пр.).
func copyAddonTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		// исключение top-level служебных каталогов.
		parts := strings.Split(rel, string(os.PathSeparator))
		if addonsInstallExcludes[parts[0]] {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		ext := strings.ToLower(filepath.Ext(info.Name()))
		if !addonsAllowedExts[ext] {
			return nil // молча пропускаем: бинарники/скрипты не кладём
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	})
}

// addonsRemove — удаляет ~/.godpack-addons/<id>/.
func addonsRemove(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: godpack addons remove <id>")
	}
	id := strings.ToLower(strings.TrimSpace(args[0]))
	if !externalAddonIDRe.MatchString(id) {
		return fmt.Errorf("id %q не соответствует kebab-case", id)
	}
	dest := filepath.Join(paths.AddonsD(), id)
	if _, err := os.Stat(dest); err != nil {
		return fmt.Errorf("аддон %q не установлен (нет %s)", id, dest)
	}
	if err := os.RemoveAll(dest); err != nil {
		return fmt.Errorf("удаление %s: %v", dest, err)
	}
	// reconcile: убираем из реестра external.
	addons.SyncExternal(nil)
	fmt.Printf("✅ аддон %q удалён\n", id)
	return nil
}

// addonsList — печатает все аддоны (встроенные + внешние) с пометкой.
func addonsList(args []string) error {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	// reconcile дисковых перед выдачей списка.
	scanExternalAddonsIfAvailable()
	all := addons.List()
	if len(all) == 0 {
		fmt.Println("аддонов нет")
		return nil
	}
	if jsonOut {
		type row struct {
			ID             string   `json:"id"`
			Title          string   `json:"title"`
			Version        string   `json:"version,omitempty"`
			MinCoreVersion string   `json:"min_core_version,omitempty"`
			Source         string   `json:"source"` // builtin|external
			Enabled        bool     `json:"enabled"`
			Panels         int      `json:"panels"`
			PinsUses       int      `json:"pins_uses,omitempty"`
			PinsProvides   int      `json:"pins_provides,omitempty"`
			Capabilities   []string `json:"capabilities,omitempty"`
		}
		out := make([]row, 0, len(all))
		cfg, _ := loadConfig()
		for _, m := range all {
			src := "builtin"
			if addons.IsExternal(m.ID) {
				src = "external"
			}
			out = append(out, row{
				ID: m.ID, Title: m.Title, Version: m.Version,
				MinCoreVersion: m.MinCoreVersion, Source: src,
				Enabled:      addons.Enabled(cfg, m.ID, true),
				Panels:       len(m.Panels),
				PinsUses:     len(m.Pins.Uses),
				PinsProvides: len(m.Pins.Provides),
				Capabilities: m.Capabilities,
			})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	cfg, _ := loadConfig()
	fmt.Printf("%-20s %-8s %-10s %-10s %-10s %s\n",
		"ID", "SOURCE", "VERSION", "MIN_CORE", "ENABLED", "TITLE")
	for _, m := range all {
		src := "builtin"
		if addons.IsExternal(m.ID) {
			src = "external"
		}
		en := "on"
		if !addons.Enabled(cfg, m.ID, true) {
			en = "off"
		}
		minv := m.MinCoreVersion
		if minv == "" {
			minv = "-"
		}
		ver := m.Version
		if ver == "" {
			ver = "-"
		}
		fmt.Printf("%-20s %-8s %-10s %-10s %-10s %s\n",
			m.ID, src, ver, minv, en, m.Title)
	}
	return nil
}

// scanExternalAddonsIfAvailable — перечитать ~/.godpack-addons и
// синхронизировать реестр external. Если webui-сервер поднят —
// используем его шов (он же обновляет HTTP-обработчики статики);
// иначе — прямой скан каталога (CLI-режим без listener'а).
func scanExternalAddonsIfAvailable() {
	if scanExternalAddonsHook != nil {
		scanExternalAddonsHook()
		return
	}
	// Прямой скан: читаем manifests из ~/.godpack-addons/<id>/manifest.json.
	root := paths.AddonsD()
	entries, err := os.ReadDir(root)
	if err != nil {
		addons.SyncExternal(nil)
		return
	}
	var list []addons.Manifest
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id := e.Name()
		data, err := os.ReadFile(filepath.Join(root, id, "manifest.json"))
		if err != nil || len(data) > 64<<10 {
			continue
		}
		var m addons.Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		m.ID = id
		list = append(list, m)
	}
	addons.SyncExternal(list)
}

// scanExternalAddonsHook — шов на webui.scanExternalAddons; ставится в
// webui_shim.go. Когда listener поднят, синхронизация идёт через него
// (он же обновляет HTTP-обработчики статики).
var scanExternalAddonsHook func()

// --- services: LaunchAgent внешнего воркера ---

// addonsServices — диспетчер `godpack addons services …`.
func addonsServices(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: godpack addons services install <id> [--bin PATH] [--system] | remove <id>")
	}
	switch args[0] {
	case "install":
		return addonsServicesInstall(args[1:])
	case "remove", "uninstall":
		return addonsServicesRemove(args[1:])
	case "--help", "-h", "help":
		fmt.Println("  services install <id> [--bin PATH] [--system] — сервис com.godpack.addon.<id>")
		fmt.Println("    binary: --bin > worker.binary манифеста; относительный путь —")
		fmt.Println("    от ~/.godpack-addons/<id>/ (инсталлер бинарники не копирует —")
		fmt.Println("    соберите воркер и передайте абсолютный путь через --bin)")
		fmt.Println("    --system: LaunchDaemon в /Library/LaunchDaemons (headless-хосты,")
		fmt.Println(") — требует sudo -n; лог /var/log/godpack-addon-<id>.log")
		fmt.Println("  services remove <id> — bootout (домен по наличию plist'а) + удаление plist")
		return nil
	}
	return fmt.Errorf("неизвестная подкоманда services %q (install|remove)", args[0])
}

// addonsServicesInstall — генерирует plist воркера и загружает его.
// Воркер должен быть объявлен в манифесте: capability "worker" (реле
// out-пинов ядра работает только для таких аддонов). --system
// ставит LaunchDaemon в system-домен — единственный путь на headless-хостах
// (mac mini): пользовательские домены launchd там не принимают job'ы
// без Aqua-сессии (финал).
func addonsServicesInstall(args []string) error {
	binFlag := ""
	system := false
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--bin" && i+1 < len(args) {
			binFlag = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--bin=") {
			binFlag = strings.TrimPrefix(args[i], "--bin=")
			continue
		}
		if args[i] == "--system" {
			system = true
			continue
		}
		rest = append(rest, args[i])
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: godpack addons services install <id> [--bin PATH] [--system]")
	}
	id := strings.ToLower(strings.TrimSpace(rest[0]))
	if !externalAddonIDRe.MatchString(id) {
		return fmt.Errorf("id %q не соответствует kebab-case", id)
	}
	scanExternalAddonsIfAvailable()
	m, ok := addons.Get(id)
	if !ok || !addons.IsExternal(id) {
		return fmt.Errorf("аддон %q не установлен как дисковый (~/.godpack-addons/%s/)", id, id)
	}
	if !m.HasCapability("worker") {
		return fmt.Errorf("аддон %q не объявляет capability \"worker\" — внешний воркер не поддерживается", id)
	}
	binary := binFlag
	var workerArgs []string
	if m.Worker != nil {
		if binary == "" {
			binary = m.Worker.Binary
		}
		workerArgs = m.Worker.Args
	}
	if binary == "" {
		return fmt.Errorf("нет binary воркера: передайте --bin <path> или объявите worker.binary в манифесте")
	}
	binary = expandAddonBinary(id, binary)
	if st, err := os.Stat(binary); err != nil || st.IsDir() {
		return fmt.Errorf("binary воркера %s не найден: соберите воркер (cd worker && go build) и повторите с --bin <путь>", binary)
	}

	// Окружение воркера: порт web UI (или discovery изолированного
	// контура) и GODPACK_HOME при изолированном запуске — токен/конфиг
	// воркер ищет там же, где ядро.
	cfg, _ := loadConfig()
	env := map[string]string{}
	if p := uiPort(cfg); p > 0 {
		env["GODPACK_UI_PORT"] = strconv.Itoa(p)
	}
	if gh := os.Getenv("GODPACK_HOME"); gh != "" {
		env["GODPACK_HOME"] = gh
	}
	spec := platform.AddonJobSpec{
		ID:      id,
		Binary:  binary,
		Args:    workerArgs,
		Env:     env,
		LogPath: paths.File(".godpack-addon-" + id + ".log"),
	}
	if system {
		//: демон system-домена звётся от root — GODPACK_HOME
		// обязателен (иначе воркер ищет конфиг/токен в /var/root и не
		// находит ядро), а лог уходит в /var/log: root-owned файл в
		// user-HOME владелец не может ротировать/удалить без sudo.
		spec.System = true
		spec.LogPath = platform.AddonSystemLogPath(id)
		env["GODPACK_HOME"] = paths.Home()
	}
	if err := platform.InstallAddonJob(spec); err != nil {
		return fmt.Errorf("services install %s: %w", id, err)
	}
	if system {
		fmt.Printf("✅ воркер аддона %q: LaunchDaemon %s (system-домен) → %s\n",
			id, platform.AddonLabel(id), binary)
		fmt.Printf("   лог: %s\n", spec.LogPath)
		return nil
	}
	fmt.Printf("✅ воркер аддона %q: LaunchAgent %s → %s\n",
		id, platform.AddonLabel(id), binary)
	return nil
}

// addonsServicesRemove — выгружает job воркера и удаляет plist. Домен
// угадывается по наличию plist'ов: LaunchAgent (user) +
// LaunchDaemon (system).
func addonsServicesRemove(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: godpack addons services remove <id>")
	}
	id := strings.ToLower(strings.TrimSpace(args[0]))
	if !externalAddonIDRe.MatchString(id) {
		return fmt.Errorf("id %q не соответствует kebab-case", id)
	}
	if err := platform.RemoveAddonJob(id); err != nil {
		return fmt.Errorf("services remove %s: %w", id, err)
	}
	fmt.Printf("✅ воркер аддона %q: job %s снят\n", id, platform.AddonLabel(id))
	return nil
}

// expandAddonBinary — нормализация пути binary: ~ → home, относительный
// путь → от каталога аддона (~/.godpack-addons/<id>/). Инсталлер дисковых
// аддонов бинарники не копирует (whitelist расширений), поэтому в реальных
// установках --bin обязателен; worker.binary в манифесте — путь внутри
// каталога аддона (ручная раскладка) или абсолютный.
func expandAddonBinary(id, raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			s = filepath.Join(home, strings.TrimPrefix(s, "~/"))
		}
	}
	if !filepath.IsAbs(s) {
		s = filepath.Join(paths.AddonsD(), id, s)
	}
	return s
}
