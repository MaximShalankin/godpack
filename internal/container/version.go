package container

// version.go — build-hash handshake host ↔ Linux-бинарь:
// хук, запущенный в контейнере, обязан быть той же сборки, что listener,
// иначе протокол хуков/event log может разъехаться. Расхождение — отказ
// spawn с понятной ошибкой, а не тихая деградация.
//
// Host-side ELF НЕ запускаем: godpack-linux-<arch> — Linux-бинарь, на
// macOS он не стартует (review P1.2). Поэтому deploy.sh пишет рядом
// sidecar `<bin>.build` с build hash, а CheckBinary сверяет его +
// existence/exec-bit. Проверка «бинарь реально стартует» — только внутри
// контейнера (`docker run --rm image godpack --version`), отдельным шагом.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// BuildHashSidecarPath — sidecar рядом с Linux-бинарем.
func BuildHashSidecarPath(binaryPath string) string {
	return binaryPath + ".build"
}

// ParseBuildHash вытаскивает hash из строки версии
// (`godpack version 0.1.0 (build abc123)`). Используется для проверки
// ВНУТРИ контейнера (где ELF нативный), не на хосте.
func ParseBuildHash(versionOutput string) (string, error) {
	const prefix, suffix = "(build ", ")"
	i := strings.LastIndex(versionOutput, prefix)
	if i < 0 {
		return "", fmt.Errorf("container: в выводе версии нет %q: %q", prefix, strings.TrimSpace(versionOutput))
	}
	rest := versionOutput[i+len(prefix):]
	j := strings.Index(rest, suffix)
	if j < 0 {
		return "", fmt.Errorf("container: незакрытый %q в выводе версии", prefix)
	}
	hash := strings.TrimSpace(rest[:j])
	if hash == "" {
		return "", fmt.Errorf("container: пустой build hash в выводе версии")
	}
	return hash, nil
}

// CheckBinary — host-side проверка Linux-бинаря: файл существует,
// исполняемый, и sidecar `<bin>.build` содержит build hash, совпадающий с
// listener (wantHash). Пустой wantHash — только existence/exec/sidecar.
func CheckBinary(binaryPath, wantHash string) error {
	fi, err := os.Stat(binaryPath)
	if err != nil {
		return fmt.Errorf("container: linux godpack %s: %w", binaryPath, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("container: linux godpack %s: не обычный файл", binaryPath)
	}
	if fi.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("container: linux godpack %s: не исполняемый", binaryPath)
	}

	sidecar := BuildHashSidecarPath(binaryPath)
	data, err := os.ReadFile(sidecar)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("container: sidecar %s отсутствует — пересоберите linux-бинарь (scripts/deploy.sh)", sidecar)
		}
		return fmt.Errorf("container: sidecar %s: %w", sidecar, err)
	}
	got := strings.TrimSpace(string(data))
	if got == "" {
		return fmt.Errorf("container: sidecar %s пуст", sidecar)
	}
	if wantHash != "" && got != wantHash {
		return fmt.Errorf("container: linux godpack build %s != listener build %s — пересоберите %s (scripts/deploy.sh)",
			got, wantHash, filepath.Base(binaryPath))
	}
	return nil
}
