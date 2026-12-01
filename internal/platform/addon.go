package platform

// addon.go — сервис внешнего воркера аддона:
// label com.godpack.addon.<id>, RunAtLoad + KeepAlive. По умолчанию
// LaunchAgent в ~/Library/LaunchAgents (user-домен); --system
// — LaunchDaemon в /Library/LaunchDaemons (system-домен,
// root:wheel 644): на headless-хостах (mac mini без Aqua-сессии)
// пользовательские домены gui/<uid> и user/<uid> job'ы не принимают
// вовсе (финал). Установка/снятие — через ту же хирургию
// EnsureJob/StopJob, поэтому изолированные прогоны и
//-инвариант (чужой job не трогаем) наследуются целиком.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// AddonLabel — job label воркера аддона.
func AddonLabel(id string) string { return "com.godpack.addon." + id }

// AddonPlistPath — путь plist'а воркера аддона (user-домен).
func AddonPlistPath(id string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", AddonLabel(id)+".plist")
}

// launchDaemonsDirEnv — подмена каталога LaunchDaemons для тестов и
// scratch-прогонов: настоящий /Library/LaunchDaemons в изолированном
// прогоне и при подменённом launchctl трогать запрещено (
// ).
const launchDaemonsDirEnv = "GODPACK_LAUNCH_DAEMONS"

// launchDaemonsDir — каталог system-домена: GODPACK_LAUNCH_DAEMONS
// (подмена для тестов/scratch) или настоящий /Library/LaunchDaemons.
// Переменная — шов для тестов remove-гейта: нужен «настоящий» путь без
// env-подмены (гейт systemFSGuard смотрит именно на env).
var launchDaemonsDir = func() string {
	if dir := os.Getenv(launchDaemonsDirEnv); dir != "" {
		return dir
	}
	return "/Library/LaunchDaemons"
}

// AddonDaemonPlistPath — путь plist'а воркера аддона в system-домене
// . GODPACK_LAUNCH_DAEMONS перенаправляет запись в
// подменную FS (тесты/scratch).
func AddonDaemonPlistPath(id string) string {
	return filepath.Join(launchDaemonsDir(), AddonLabel(id)+".plist")
}

// AddonSystemLogPath — лог system-воркера. Демон звётся от
// root: запись в user-HOME оставляет root-owned файлы, которые владелец
// не может ротировать/удалить без sudo, а ~ root'а (/var/root) невидим
// пользователю. /var/log — канонический каталог логов демонов: всегда
// существует, root пишет, пользователь читает (файл создаёт launchd,
// не установщик).
func AddonSystemLogPath(id string) string {
	return "/var/log/godpack-addon-" + id + ".log"
}

// AddonJobSpec — параметры сервиса воркера.
type AddonJobSpec struct {
	// ID — id аддона (label и имя plist выводятся из него).
	ID string
	// Binary — абсолютный путь исполняемого файла воркера.
	Binary string
	// Args — аргументы командной строки (из manifest worker.args).
	Args []string
	// Env — переменные окружения (например GODPACK_UI_PORT).
	Env map[string]string
	// LogPath — stdout+stderr воркера; пусто → не перенаправлять.
	LogPath string
	// System — поставить LaunchDaemon в system-домен (
	// headless-хосты): plist в /Library/LaunchDaemons (root:wheel 644),
	// хирургия Domain:"system" + sudo -n.
	System bool
}

// RenderAddonPlist — текст plist'а воркера (единый источник для записи
// и тестов).
func RenderAddonPlist(s AddonJobSpec) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>` + AddonLabel(s.ID) + `</string>
    <key>ProgramArguments</key>
    <array>
        <string>` + s.Binary + `</string>
`)
	for _, a := range s.Args {
		b.WriteString("        <string>" + a + "</string>\n")
	}
	b.WriteString(`    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
`)
	if len(s.Env) > 0 {
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("    <key>EnvironmentVariables</key>\n    <dict>\n")
		for _, k := range keys {
			b.WriteString("        <key>" + k + "</key>\n        <string>" + s.Env[k] + "</string>\n")
		}
		b.WriteString("    </dict>\n")
	}
	if s.LogPath != "" {
		b.WriteString(`    <key>StandardOutPath</key>
    <string>` + s.LogPath + `</string>
    <key>StandardErrorPath</key>
    <string>` + s.LogPath + `</string>
`)
	}
	b.WriteString(`</dict>
