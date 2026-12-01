package main

// instance_harvest.go — harvest local-state экземпляра (
// порция 4). Перед удалением worktree:
// - инвентаризация operational/knowledge в harvest/<instance>/;
// - архив всей local-state (ничего не теряется);
// - отчёт harvest-report.md;
// - опциональный импорт knowledge (vault/tickets) в mother с provenance.
// finish/delete вызывают harvest автоматически; отдельная команда нужна
// для review/импорта до завершения.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

type harvestSelection struct {
	Vault   bool
	Tickets bool
}

func (s harvestSelection) any() bool { return s.Vault || s.Tickets }

func parseHarvestImport(spec string) (harvestSelection, error) {
	var s harvestSelection
	for _, p := range strings.Split(spec, ",") {
		switch strings.TrimSpace(p) {
		case "", "none":
		case "all":
			s.Vault, s.Tickets = true, true
		case "vault":
			s.Vault = true
		case "tickets":
			s.Tickets = true
		default:
			return s, fmt.Errorf("unknown import category %q (vault|tickets|all)", p)
		}
	}
	return s, nil
}

type harvestFile struct {
	Rel   string
	Size  int64
	Class knowledgeClass // для vault/tickets: new|modified|inherited
}

// harvestResult — подробный итог harvest для finish-квитанции.
type harvestResult struct {
	Report   string
	Stats    knowledgeStats
	Baseline bool // удалось определить состав knowledge (есть base-коммит)
	Imports  []string
	Imported int // реально создано файлов
	Skipped  int // уже импортировано ранее (dedup)
}

var operationalLocalPaths = []string{"inbox", "telegram_out", "memory", "PAPERCUTS.md"}
var knowledgeLocalPaths = []string{"vault", "tickets"}

func harvestInstance(ctx *ActionContext, rawID, importSpec string) (string, error) {
	res, err := harvestInstanceDetailed(ctx, rawID, importSpec)
	return res.Report, err
}

func harvestInstanceDetailed(ctx *ActionContext, rawID, importSpec string) (harvestResult, error) {
	var res harvestResult
	sel, err := parseHarvestImport(importSpec)
	if err != nil {
		return res, ctx.Errorf("❌ %v", err)
	}
	base, root, id, instance, dest, err := resolveInstanceTarget(ctx, rawID)
	if err != nil {
		return res, err
	}
	if _, statErr := os.Stat(dest); statErr != nil {
		return res, ctx.Errorf("❌ worktree %s не найден: %v", dest, statErr)
	}

	operational := collectHarvestFiles(dest, operationalLocalPaths)
	knowledge := collectHarvestFiles(dest, knowledgeLocalPaths)
	res.Stats, res.Baseline = classifyKnowledgeFiles(dest, knowledgeBaselineCommit(root, id, instance), knowledge)
	if !res.Baseline && len(knowledge) > 0 {
		logDebug("harvest %s: knowledge baseline недоступен — импорт отключён", instance)
	}
	duplicates := duplicateHarvestLines(root, dest)
	if len(operational) == 0 && len(knowledge) == 0 && len(duplicates) == 0 && !sel.any() {
		ctx.Infof("📭 harvest %s: local-state пуст", instance)
		return res, nil
	}

	harvestDir := filepath.Join(root, "harvest", instance)
	if err := os.MkdirAll(harvestDir, 0o755); err != nil {
		return res, ctx.Errorf("❌ harvest dir: %v", err)
	}
	archiveDir := filepath.Join(harvestDir, "local-state")
	if err := os.RemoveAll(archiveDir); err != nil {
		return res, ctx.Errorf("❌ harvest archive reset: %v", err)
	}
	files := append(append([]harvestFile{}, operational...), knowledge...)
	for _, f := range files {
		if err := copyFile(filepath.Join(dest, f.Rel), filepath.Join(archiveDir, f.Rel)); err != nil {
			return res, ctx.Errorf("❌ archive %s: %v", f.Rel, err)
		}
	}

	today := time.Now().Format("2006-01-02")
	var importLines []string
	toImport := importableKnowledge(knowledge)
	if sel.any() && !res.Baseline && len(knowledge) > 0 {
		importLines = append(importLines,
			"baseline недоступен — импорт knowledge пропущен (файлы только в архиве)")
	}
	if sel.Vault && res.Baseline {
		lines, imported, skipped, err := importVaultNotes(root, dest, instance, toImport, today)
		if err != nil {
			return res, ctx.Errorf("❌ import vault: %v", err)
		}
		res.Imported += imported
		res.Skipped += skipped
		importLines = append(importLines, lines...)
	}
	if sel.Tickets && res.Baseline {
		lines, imported, skipped, err := importTickets(root, dest, instance, toImport, today)
		if err != nil {
			return res, ctx.Errorf("❌ import tickets: %v", err)
		}
		res.Imported += imported
		res.Skipped += skipped
		importLines = append(importLines, lines...)
	}
	res.Imports = importLines

	report := filepath.Join(harvestDir, "harvest-report.md")
	if err := writeHarvestReport(report, base, instance, dest, operational, knowledge, importLines, duplicates, res.Stats, res.Baseline); err != nil {
		return res, ctx.Errorf("❌ harvest report: %v", err)
	}
	res.Report = report
	ctx.Infof("📦 harvest %s: %d операционных, %d knowledge (%s); архив: %s\nreport: %s",
		instance, len(operational), len(knowledge), res.Stats, archiveDir, report)
	if len(duplicates) > 0 {
		ctx.Infof("⚠️ duplicate audit:\n%s", strings.Join(duplicates, "\n"))
	}
	if len(importLines) > 0 {
		ctx.Infof("импорт knowledge:\n%s", strings.Join(importLines, "\n"))
	} else if res.Stats.importable() > 0 && res.Baseline {
		ctx.Infof("knowledge импортируется отдельно: /instance harvest %s --import vault,tickets", id)
	}
	return res, nil
}

