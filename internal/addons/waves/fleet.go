// fleet.go — агрегат «все сессии, вся история»: фоновый
// сканер транскриптов с кэшем path+size(+mtime), сводки по сессиям
// (current/history/spark/days) и суммарный ответ /api/fleet.
//
// Полный Analysis после сводки не держится: в памяти остаются только
// небольшие map'ы (слои, последние 20 total, дни). Сканирование идёт по
// одному файлу, поэтому пик памяти — один транскрипт.
package waves

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
)

type fleetSession struct {
	Session       string           `json:"session"`
	Name          string           `json:"name,omitempty"`
	Harness       string           `json:"harness,omitempty"`
	Backend       string           `json:"backend,omitempty"`
	Model         string           `json:"model,omitempty"`
	File          string           `json:"file,omitempty"`
	Status        string           `json:"status"` // ready|pending|error|empty|unsupported
	Stale         bool             `json:"stale,omitempty"`
	Error         string           `json:"error,omitempty"`
	WaveCount     int              `json:"wave_count"`
	TotalTokens   int64            `json:"total_tokens"`
	Current       int64            `json:"current"`
	CurrentLayers map[string]int64 `json:"current_layers,omitempty"`
	HistoryLayers map[string]int64 `json:"history_layers,omitempty"`
	Spark         []int64          `json:"spark,omitempty"`
	Limit         int64            `json:"limit,omitempty"`
	LastWaveAt    time.Time        `json:"last_wave_at,omitempty"`
	MTime         time.Time        `json:"mtime,omitempty"`
	Size          int64            `json:"size,omitempty"`
	Lines         int              `json:"lines,omitempty"`
	SID           string           `json:"sid,omitempty"`
}

type fleetDay struct {
	Date   string           `json:"date"`
	Total  int64            `json:"total"`
	Waves  int              `json:"waves"`
	Layers map[string]int64 `json:"layers"`
}

type fleetResponse struct {
	Sessions      []fleetSession   `json:"sessions"`
	Layers        []Layer          `json:"layers"`
	CurrentTokens int64            `json:"current_tokens"`
	CurrentLayers map[string]int64 `json:"current_layers"`
	HistoryLayers map[string]int64 `json:"history_layers"`
	Waves         int              `json:"waves"`
	LoggedTokens  int64            `json:"logged_tokens"`
	Days          []fleetDay       `json:"days"`
	Total         int              `json:"total"`
	Ready         int              `json:"ready"`
	Pending       int              `json:"pending"`
	Updated       time.Time        `json:"updated"`
}

// --- сводка -----------------------------------------------------------

type daySum struct {
	Total  int64
	Waves  int
	Layers map[string]int64
}

type fleetSummary struct {
	SID           string
	Model         string
	Waves         int
	Total         int64
	Lines         int
	Current       int64
	CurrentLayers map[string]int64
	History       map[string]int64
	Spark         []int64
	Days          map[string]*daySum
	LastWaveAt    time.Time
}

const fleetSparkLen = 20

func summarize(a *Analysis) *fleetSummary {
	s := &fleetSummary{
		SID: a.SID, Model: a.Model, Lines: a.LineCount,
		CurrentLayers: map[string]int64{},
		History:       map[string]int64{},
		Days:          map[string]*daySum{},
	}
	for _, w := range a.Waves {
		s.Waves++
		s.Total += w.Total
		for k, v := range w.Layers {
			s.History[k] += v
		}
		if len(s.Spark) == fleetSparkLen {
			copy(s.Spark, s.Spark[1:])
			s.Spark[len(s.Spark)-1] = w.Total
		} else {
			s.Spark = append(s.Spark, w.Total)
		}
		if !w.TS.IsZero() {
			key := w.TS.Local().Format("2006-01-02")
			d := s.Days[key]
			if d == nil {
				d = &daySum{Layers: map[string]int64{}}
				s.Days[key] = d
			}
			d.Total += w.Total
			d.Waves++
			for k, v := range w.Layers {
				d.Layers[k] += v
			}
		}
	}
	if n := len(a.Waves); n > 0 {
		last := a.Waves[n-1]
		s.Current = last.Total
		s.CurrentLayers = copyLayers(last.Layers)
		s.LastWaveAt = last.TS
	}
	return s
}

