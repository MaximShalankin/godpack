package main

// container_pathguard.go — защита host-чтения из container-writable
// локаций (аудит beta r2, 2026-11-24, CWE-59/CWE-22): контейнер кладёт
// симлинк в разделяемый каталог (telegram_out, gp-home, inbox), host
// резолвит его в namespace macOS и читает произвольный файл. Два
// правила: (1) цель — regular file по Lstat (симлинк отклоняется);
// (2) после EvalSymlinks путь остаётся внутри разрешённых корней
// сессии.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// regularFileNoFollow — путь существует и это обычный файл (не симлинк,
// не каталог, не устройство). Lstat, не Stat: симлинк — отказ.
func regularFileNoFollow(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink отклонён (CWE-59)")
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("не обычный файл (mode %s)", fi.Mode().Type())
	}
	return nil
}

// pathWithinRoots — канонизированный (EvalSymlinks) путь внутри одного
// из корней. Корни канонизируются так же (macOS /tmp → /private/tmp).
// Возвращает канонизированный путь.
func pathWithinRoots(path string, roots ...string) (string, error) {
	canon, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve: %w", err)
	}
	for _, root := range roots {
		croot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if canon == croot || strings.HasPrefix(canon, croot+string(filepath.Separator)) {
			return canon, nil
		}
	}
	return "", fmt.Errorf("путь вне разрешённых корней сессии")
}

// containerSessionRoots — корни, которым container-сессия может
// адресовать host-файлы: workdir проекта + per-session gp-home/home.
// Ни один host-путь вне их (config, .ssh, документы) контейнеру не
// положен через host-форвардеров (аудит beta r2).
func containerSessionRoots(cfg *Config, session string) ([]string, error) {
	if cfg == nil {
		return nil, fmt.Errorf("no config")
	}
	info := cfg.Sessions[session]
	if info == nil {
		return nil, fmt.Errorf("session %q not found", session)
	}
	_, gpHome, home := containerSessionDirsHome(session)
	roots := []string{gpHome, home}
	if info.Path != "" {
		roots = append(roots, info.Path)
	}
	return roots, nil
}

// validateHostMediaPath — путь медиа-файла, пришедший от контейнерной
// сессии (pins-мост): regular file и внутри корней сессии. Для host
// вызывающих (web UI temp-файлы, owner) гвард не применяется — там
// trust boundary не нарушается.
func validateHostMediaPath(cfg *Config, session, path string) error {
	if cfg == nil || session == "" {
		return nil
	}
	info := cfg.Sessions[session]
	if info == nil || !info.ContainerEnabled() {
		return nil // host-сессия — прежняя семантика
	}
	if err := regularFileNoFollow(path); err != nil {
		return fmt.Errorf("media path %q: %w", path, err)
	}
	roots, err := containerSessionRoots(cfg, session)
	if err != nil {
		return err
	}
	if _, err := pathWithinRoots(path, roots...); err != nil {
		return fmt.Errorf("media path %q: %w", path, err)
	}
	return nil
}

// containerSessionDirsHome — gp-home/home сессии для гварда (шов для
// тестов).
var containerSessionDirsHome = func(session string) (base, gpHome, home string) {
	return container.SessionDirs(paths.Home(), session)
}

// readRegularNoFollow — os.ReadFile с проверкой regular file (для
// container-writable файлов, которые читает host: inbox, interp-cache).
func readRegularNoFollow(path string) ([]byte, error) {
	if err := regularFileNoFollow(path); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