// knowledgeBaselineCommit — коммит-снимок inherited local-state: spawn
// point из claim'а, иначе merge-base с child-веткой.
func knowledgeBaselineCommit(root, id, instance string) string {
	if claim, ok, _ := instances.NewClaimStore(root).Get(instance); ok && claim.BaseCommit != "" {
		return claim.BaseCommit
	}
	if mb, err := gitOutput(root, "merge-base", "HEAD", "inst/"+id); err == nil {
		return strings.TrimSpace(mb)
	}
	return ""
}

func resolveInstanceTarget(ctx *ActionContext, rawID string) (base, root, id, instance, dest string, err error) {
	if ctx.Session == "" || strings.Contains(ctx.Session, "--") {
		return "", "", "", "", "", ctx.Errorf("❌ harvest доступен только из mother-сессии.")
	}
	base, root, err = instanceProjectBase(ctx)
	if err != nil {
		return
	}
	id = strings.TrimPrefix(rawID, base+"--")
	if !instanceNameRE.MatchString(id) || strings.Contains(id, "--") {
		return "", "", "", "", "", ctx.Errorf("❌ недопустимый id %q", rawID)
	}
	instance = base + "--" + id
	claimStore := instances.NewClaimStore(root)
	if claim, ok, _ := claimStore.Get(instance); ok && claim.Worktree != "" {
		dest = claim.Worktree
	}
	if dest == "" {
		if reg, found, _ := instances.NewService(paths.Home()).Get(base, id); found {
			dest = reg.Path
		}
	}
	if dest == "" {
		dest = filepath.Join(filepath.Dir(root), "instances", instance)
	}
	return
}

func collectHarvestFiles(dest string, paths []string) []harvestFile {
	var out []harvestFile
	for _, p := range paths {
		full := filepath.Join(dest, strings.TrimSuffix(p, "/"))
		info, err := os.Stat(full)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			out = append(out, harvestFile{Rel: filepath.ToSlash(p), Size: info.Size()})
			continue
		}
		_ = filepath.Walk(full, func(path string, fi os.FileInfo, err error) error {
			if err != nil || fi == nil || fi.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(dest, path)
			if err != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if isGeneratedLocal(rel) {
				return nil
			}
			out = append(out, harvestFile{Rel: rel, Size: fi.Size()})
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rel < out[j].Rel })
	return out
}

func isGeneratedLocal(rel string) bool {
	return strings.Contains(rel, "/.index/") || strings.Contains(rel, "/.kg/") ||
		strings.HasSuffix(rel, "/.DS_Store") || strings.HasSuffix(rel, "/graph.sqlite3")
}

