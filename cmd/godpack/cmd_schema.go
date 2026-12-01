package main

// cmd_schema.go — `godpack schema check` (фаза 0): валидация
// схемы живых JSONL (event log + usage). Битые строки и записи из будущих
// версий — ошибка (exit 1); legacy без v — норма, считаются отдельно.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/usage"
)

const schemaCheckMaxLines = 2000 // хвост на файл: живые файлы тяжёлые

func cmdSchema(args []string) {
	if len(args) != 1 || args[0] != "check" {
		fmt.Fprintln(os.Stderr, "usage: godpack schema check — валидация схемы event log/usage JSONL")
		os.Exit(2)
	}
	if err := runSchemaCheck(); err != nil {
		fmt.Fprintf(os.Stderr, "godpack schema check: %v\n", err)
		os.Exit(1)
	}
}

func runSchemaCheck() error {
	bad := 0
	bad += checkEventLogs()
	bad += checkUsageLogs()
	if bad > 0 {
		return fmt.Errorf("битых строк: %d", bad)
	}
	fmt.Println("schema check: OK")
	return nil
}

func checkEventLogs() int {
	dir := paths.LogsJoin("events")
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl*"))
	if err != nil || len(files) == 0 {
		fmt.Println("event log: файлов нет — нечего проверять")
		return 0
	}
	sort.Strings(files)
	total, legacy, bad := 0, 0, 0
	for _, f := range files {
		rep, err := eventlog.ValidateFile(f, schemaCheckMaxLines)
		if err != nil {
			fmt.Printf("event log %s: %v\n", filepath.Base(f), err)
			bad++
			continue
		}
		total += rep.Total
		legacy += rep.Legacy
		bad += rep.Bad
		if rep.Bad > 0 {
			fmt.Printf("event log %s: BAD %d из %d\n", filepath.Base(f), rep.Bad, rep.Total)
		}
	}
	fmt.Printf("event log: файлов %d, строк %d (legacy %d, bad %d)\n", len(files), total, legacy, bad)
	return bad
}

func checkUsageLogs() int {
	dir := paths.LogsJoin("usage")
	files, err := filepath.Glob(filepath.Join(dir, "2*.jsonl"))
	if err != nil || len(files) == 0 {
		fmt.Println("usage: файлов нет — нечего проверять")
		return 0
	}
	sort.Strings(files)
	total, legacy, bad := 0, 0, 0
	for _, f := range files {
		rep, err := usage.ValidateFile(f, schemaCheckMaxLines)
		if err != nil {
			fmt.Printf("usage %s: %v\n", filepath.Base(f), err)
			bad++
			continue
		}
		total += rep.Total
		legacy += rep.Legacy
		bad += rep.Bad
		if rep.Bad > 0 {
			fmt.Printf("usage %s: BAD %d из %d\n", filepath.Base(f), rep.Bad, rep.Total)
		}
	}
	fmt.Printf("usage: файлов %d, строк %d (legacy %d, bad %d)\n", len(files), total, legacy, bad)
	return bad
}
