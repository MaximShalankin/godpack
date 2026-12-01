package statusfeed

// F8: запись фиды и replay-источник. Запись — JSONL, одна строка на кадр:
//
//	{"format":"godpack-feed-recording","version":1,"started_at":"RFC3339"}
//	{"ts":"RFC3339","snapshot":{...}}
//
// Обычный снимок фиды (один JSON-объект) тоже принимается OpenSource —
// это сохраняет текущее поведение `godpack console --feed-file=<snapshot>`.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"time"
)

const (
	// RecordingFormat — маркер заголовка записи.
	RecordingFormat = "godpack-feed-recording"
	// LegacyRecordingFormat — записи, снятые до переименования; читаются,
	// но новые записи пишутся с RecordingFormat.
	LegacyRecordingFormat = "tgtmux-feed-recording"
	// RecordingVersion — версия формата записи.
	RecordingVersion = 1
)

func isRecordingFormat(f string) bool {
	return f == RecordingFormat || f == LegacyRecordingFormat
}

// RecordingHeader — первая строка файла записи.
type RecordingHeader struct {
	Format    string    `json:"format"`
	Version   int       `json:"version"`
	StartedAt time.Time `json:"started_at"`
}

// RecordingLine — одна записанная пара «время публикации → снимок».
type RecordingLine struct {
	TS       time.Time `json:"ts"`
	Snapshot *Snapshot `json:"snapshot"`
}

type recordingLineRaw struct {
	TS       time.Time       `json:"ts"`
	Snapshot json.RawMessage `json:"snapshot"`
}

type replayEntry struct {
	ts       time.Time
	snapshot *Snapshot
}

// Replay — проигрыватель recording-файла. Время отсчитывается от первого
// Read: кадры выдаются по мере виртуального времени записи; после конца
// держится последний кадр с ReplayEnded=true. speed > 1 ускоряет.
type Replay struct {
	entries   []replayEntry
	startedAt time.Time
	speed     float64
	idx       int
	ended     bool
}

// OpenReplay читает и валидирует recording-файл. Битые строки
// пропускаются; если валидных кадров нет — ошибка.
func OpenReplay(path string, speed float64) (*Replay, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	// Снимок с десятками сессий — десятки КБ; даём запас.
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)

	var entries []replayEntry
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var hdr RecordingHeader
		if err := json.Unmarshal(line, &hdr); err == nil && isRecordingFormat(hdr.Format) {
			continue
		}
		var raw recordingLineRaw
		if err := json.Unmarshal(line, &raw); err != nil ||
			raw.TS.IsZero() || len(raw.Snapshot) == 0 {
			continue
		}
		snap, err := ValidateSnapshot(raw.Snapshot)
		if err != nil {
			continue
		}
		entries = append(entries, replayEntry{ts: raw.TS, snapshot: snap})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("чтение записи: %w", err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("запись пуста или не содержит валидных снимков (%d строк)", lineNo)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].ts.Before(entries[j].ts)
	})
	if speed <= 0 {
		speed = 1
	}
	return &Replay{entries: entries, speed: speed}, nil
}

// Read возвращает кадр записи, соответствующий прошедшему времени.
func (r *Replay) Read(now time.Time) ReadResult {
	if r.startedAt.IsZero() {
		r.startedAt = now
	}
	elapsed := now.Sub(r.startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	pos := time.Duration(float64(elapsed) * r.speed)
	target := r.entries[0].ts.Add(pos)
	for r.idx+1 < len(r.entries) && !r.entries[r.idx+1].ts.After(target) {
		r.idx++
	}
	if r.idx == len(r.entries)-1 && !r.entries[r.idx].ts.After(target) {
		r.ended = true
	}
	return ReadResult{
		Snapshot:    r.entries[r.idx].snapshot,
		Status:      ReadOK,
		Replay:      true,
		ReplayEnded: r.ended,
		ReplayPos:   pos,
	}
}

// Source — единый интерфейс читателя для консоли (F5), города (F7) и
// replay (F8). Live-источник каждый раз читает снимок с диска; replay —
// выдаёт записанные кадры по времени.
type Source interface {
	Read(now time.Time) ReadResult
}

type fileSource struct{ path string }

func (s fileSource) Read(now time.Time) ReadResult {
	return ReadSnapshot(s.path, now)
}

type replaySource struct{ replay *Replay }

func (s *replaySource) Read(now time.Time) ReadResult {
	return s.replay.Read(now)
}

type errorSource struct{ reason string }

func (s errorSource) Read(time.Time) ReadResult {
	return ReadResult{Status: ReadInvalid, Reason: s.reason}
}

// OpenSource открывает live-снимок или recording-файл. Ошибки открытия и
// разбора записи не роняют рендер: возвращается источник, который отдаёт
// ReadInvalid с причиной (консоль/город показывают плашку).
func OpenSource(path string, speed float64) Source {
	first, err := firstNonEmptyLineOfFile(path)
	if err != nil || len(first) == 0 {
		return fileSource{path}
	}
	var hdr RecordingHeader
	if json.Unmarshal(first, &hdr) == nil && isRecordingFormat(hdr.Format) {
		r, err := OpenReplay(path, speed)
		if err != nil {
			return errorSource{fmt.Sprintf("запись фиды невалидна: %v", err)}
		}
		return &replaySource{replay: r}
	}
	var raw recordingLineRaw
	if json.Unmarshal(first, &raw) == nil &&
		!raw.TS.IsZero() && len(raw.Snapshot) > 0 {
		r, err := OpenReplay(path, speed)
		if err != nil {
			return errorSource{fmt.Sprintf("запись фиды невалидна: %v", err)}
		}
		return &replaySource{replay: r}
	}
	return fileSource{path}
}

// firstNonEmptyLineOfFile читает только первую непустую строку: запись за
// день может быть в сотни МБ, целиком её в память не тянем.
func firstNonEmptyLineOfFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) > 0 {
			out := make([]byte, len(line))
			copy(out, line)
			return out, nil
		}
	}
	return nil, sc.Err()
}
