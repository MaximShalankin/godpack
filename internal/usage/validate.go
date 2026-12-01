package usage

// validate.go — валидатор схемы дневных JSONL usage (фаза 0).
// Правила как у eventlog: строка парсится в Record; v=0 — legacy
// (валидно); v > SchemaVersion — ошибка (записано более новым кодом).

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// Validation — итог проверки одного файла.
type Validation struct {
	Path   string
	Total  int
	Legacy int
	Bad    int
}

// ValidateFile проверяет дневной JSONL. maxLines > 0 ограничивает чтение
// последними maxLines строками (0 — весь файл).
func ValidateFile(path string, maxLines int) (Validation, error) {
	rep := Validation{Path: path}
	f, err := os.Open(path)
	if err != nil {
		return rep, err
	}
	defer f.Close()

	var lines [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		ln := make([]byte, len(line))
		copy(ln, line)
		lines = append(lines, ln)
		if maxLines > 0 && len(lines) > maxLines {
			lines = lines[1:]
		}
	}
	if err := sc.Err(); err != nil {
		return rep, fmt.Errorf("usage: чтение %s: %w", path, err)
	}

	for _, line := range lines {
		rep.Total++
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			rep.Bad++
			continue
		}
		switch {
		case rec.V == 0:
			rep.Legacy++
		case rec.V > SchemaVersion:
			rep.Bad++
		}
	}
	return rep, nil
}