func knowledgeNonEmpty(files []harvestFile) bool {
	for _, f := range files {
		if strings.HasPrefix(f.Rel, "vault/") || strings.HasPrefix(f.Rel, "tickets/") {
			return true
		}
	}
	return false
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func writeHarvestReport(path, base, instance, dest string, operational, knowledge []harvestFile, imports, duplicates []string, stats knowledgeStats, baseline bool) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Harvest %s\n\n", instance)
	fmt.Fprintf(&b, "- Project: %s\n", base)
	fmt.Fprintf(&b, "- Instance: %s\n", instance)
	fmt.Fprintf(&b, "- Source: %s\n", dest)
	fmt.Fprintf(&b, "- Generated: %s\n\n", time.Now().UTC().Format(time.RFC3339))
	b.WriteString("## Knowledge\n\n")
	if len(knowledge) == 0 {
		b.WriteString("_(пусто)_\n")
	} else {
		fmt.Fprintf(&b, "new: %d, modified: %d, inherited: %d (inherited — копии parent, не импортируются)\n\n",
			stats.New, stats.Modified, stats.Inherited)
		writeHarvestList(&b, knowledge)
		if !baseline {
			b.WriteString("\n⚠️ baseline недоступен — импорт knowledge отключён (файлы только в архиве).\n")
		}
	}
	b.WriteString("\n## Operational\n\n")
	writeHarvestList(&b, operational)
	b.WriteString("\n## Imports\n\n")
	if len(imports) == 0 {
		b.WriteString("_(не импортировано; архив сохранён)_\n")
	} else {
		for _, line := range imports {
			b.WriteString("- " + line + "\n")
		}
	}
	b.WriteString("\n## Duplicate audit\n\n")
	if len(duplicates) == 0 {
		b.WriteString("_(дублей harness-файлов не найдено)_\n")
	} else {
		for _, line := range duplicates {
			b.WriteString("- " + line + "\n")
		}
	}
	b.WriteString("\nArchive: `local-state/` рядом с этим отчётом.\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func writeHarvestList(b *strings.Builder, files []harvestFile) {
	if len(files) == 0 {
		b.WriteString("_(пусто)_\n")
		return
	}
	for _, f := range files {
		if f.Class != "" {
			fmt.Fprintf(b, "- `%s` (%d bytes, %s)\n", f.Rel, f.Size, f.Class)
			continue
		}
		fmt.Fprintf(b, "- `%s` (%d bytes)\n", f.Rel, f.Size)
	}
}

// importVaultNotes импортирует заметки из vault/ в mother 10_Notes с новым
// id/source. Генерированные и системные файлы пропускаются.
func importVaultNotes(root, dest, instance string, files []harvestFile, today string) ([]string, int, int, error) {
	var lines []string
	imported, skipped := 0, 0
	outDir := filepath.Join(root, "vault", "10_Notes")
	for _, f := range files {
		if !strings.HasPrefix(f.Rel, "vault/") || !strings.HasSuffix(f.Rel, ".md") ||
			strings.Contains(f.Rel, "/00_System/") || strings.Contains(f.Rel, "/90_Archive/") {
			continue
		}
		source := instance + ":" + f.Rel
		if existing, ok := findVaultImportBySource(outDir, source); ok {
			lines = append(lines, fmt.Sprintf("`%s` — уже импортировано как `%s`", f.Rel, existing))
			skipped++
			continue
		}
		content, err := os.ReadFile(filepath.Join(dest, f.Rel))
		if err != nil {
			return nil, imported, skipped, err
		}
		stem := strings.TrimSuffix(filepath.Base(f.Rel), ".md")
		newStem := vaultImportStem(stem, instance, today, outDir)
		rewritten, ok := rewriteVaultFrontmatter(string(content), newStem, source)
		if !ok {
			lines = append(lines, fmt.Sprintf("skipped malformed vault note `%s` (архив сохранён)", f.Rel))
			continue
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return nil, imported, skipped, err
		}
		target := filepath.Join(outDir, newStem+".md")
		if err := os.WriteFile(target, []byte(rewritten), 0o644); err != nil {
			return nil, imported, skipped, err
		}
		imported++
		lines = append(lines, fmt.Sprintf("`%s` → `vault/10_Notes/%s.md`", f.Rel, newStem))
	}
	return lines, imported, skipped, nil
}

var vaultOrigStemRE = regexp.MustCompile(`^\d{8}-[a-z0-9]+-(.+)$`)

func vaultImportStem(orig, instance, today, outDir string) string {
	raw := orig
	if m := vaultOrigStemRE.FindStringSubmatch(orig); m != nil {
		raw = m[1]
	}
	slug := slugify(raw)
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	base := fmt.Sprintf("%s-note-%s-from-%s", strings.ReplaceAll(today, "-", ""), slug, slugify(instance))
	if len(base) > 100 {
		base = strings.Trim(base[:100], "-")
	}
	candidate := base
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(outDir, candidate+".md")); os.IsNotExist(err) {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
}

func slugify(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func rewriteVaultFrontmatter(content, newID, source string) (string, bool) {
	if !strings.HasPrefix(content, "---\n") {
		title := newID
		if i := strings.Index(content, "\n# "); i >= 0 {
			title = strings.TrimSpace(strings.SplitN(content[i+3:], "\n", 2)[0])
		}
		created := time.Now().Format("2006-01-02")
		fm := fmt.Sprintf("---\nid: %s\ntype: note\nstatus: actual\ntitle: %s\ncreated: %s\nsource: %s\n---\n\n",
			newID, title, created, source)
		return fm + content, true
	}
	end := strings.Index(content[4:], "\n---")
	if end < 0 {
		return "", false
	}
	end += 4
	body := content[end+4:]
	lines := strings.Split(content[4:end], "\n")
	has := map[string]bool{}
	for i, line := range lines {
		key := strings.TrimSpace(strings.SplitN(line, ":", 2)[0])
		has[key] = true
		switch key {
		case "id":
			lines[i] = "id: " + newID
		case "source":
			lines[i] = "source: " + source
		}
	}
	if !has["id"] {
		lines = append([]string{"id: " + newID}, lines...)
	}
	title := ""
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "# ") {
			title = strings.TrimSpace(strings.TrimPrefix(line, "# "))
			break
		}
	}
	if title == "" {
		title = newID
	}
	if !has["type"] {
		lines = append(lines, "type: note")
	}
	if !has["status"] {
		lines = append(lines, "status: actual")
	}
	if !has["title"] {
		lines = append(lines, "title: "+title)
	}
	if !has["created"] {
		lines = append(lines, "created: "+time.Now().Format("2006-01-02"))
	}
	if !has["source"] {
		lines = append(lines, "source: "+source)
	}
	return "---\n" + strings.Join(lines, "\n") + "\n---" + body, true
}