func copyLayers(src map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// --- кэш и воркер -----------------------------------------------------

type fleetEntry struct {
	size  int64
	mtime time.Time
	at    time.Time
	sum   *fleetSummary
	err   string
}

var (
	fleetMu      sync.Mutex
	fleetEntries = map[string]*fleetEntry{}
	fleetQueue   []string
	fleetQueued  = map[string]bool{}
	fleetOnce    sync.Once
)

func fleetFresh(e *fleetEntry, size int64, mtime time.Time) bool {
	if e == nil || e.size != size {
		return false
	}
	if size < 4<<20 && !e.mtime.Equal(mtime) {
		return false
	}
	return true
}

func fleetStartWorker() {
	fleetOnce.Do(func() { go fleetWorker() })
}

func fleetWorker() {
	for {
		fleetMu.Lock()
		if len(fleetQueue) == 0 {
			fleetMu.Unlock()
			time.Sleep(150 * time.Millisecond)
			continue
		}
		path := fleetQueue[0]
		fleetQueue = fleetQueue[1:]
		fleetMu.Unlock()

		var sum *fleetSummary
		var errMsg string
		var size int64
		var mtime time.Time
		fi, statErr := os.Stat(path)
		if statErr != nil {
			errMsg = statErr.Error()
		} else {
			size, mtime = fi.Size(), fi.ModTime()
			a, err := AnalyzeTranscript(path)
			if err != nil {
				errMsg = err.Error()
			} else {
				sum = summarize(a)
			}
			// Файл мог вырасти во время разбора — сохраняем свежий размер,
			// чтобы следующий запрос сам решил, нужен ли ре-скан.
			if fi2, e2 := os.Stat(path); e2 == nil {
				size, mtime = fi2.Size(), fi2.ModTime()
			}
		}
		fleetMu.Lock()
		fleetEntries[path] = &fleetEntry{size: size, mtime: mtime, at: time.Now(), sum: sum, err: errMsg}
		delete(fleetQueued, path)
		// Не держим бесконечно старые пути (конфиг мог измениться).
		if len(fleetEntries) > 600 {
			for p := range fleetEntries {
				if p != path {
					delete(fleetEntries, p)
					if len(fleetEntries) <= 400 {
						break
					}
				}
			}
		}
		fleetMu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
}

func fleetEnqueue(path string) {
	if path == "" {
		return
	}
	fleetMu.Lock()
	defer fleetMu.Unlock()
	if fleetQueued[path] || len(fleetQueue) >= 500 {
		return
	}
	fleetQueued[path] = true
	fleetQueue = append(fleetQueue, path)
}

// --- HTTP -------------------------------------------------------------

func handleFleet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !addons.Authorized(w, r) {
		return
	}
	cfg := configSnapshot()
	if cfg == nil {
		writeErr(w, http.StatusServiceUnavailable, "config", "config store не подключён")
		return
	}
	fleetStartWorker()

	resp := fleetResponse{Layers: Layers(), Updated: time.Now()}
	var toQueue []string
	var sums []*fleetSummary
	keys := make([]string, 0, len(cfg.Sessions))
	for k := range cfg.Sessions {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		info := cfg.Sessions[key]
		fs := fleetSession{Session: key, Name: filepath.Base(key), Backend: backendOf(cfg, info), Limit: contextLimit(cfg, info)}
		if info != nil {
			fs.Harness = info.Harness
		}
		if info == nil {
			fs.Status = "error"
			fs.Error = "пустая запись сессии"
			resp.Sessions = append(resp.Sessions, fs)
			continue
		}
		_, path, _, err := resolveTranscript(key, "")
		if err != nil {
			switch errCode(err) {
			case "container":
				fs.Status = "unsupported"
				fs.Error = "контейнерная сессия"
			case "harness":
				fs.Status = "unsupported"
				fs.Error = err.Error()
			case "transcript":
				fs.Status = "empty"
				fs.Error = "нет транскрипта"
			default:
				fs.Status = "error"
				fs.Error = err.Error()
			}
			resp.Sessions = append(resp.Sessions, fs)
			continue
		}
		fi, statErr := os.Stat(path)
		if statErr != nil {
			fs.Status = "error"
			fs.Error = statErr.Error()
			resp.Sessions = append(resp.Sessions, fs)
			continue
		}
		fs.File = filepath.Base(path)
		fs.Size = fi.Size()
		fs.MTime = fi.ModTime()

		fleetMu.Lock()
		e := fleetEntries[path]
		fresh := e != nil && fleetFresh(e, fi.Size(), fi.ModTime())
		var cachedSum *fleetSummary
		var cachedErr string
		if e != nil {
			cachedSum, cachedErr = e.sum, e.err
		}
		fleetMu.Unlock()

		if fresh {
			if cachedErr != "" {
				fs.Status = "error"
				fs.Error = cachedErr
			} else {
				fs.Status = "ready"
				fillFleet(&fs, cachedSum)
			}
		} else {
			fs.Status = "pending"
			if cachedSum != nil {
				fs.Stale = true
				fillFleet(&fs, cachedSum)
			}
			toQueue = append(toQueue, path)
		}
		if cachedSum != nil {
			sums = append(sums, cachedSum)
		}
		resp.Sessions = append(resp.Sessions, fs)
	}
	for _, p := range toQueue {
		fleetEnqueue(p)
	}

	resp.Total = len(resp.Sessions)
	for _, fs := range resp.Sessions {
		if fs.Status == "ready" {
			resp.Ready++
		}
		if fs.Status == "pending" {
			resp.Pending++
		}
	}
	sort.SliceStable(resp.Sessions, func(i, j int) bool {
		rank := func(s string) int {
			switch s {
			case "ready":
				return 0
			case "pending":
				return 1
			case "error":
				return 2
			case "empty":
				return 3
			default:
				return 4
			}
		}
		ri, rj := rank(resp.Sessions[i].Status), rank(resp.Sessions[j].Status)
		if ri != rj {
			return ri < rj
		}
		if resp.Sessions[i].Current != resp.Sessions[j].Current {
			return resp.Sessions[i].Current > resp.Sessions[j].Current
		}
		return resp.Sessions[i].Session < resp.Sessions[j].Session
	})

	resp.CurrentLayers = map[string]int64{}
	resp.HistoryLayers = map[string]int64{}
	dayAgg := map[string]*daySum{}
	for _, s := range sums {
		resp.CurrentTokens += s.Current
		resp.Waves += s.Waves
		resp.LoggedTokens += s.Total
		for k, v := range s.CurrentLayers {
			resp.CurrentLayers[k] += v
		}
		for k, v := range s.History {
			resp.HistoryLayers[k] += v
		}
		for date, d := range s.Days {
			agg := dayAgg[date]
			if agg == nil {
				agg = &daySum{Layers: map[string]int64{}}
				dayAgg[date] = agg
			}
			agg.Total += d.Total
			agg.Waves += d.Waves
			for k, v := range d.Layers {
				agg.Layers[k] += v
			}
		}
	}
	dates := make([]string, 0, len(dayAgg))
	for date := range dayAgg {
		dates = append(dates, date)
	}
	sort.Strings(dates)
	for _, date := range dates {
		d := dayAgg[date]
		resp.Days = append(resp.Days, fleetDay{Date: date, Total: d.Total, Waves: d.Waves, Layers: d.Layers})
	}
	writeJSON(w, http.StatusOK, resp)
}

func fillFleet(fs *fleetSession, s *fleetSummary) {
	if s == nil {
		return
	}
	fs.SID = s.SID
	fs.Model = s.Model
	fs.WaveCount = s.Waves
	fs.TotalTokens = s.Total
	fs.Current = s.Current
	fs.CurrentLayers = s.CurrentLayers
	fs.HistoryLayers = s.History
	fs.Spark = s.Spark
	fs.LastWaveAt = s.LastWaveAt
	fs.Lines = s.Lines
}