</plist>
`)
	return b.String()
}

// InstallAddonJob пишет plist воркера и гарантирует, что job загружен и
// запущен. Повторная установка (plist уже backing-файл загруженного job'а)
// — рестарт, чтобы новый binary/env подхватились.
func InstallAddonJob(s AddonJobSpec) error {
	if s.ID == "" || s.Binary == "" {
		return fmt.Errorf("platform.InstallAddonJob: нужны ID и Binary")
	}
	if s.System {
		return installSystemAddonJob(s)
	}
	plistPath := AddonPlistPath(s.ID)
	if err := os.MkdirAll(filepath.Dir(plistPath), 0755); err != nil {
		return fmt.Errorf("LaunchAgents dir: %w", err)
	}
	if err := os.WriteFile(plistPath, []byte(RenderAddonPlist(s)), 0644); err != nil {
		return fmt.Errorf("запись plist: %w", err)
	}
	return EnsureJobOpts(AddonLabel(s.ID), plistPath, EnsureOptions{Restart: true})
}

// installSystemAddonJob — LaunchDaemon в system-домен:
// канонический plist root:wheel 644 в /Library/LaunchDaemons + хирургия
// Domain:"system" через sudo -n (механика).
func installSystemAddonJob(s AddonJobSpec) error {
	if err := systemFSGuard(); err != nil {
		return err
	}
	plistPath := AddonDaemonPlistPath(s.ID)
	if err := writeSystemPlist(plistPath, RenderAddonPlist(s)); err != nil {
		return err
	}
	o := systemOpts()
	o.Restart = true // повторная установка — рестарт с новым binary/env
	return EnsureJobOpts(AddonLabel(s.ID), plistPath, o)
}

// RemoveAddonJob выгружает job воркера (отсутствующий — no-op) и удаляет
// plist. Домен угадывается по наличию plist'ов: LaunchAgent
// (user-домен) как раньше + LaunchDaemon (system-домен), если daemon-plist
// существует. Ошибка выгрузки plist не удаляет.
func RemoveAddonJob(id string) error {
	label := AddonLabel(id)
	agentPlist, daemonPlist := AddonPlistPath(id), AddonDaemonPlistPath(id)
	agentThere, daemonThere := fileExists(agentPlist), fileExists(daemonPlist)

	if !daemonThere {
		// User-домен — как раньше (gui→user фолбэк внутри StopJob);
		// без plist'ов — прежний no-op «не загружен».
		if err := StopJob(label, agentPlist, EnsureOptions{}); err != nil {
			return err
		}
		if agentThere {
			if err := os.Remove(agentPlist); err != nil {
				return fmt.Errorf("удаление plist: %w", err)
			}
		}
		return nil
	}

	if err := systemFSGuard(); err != nil {
		return err
	}
	// Оба plist'а могут существовать (переход agent→daemon) — user-ветка
	// остаётся страховкой.
	if agentThere {
		if err := StopJob(label, agentPlist, EnsureOptions{}); err != nil {
			return err
		}
		if err := os.Remove(agentPlist); err != nil {
			return fmt.Errorf("удаление plist: %w", err)
		}
	}
	if err := StopJob(label, daemonPlist, systemOpts()); err != nil {
		return err
	}
	return removeSystemPlist(daemonPlist)
}

// --- system-домен ---------------------------------------------

// systemOpts — параметры хирургии system-домена (механика:
// Domain "system" + sudo -n префикс у launchctl).
func systemOpts() EnsureOptions { return EnsureOptions{Domain: "system", Sudo: true} }

// systemFSGuard —-семантика для /Library/LaunchDaemons:
// изолированный прогон (GODPACK_HOME/TGTMUX_HOME) или подмена launchctl
// (GODPACK_LAUNCHCTL/LAUNCHCTL) не имеют права трогать настоящий каталог —
// только подменная FS через GODPACK_LAUNCH_DAEMONS. Боевой прогон (ничего
// не подменено) пишет в настоящий каталог через sudo -n.
func systemFSGuard() error {
	if os.Getenv(launchDaemonsDirEnv) != "" {
		return nil
	}
	if paths.Isolated() || launchctlEnvSet() {
		return fmt.Errorf("system LaunchDaemon: настоящий /Library/LaunchDaemons запрещено трогать в изолированном прогоне или при подменённом launchctl; задайте %s=<каталог> для подменной FS", launchDaemonsDirEnv)
	}
	return nil
}

// writeSystemPlist пишет daemon-plist с каноническими владельцем и
// правами root:wheel 644. С GODPACK_LAUNCH_DAEMONS (тесты/scratch) —
// обычная запись в подменный каталог; в боевом режиме — `sudo -n install`
// (одной командой: копия + chown + chmod). sudo -n неинтерактивен:
// сначала `sudo -v`, либо вызов команды из-под sudo.
func writeSystemPlist(dest, content string) error {
	if dir := os.Getenv(launchDaemonsDirEnv); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("LaunchDaemons dir (подмена): %w", err)
		}
		if err := os.WriteFile(dest, []byte(content), 0644); err != nil {
			return fmt.Errorf("запись plist: %w", err)
		}
		return nil
	}
	tmp, err := os.CreateTemp("", "godpack-addon-plist-*")
	if err != nil {
		return fmt.Errorf("temp plist: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return fmt.Errorf("temp plist: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("temp plist: %w", err)
	}
	if out, err := runCmd("sudo", "-n", "install",
		"-o", "root", "-g", "wheel", "-m", "644", tmp.Name(), dest); err != nil {
		return fmt.Errorf("запись plist в %s: %v — %s (нужны права sudo: выполните `sudo -v` заранее или запустите команду из-под sudo)",
			dest, err, firstLine(out))
	}
	return nil
}

// removeSystemPlist удаляет daemon-plist (sudo -n rm в боевом режиме).
func removeSystemPlist(path string) error {
	if os.Getenv(launchDaemonsDirEnv) != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("удаление plist: %w", err)
		}
		return nil
	}
	if out, err := runCmd("sudo", "-n", "rm", "-f", path); err != nil {
		return fmt.Errorf("удаление plist %s: %v — %s", path, err, firstLine(out))
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
