package usage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BackfillStats — итог одного прохода бэкфилла.
type BackfillStats struct {
	Files      int   `json:"files"`
	Lines      int   `json:"lines"`
	Records    int   `json:"records"`
	Duplicates int   `json:"duplicates"`
	Skipped    int   `json:"skipped"` // synthetic/нулевой usage/не-assistant
	DryRun     bool  `json:"dry_run"`
	Bytes      int64 `json:"bytes"`
}

// Resolver возвращает project/backend для cwd. nil — fallback по имени
// каталога и backend "?".
type Resolver func(cwd string) (project, backend string)

// Backfill сканирует transcriptsRoot (обычно ~/.claude/projects) и
// дописывает usage-записи. seen — уже существующие msg_id (включая
// найденные в usage-файлах); он пополняется по ходу. При dryRun ничего
// не пишет. Идемпотентен при повторном запуске с тем же seen.
func Backfill(transcriptsRoot, dir string, seen map[string]bool, resolve Resolver, dryRun bool, now time.Time) (BackfillStats, error) {
	st := BackfillStats{DryRun: dryRun}
	if seen == nil {
		seen = make(map[string]bool)
	}
	byDay := make(map[string][]Record)
	err := filepath.WalkDir(transcriptsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // не блокируем весь прогон из-за одного каталога
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err == nil {
			st.Bytes += info.Size()
		}
		st.Files++
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			st.Lines++
			parsed := ParseTranscriptLine(sc.Bytes())
			if parsed.Usage.Zero() || parsed.MsgID == "" {
				st.Skipped++
				continue
			}
			project, backend := backfillTarget(parsed, resolve)
			rec, ok := RecordFromParsed(parsed, project, backend, now)
			if !ok {
				// synthetic/zero уже отфильтрованы выше; сюда попадают
				// только строки без msg_id.
				st.Skipped++
				continue
			}
			if seen[rec.MsgID] {
				st.Duplicates++
				continue
			}
			seen[rec.MsgID] = true
			st.Records++
			if !dryRun {
				day := rec.TS.Local().Format("2006-01-02")
				byDay[day] = append(byDay[day], rec)
			}
		}
		return nil
	})
	if err != nil {
		return st, err
	}
	if dryRun {
		return st, nil
	}
	days := make([]string, 0, len(byDay))
	for day := range byDay {
		days = append(days, day)
	}
	sort.Strings(days)
	for _, day := range days {
		recs := byDay[day]
		sort.SliceStable(recs, func(i, j int) bool { return recs[i].TS.Before(recs[j].TS) })
		if err := AppendManyTo(dir, recs); err != nil {
			return st, fmt.Errorf("append %s: %w", day, err)
		}
	}
	return st, nil
}

func backfillTarget(parsed ParsedLine, resolve Resolver) (string, string) {
	if resolve != nil {
		if project, backend := resolve(parsed.CWD); project != "" {
			if backend == "" {
				backend = "?"
			}
			return project, backend
		}
	}
	project := filepath.Base(parsed.CWD)
	if project == "." || project == string(filepath.Separator) || project == "" {
		project = "?"
	}
	return project, "?"
}

// LoadSeenIDs читает все дневные файлы dir и возвращает set msg_id.
// Нужен для идемпотентного бэкфилла: уже записанные вызовы не дублируются.
func LoadSeenIDs(dir string) (map[string]bool, error) {
	seen := make(map[string]bool)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return seen, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		day := strings.TrimSuffix(e.Name(), ".jsonl")
		if _, err := time.Parse("2006-01-02", day); err != nil {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var rec Record
			if json.Unmarshal(sc.Bytes(), &rec) == nil && rec.MsgID != "" {
				seen[rec.MsgID] = true
			}
		}
		f.Close()
	}
	return seen, nil
}

// AppendManyTo дописывает записи в dir, группируя по дню и открывая
// каждый файл один раз (бэкфилл).
func AppendManyTo(dir string, recs []Record) error {
	if len(recs) == 0 {
		return nil
	}
	byDay := make(map[string][]Record)
	for _, rec := range recs {
		if rec.TS.IsZero() {
			rec.TS = time.Now()
		}
		if rec.V == 0 {
			rec.V = SchemaVersion
		}
		byDay[rec.TS.Local().Format("2006-01-02")] = append(byDay[rec.TS.Local().Format("2006-01-02")], rec)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for day, list := range byDay {
		f, err := os.OpenFile(filepath.Join(dir, day+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		for _, rec := range list {
			data, err := json.Marshal(rec)
			if err != nil {
				f.Close()
				return err
			}
			if _, err := f.Write(append(data, '\n')); err != nil {
				f.Close()
				return err
			}
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	return nil
}
