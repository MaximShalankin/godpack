package main

// instance_audit.go — аудит дублирования harness-файлов (
// порция 5). Дублирование функционала опаснее git-конфликта: конфликт
// виден, копия — нет. Если ребёнок положил файл с тем же именем, что в
// harness, и/или с идентичным содержимым в другом пути — предупреждаем в
// harvest-report; правильное место правки — harness.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type auditFile struct {
	Rel  string
	Base string
	Hash [32]byte
	Size int64
}

const auditMaxFileBytes = 2 << 20
const auditMaxLines = 30

func duplicateHarvestLines(root, dest string) []string {
	mother := make(map[string][]auditFile) // basename -> files
	motherRel := make(map[string][32]byte)
	raw, err := gitOutputRaw(root, "ls-files", "-z")
	if err != nil {
		return nil
	}
	for _, rel := range strings.Split(string(raw), "\x00") {
		if rel == "" || skipAuditPath(rel) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || len(data) == 0 || len(data) > auditMaxFileBytes {
			continue
		}
		h := sha256.Sum256(data)
		motherRel[rel] = h
		base := filepath.Base(rel)
		mother[base] = append(mother[base], auditFile{Rel: rel, Base: base, Hash: h, Size: int64(len(data))})
	}

	seen := map[string]bool{}
	var lines []string
	add := func(line string) {
		if len(lines) < auditMaxLines && !seen[line] {
			seen[line] = true
			lines = append(lines, line)
		}
	}
	_ = filepath.Walk(dest, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi == nil {
			return nil
		}
		rel, rerr := filepath.Rel(dest, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if fi.IsDir() {
			if rel == ".git" || skipAuditPath(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if skipAuditPath(rel) || fi.Size() == 0 || fi.Size() > auditMaxFileBytes {
			return nil
		}
		if _, exact := motherRel[rel]; exact {
			return nil // обычная правка harness-файла, не дубль
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		base := filepath.Base(rel)
		cands := mother[base]
		if len(cands) == 0 {
			return nil
		}
		h := sha256.Sum256(data)
		for _, c := range cands {
			if c.Hash == h {
				add(fmt.Sprintf("⚠️ duplicate: `%s` == `%s` (identical content) — правь harness, не копию", rel, c.Rel))
				return nil
			}
		}
		var differ []string
		for _, c := range cands {
			differ = append(differ, c.Rel)
		}
		sort.Strings(differ)
		add(fmt.Sprintf("⚠️ same-name drift: `%s` vs harness `%s` (content differs) — проверь, не дубль ли", rel, strings.Join(differ, "`, `")))
		return nil
	})
	sort.Strings(lines)
	return lines
}

func skipAuditPath(rel string) bool {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "/")
	if rel == "" {
		return true
	}
	for _, p := range []string{".git", ".godpack", "harvest", "node_modules", "video_maps", "deliverables", ".venv", "venv", "__pycache__", ".cache", ".pytest_cache", ".mypy_cache"} {
		if rel == p || strings.HasPrefix(rel, p+"/") || strings.Contains(rel, "/"+p+"/") {
			return true
		}
	}
	for _, p := range []string{"inbox", "telegram_out", "memory", "vault", "tickets"} {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return rel == "PAPERCUTS.md"
}
