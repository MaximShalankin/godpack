package eventlog

// validate.go — валидатор схемы JSONL event log (фаза 0).
// Правила: строка обязана парситься в Event; v=0 — legacy (валидно);
// v > SchemaVersion — записано более новой версией кода (ошибка:
// читатель может не понять формат). Пустые строки пропускаются.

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
	Total  int // непустых строк
	Legacy int // v=0 (до версионирования)
	Bad    int // битый JSON или неизвестная будущая версия
}

// ValidateFile проверяет JSONL-файл событий. maxLines > 0 ограничивает
// чтение последними maxLines строками (0 — весь файл).
func ValidateFile(path string, maxLines int) (Validation, error) {
	rep := Validation{Path: path}
	f, err := os.Open(path)
	if err != nil {
		return rep, err
	}
	defer f.Close()

	var lines [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 256<<10), 1<<20)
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
		return rep, fmt.Errorf("eventlog: чтение %s: %w", path, err)
	}

	for _, line := range lines {
		rep.Total++
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			rep.Bad++
			continue
		}
		switch {
		case ev.V == 0:
			rep.Legacy++
		case ev.V > SchemaVersion:
			rep.Bad++
		}
	}
	return rep, nil
}