var ticketHeaderStatusRE = regexp.MustCompile(`(?m)^\*\*(Status|Статус):\*\*`)
var ticketHeaderDateRE = regexp.MustCompile(`(?m)^\*\*Date:\*\*`)

func importTickets(root, dest, instance string, files []harvestFile, today string) ([]string, int, int, error) {
	var lines []string
	imported, skipped := 0, 0
	outDir := filepath.Join(root, "tickets")
	next := nextTicketNumber(outDir)
	for _, f := range files {
		if !strings.HasPrefix(f.Rel, "tickets/") || !strings.HasSuffix(f.Rel, ".md") {
			continue
		}
		base := filepath.Base(f.Rel)
		if strings.EqualFold(base, "readme.md") || strings.EqualFold(base, "tickets-readme.md") {
			continue
		}
		provenance := fmt.Sprintf("<!-- imported from %s:%s -->", instance, f.Rel)
		if existing, ok := findTicketImport(outDir, provenance); ok {
			lines = append(lines, fmt.Sprintf("`%s` — уже импортировано как `%s`", f.Rel, existing))
			skipped++
			continue
		}
		content, err := os.ReadFile(filepath.Join(dest, f.Rel))
		if err != nil {
			return nil, imported, skipped, err
		}
		stem := fmt.Sprintf("ticket-%03d-imported-%s", next, slugify(instance))
		next++
		body := ensureTicketHeader(string(content), today, instance, f.Rel)
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return nil, imported, skipped, err
		}
		if err := os.WriteFile(filepath.Join(outDir, stem+".md"), []byte(body), 0o644); err != nil {
			return nil, imported, skipped, err
		}
		imported++
		lines = append(lines, fmt.Sprintf("`%s` → `tickets/%s.md`", f.Rel, stem))
	}
	return lines, imported, skipped, nil
}

func nextTicketNumber(dir string) int {
	entries, _ := os.ReadDir(dir)
	max := 0
	re := regexp.MustCompile(`^ticket-(\d+)`)
	for _, e := range entries {
		if m := re.FindStringSubmatch(e.Name()); m != nil {
			var n int
			fmt.Sscanf(m[1], "%d", &n)
			if n > max {
				max = n
			}
		}
	}
	return max + 1
}

func ensureTicketHeader(content, today, instance, rel string) string {
	provenance := fmt.Sprintf("<!-- imported from %s:%s -->", instance, rel)
	if !strings.HasPrefix(content, "# ") {
		head := "# Imported ticket\n\n"
		if !ticketHeaderStatusRE.MatchString(content) {
			head += "**Status:** OPEN\n"
		}
		if !ticketHeaderDateRE.MatchString(content) {
			head += "**Date:** " + today + "\n"
		}
		return head + content + "\n" + provenance + "\n"
	}
	i := strings.Index(content, "\n")
	if i < 0 {
		return content + "\n" + provenance + "\n"
	}
	title, rest := content[:i+1], content[i+1:]
	var b strings.Builder
	b.WriteString(title)
	if !ticketHeaderStatusRE.MatchString(rest) {
		b.WriteString("**Status:** OPEN\n")
	}
	if !ticketHeaderDateRE.MatchString(rest) {
		b.WriteString("**Date:** " + today + "\n")
	}
	b.WriteString(rest)
	if !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	b.WriteString(provenance + "\n")
	return b.String()
}
