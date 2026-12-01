package main

// instance_knowledge.go — классификация knowledge-файлов local-state
// ребёнка. В child worktree могут лежать как собственные
// заметки/тикеты, так и материализованные копии материнских (общая
// git-история + sparse/checkout). Импортировать вторые нельзя: это
// дубли. Сравниваем blob-хеши содержимого с baseline-коммитом:
//
//	нет пути в baseline → new
//	хеш отличается → modified
//	хеш совпадает → inherited (не импортируется)
//
// Baseline-коммит — claim.BaseCommit (spawn point); fallback —
// git merge-base HEAD inst/<id>.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type knowledgeClass string

const (
	knowledgeInherited knowledgeClass = "inherited"
	knowledgeNew       knowledgeClass = "new"
	knowledgeModified  knowledgeClass = "modified"
)

type knowledgeStats struct {
	New       int
	Modified  int
	Inherited int
}

func (s knowledgeStats) importable() int { return s.New + s.Modified }

func (s knowledgeStats) String() string {
	return fmt.Sprintf("new %d, modified %d, inherited %d", s.New, s.Modified, s.Inherited)
}

// knowledgePathRelevant — те же файлы, которые harvest импортирует:
// vault/**.md вне 00_System|90_Archive и tickets/*.md без readme.
func knowledgePathRelevant(rel string) bool {
	rel = filepath.ToSlash(rel)
	switch {
	case strings.HasPrefix(rel, "vault/"):
		if !strings.HasSuffix(rel, ".md") {
			return false
		}
		return !strings.Contains(rel, "/00_System/") && !strings.Contains(rel, "/90_Archive/")
	case strings.HasPrefix(rel, "tickets/"):
		if !strings.HasSuffix(rel, ".md") {
			return false
		}
		base := strings.ToLower(filepath.Base(rel))
		return base != "readme.md" && base != "tickets-readme.md"
	default:
		return false
	}
}

// knowledgeBaseHashes — blob-хеши vault/tickets в baseline-коммите.
func knowledgeBaseHashes(dir, commit string) (map[string]string, error) {
	if commit == "" {
		return nil, nil
	}
	out, err := gitOutputRaw(dir, "ls-tree", "-r", "-z", commit, "--", "vault", "tickets")
	if err != nil {
		return nil, err
	}
	hashes := map[string]string{}
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		tab := strings.IndexByte(rec, '\t')
		if tab < 0 {
			continue
		}
		meta, path := rec[:tab], rec[tab+1:]
		fields := strings.Fields(meta)
		if len(fields) < 3 || fields[1] != "blob" {
			continue
		}
		hashes[path] = fields[2]
	}
	return hashes, nil
}

// knowledgeWorktreeHashes — git-blob-хеши текущего содержимого файлов.
// git hash-object не смотрит на index, поэтому assume-unchanged не мешает.
func knowledgeWorktreeHashes(dest string, rels []string) (map[string]string, error) {
	if len(rels) == 0 {
		return map[string]string{}, nil
	}
	var stdin strings.Builder
	for _, rel := range rels {
		stdin.WriteString(rel)
		stdin.WriteByte('\n')
	}
	out, err := gitWithInput(dest, []byte(stdin.String()), "hash-object", "--stdin-paths")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != len(rels) {
		return nil, fmt.Errorf("hash-object: %d хешей на %d файлов", len(lines), len(rels))
	}
	hashes := make(map[string]string, len(rels))
	for i, rel := range rels {
		hashes[rel] = strings.TrimSpace(lines[i])
	}
	return hashes, nil
}

