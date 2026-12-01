package main

// instance_localstate.go — local-state изоляция без setup-коммита
// (порция 3). В open-режиме дочерняя ветка не должна
// содержать коммит «удалить inbox/tickets/…»: такой коммит при merge
// способен унести local-state матери. Вместо этого:
// - пути local-state не чекаутятся (light-sparse) или удаляются после
// checkout (`--full`);
// - tracked-записи помечаются skip-worktree (git add -A не увидит
// удаление);
// - новые файлы в этих путях игнорируются через per-worktree
// core.excludesFile (не общий .git/info/exclude матери).

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
)

// instanceGeneratedPaths — per-worktree generated config, которое не должно
// блокировать merge/finish и не мержится (vault-core переписывает .mcp.json
// абсолютным путём child’а).
var instanceGeneratedPaths = []string{".mcp.json"}

func removeOpenInstanceLocalFiles(dest string) {
	for _, p := range instances.DefaultLocalPaths {
		_ = os.RemoveAll(filepath.Join(dest, strings.TrimSuffix(p, "/")))
	}
}

// materializeInstanceVault восстанавливает vault проекта из base-коммита
// после удаления local-state. Без этого scaffold создаёт
// пустой generic-шаблон v1, а проектные гейты/MCP ждут schema v2 и заметки.
// Generated control paths (vault/.index, vault/.kg) не материализуются.
func materializeInstanceVault(dest, commit, instanceName string) error {
	out, err := gitOutputStdout(dest, "ls-tree", "-r", "-z", commit, "--", "vault/")
	if err != nil {
		return err
	}
	root := filepath.Clean(dest) + string(os.PathSeparator)
	wrote := false
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		tab := bytes.IndexByte(entry, '\t')
		if tab < 0 {
			continue
		}
		meta := strings.Fields(string(entry[:tab]))
		if len(meta) < 3 || meta[1] != "blob" {
			continue
		}
		mode, sha := meta[0], meta[2]
		rel := string(entry[tab+1:])
		if rel == "vault/.index" || strings.HasPrefix(rel, "vault/.index/") ||
			rel == "vault/.kg" || strings.HasPrefix(rel, "vault/.kg/") {
			continue
		}
		data, err := gitOutputStdout(dest, "cat-file", "blob", sha)
		if err != nil {
			return err
		}
		full := filepath.Join(dest, filepath.FromSlash(rel))
		if !strings.HasPrefix(full, root) {
			return fmt.Errorf("vault path escapes worktree: %q", rel)
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		switch mode {
		case "120000":
			if err := os.Symlink(string(data), full); err != nil {
				return err
			}
		case "100755":
			if err := os.WriteFile(full, data, 0o755); err != nil {
				return err
			}
		default:
			if err := os.WriteFile(full, data, 0o644); err != nil {
				return err
			}
		}
		wrote = true
	}
	if !wrote {
		return nil // в проекте нет vault в git — scaffold создаст fallback
	}
	rewriteInstanceState(dest, instanceName)
	return nil
}

// rewriteInstanceState делает STATE.md экземплярным: заголовок с именем
// инстанса и реальная дата вместо литерала YYYY-MM-DD. Тело сохраняется —
// ребёнок видит актуальное состояние проекта как контекст.
func rewriteInstanceState(dest, instanceName string) {
	p := filepath.Join(dest, "vault", "00_System", "STATE.md")
	if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	today := time.Now().Format("2006-01-02")
	lines := strings.Split(string(data), "\n")
	updated := false
	for i, ln := range lines {
		if strings.HasPrefix(ln, "# STATE") {
			lines[i] = "# STATE — " + instanceName
		}
		if strings.HasPrefix(ln, "updated:") {
			lines[i] = "updated: " + today
			updated = true
		}
	}
	if !updated {
		insert := []string{"", "updated: " + today}
		if len(lines) == 0 {
			lines = []string{"# STATE — " + instanceName, "", "updated: " + today}
		} else {
			lines = append(append(append([]string{}, lines[:1]...), insert...), lines[1:]...)
		}
	}
	_ = os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644)
}

func localStatePaths() []string {
	return append(append([]string{}, instances.DefaultLocalPaths...), instanceGeneratedPaths...)
}

// isolateOpenInstanceLocalState — удалить унаследованные local-файлы и
// пометить индекс. Вызывать до scaffold: scaffold создаёт пустые каталоги,
// а пересоздание файла в sparse-worktree сбрасывает skip-worktree бит.
func isolateOpenInstanceLocalState(dest string) error {
	removeOpenInstanceLocalFiles(dest)
	return ensureOpenInstanceLocalState(dest)
}

// ensureOpenInstanceLocalState — идемпотентная часть без удаления файлов:
// resume существующего worktree не должен стирать local-state ребёнка.
func ensureOpenInstanceLocalState(dest string) error {
	if err := installInstanceLocalExcludes(dest); err != nil {
		return err
	}
	// assume-unchanged, не skip-worktree: в sparse-worktree Git сбрасывает
	// skip-бит при пересоздании файла; assume-unchanged переживает scaffold
	// и прячет модификации от status/add -A. Local и generated — разными
	// вызовами: .mcp.json не всегда попадает в общий pathspec.
	for _, group := range [][]string{instances.DefaultLocalPaths, instanceGeneratedPaths} {
		out, err := gitOutputRaw(dest, append([]string{"ls-files", "-z", "--"}, group...)...)
		if err != nil {
			return err
		}
		if len(out) == 0 {
			continue
		}
		if _, err := gitWithInput(dest, out, "update-index", "--assume-unchanged", "-z", "--stdin"); err != nil {
			return err
		}
	}
	return nil
}

// installInstanceLocalExcludes настраивает ignore-файл только этого
// worktree; общий info/exclude матери не трогаем.
func installInstanceLocalExcludes(dest string) error {
	common, err := gitOutput(dest, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(dest, common)
	}
	dir := filepath.Join(common, "godpack-hooks", filepath.Base(dest))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	excludePath := filepath.Join(dir, "exclude")
	var b strings.Builder
	b.WriteString("# godpack instance local-state\n")
	for _, p := range localStatePaths() {
		p = strings.TrimPrefix(p, "/")
		b.WriteString("/" + p + "\n")
		b.WriteString("/" + strings.TrimSuffix(p, "/") + "/\n")
	}
	if err := os.WriteFile(excludePath, []byte(b.String()), 0o644); err != nil {
		return err
	}
	if _, err := gitOutput(dest, "config", "extensions.worktreeConfig", "true"); err != nil {
		return err
	}
	_, err = gitOutput(dest, "config", "--worktree", "core.excludesFile", excludePath)
	return err
}

// gitOutputRaw — как gitOutput, но без TrimSpace: -z-вывод не должен
// терять пробелы в именах файлов.
func gitOutputRaw(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// gitOutputStdout — stdout без примеси stderr: для ls-tree -z и
// cat-file blob, где любой диагностический вывод испортил бы данные.
func gitOutputStdout(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func gitWithInput(dir string, input []byte, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