// classifyKnowledgeFiles проставляет Class у knowledge-файлов в files.
// baseline=false означает, что baseline недоступен: все relevant-файлы
// помечаются inherited (безопасный дефолт — ничего не импортируем).
func classifyKnowledgeFiles(dest, baseCommit string, files []harvestFile) (knowledgeStats, bool) {
	var rels []string
	for _, f := range files {
		if knowledgePathRelevant(f.Rel) {
			rels = append(rels, f.Rel)
		}
	}
	base, baseErr := knowledgeBaseHashes(dest, baseCommit)
	cur, curErr := knowledgeWorktreeHashes(dest, rels)
	baseline := baseCommit != "" && baseErr == nil && curErr == nil

	var stats knowledgeStats
	for i := range files {
		f := &files[i]
		if !knowledgePathRelevant(f.Rel) {
			f.Class = ""
			continue
		}
		baseHash, inBase := base[f.Rel]
		switch {
		case !baseline:
			f.Class = knowledgeInherited
			stats.Inherited++
		case !inBase:
			f.Class = knowledgeNew
			stats.New++
		case baseHash != cur[f.Rel]:
			f.Class = knowledgeModified
			stats.Modified++
		default:
			f.Class = knowledgeInherited
			stats.Inherited++
		}
	}
	return stats, baseline
}

// importableKnowledge — только new/modified: inherited не импортируем.
func importableKnowledge(files []harvestFile) []harvestFile {
	var out []harvestFile
	for _, f := range files {
		if f.Class == knowledgeNew || f.Class == knowledgeModified {
			out = append(out, f)
		}
	}
	return out
}

// knowledgeStatsOf считает статистику по уже классифицированным файлам.
func knowledgeStatsOf(files []harvestFile) knowledgeStats {
	var s knowledgeStats
	for _, f := range files {
		switch f.Class {
		case knowledgeNew:
			s.New++
		case knowledgeModified:
			s.Modified++
		case knowledgeInherited:
			s.Inherited++
		}
	}
	return s
}

// --- dedup повторного импорта ------------------------------------------------

// vaultSourceInFrontmatter возвращает значение source: из YAML-фронтматтера.
func vaultSourceInFrontmatter(content string) string {
	if !strings.HasPrefix(content, "---\n") {
		return ""
	}
	end := strings.Index(content[4:], "\n---")
	if end < 0 {
		return ""
	}
	for _, line := range strings.Split(content[4:end+4], "\n") {
		if strings.HasPrefix(line, "source:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "source:"))
		}
	}
	return ""
}

// findVaultImportBySource ищет уже импортированную заметку с тем же
// provenance, чтобы повторный harvest не создавал дубль.
func findVaultImportBySource(outDir, source string) (string, bool) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(outDir, e.Name()))
		if err != nil {
			continue
		}
		if vaultSourceInFrontmatter(string(data)) == source {
			return e.Name(), true
		}
	}
	return "", false
}

// findTicketImport ищет тикет, уже импортированный из того же источника
// (provenance-комментарий в теле).
func findTicketImport(outDir, provenance string) (string, bool) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(outDir, e.Name()))
		if err != nil {
			continue
		}
		if strings.Contains(string(data), provenance) {
			return e.Name(), true
		}
	}
	return "", false
}

// knowledgeInventoryLines — строки для merge-review prompt: только
// new/modified, inherited — счётчиком. limit <= 0 — без ограничения.
func knowledgeInventoryLines(files []harvestFile, limit int) []string {
	var lines []string
	shown := 0
	for _, f := range files {
		if f.Class != knowledgeNew && f.Class != knowledgeModified {
			continue
		}
		if limit > 0 && shown >= limit {
			lines = append(lines, "  …")
			break
		}
		lines = append(lines, fmt.Sprintf("  - %s (%s, %s)", f.Rel, humanBytes(f.Size), f.Class))
		shown++
	}
	return lines
}

// ownKnowledgeCount — число new/modified без учёта inherited.
func ownKnowledgeCount(files []harvestFile) int {
	n := 0
	for _, f := range files {
		if f.Class == knowledgeNew || f.Class == knowledgeModified {
			n++
		}
	}
	return n
}

func humanBytes(n int64) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
