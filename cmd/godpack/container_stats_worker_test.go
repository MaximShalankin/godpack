package main

import (
	"errors"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

var errStatsTest = errors.New("stats test error")

func withContainerStatsSeams(t *testing.T, sample func() ([]container.Stats, error)) *[]eventlog.Event {
	t.Helper()
	oldSample, oldAppend := containerStatsSample, containerStatsAppend
	var events []eventlog.Event
	containerStatsSample = sample
	containerStatsAppend = func(session string, ev eventlog.Event) {
		ev.Session = session
		events = append(events, ev)
	}
	t.Cleanup(func() { containerStatsSample, containerStatsAppend = oldSample, oldAppend })
	return &events
}

func TestContainerStatsInterval(t *testing.T) {
	if got := containerStatsInterval(nil); got != DefaultContainerStatsInterval {
		t.Fatalf("nil cfg = %v", got)
	}
	if got := containerStatsInterval(&Config{}); got != DefaultContainerStatsInterval {
		t.Fatalf("0 = %v", got)
	}
	cfg := &Config{}
	cfg.Container.StatsIntervalSec = 30
	if got := containerStatsInterval(cfg); got != 30*time.Second {
		t.Fatalf("30 = %v", got)
	}
	cfg.Container.StatsIntervalSec = -1
	if got := containerStatsInterval(cfg); got != -1 {
		t.Fatalf("-1 = %v", got)
	}
}

func TestContainerStatsTick(t *testing.T) {
	var samples [][]container.Stats
	events := withContainerStatsSeams(t, func() ([]container.Stats, error) {
		s := samples[0]
		samples = samples[1:]
		return s, nil
	})
	samples = [][]container.Stats{
		{{Name: "godpack-alpha", Session: "alpha", MemBytes: 100, MemLimitBytes: 4000, CPUPercent: 5, PIDs: 10}},
		// mem вырос — пик обновился; beta без сессии (гонка) пропущена
		{
			{Name: "godpack-alpha", Session: "alpha", MemBytes: 300, MemLimitBytes: 4000, CPUPercent: 7, PIDs: 11},
			{Name: "godpack-ghost", Session: "", MemBytes: 1, CPUPercent: 1, PIDs: 1},
		},
		{}, // alpha исчез — финальное событие с пиками
	}
	w := &containerStatsWorker{peaks: map[string]containerPeak{}}
	w.tick()
	w.tick()
	w.tick()

	if len(*events) != 3 {
		t.Fatalf("events = %d, want 3", len(*events))
	}
	ev := (*events)[0]
	if ev.Session != "alpha" || ev.Type != eventlog.TypeContainerStats {
		t.Fatalf("ev0 = %s %s", ev.Session, ev.Type)
	}
	if ev.Meta["mem_bytes"].(int64) != 100 || ev.Meta["mem_limit_bytes"].(int64) != 4000 ||
		ev.Meta["cpu_pct"].(float64) != 5 || ev.Meta["pids"].(int64) != 10 ||
		ev.Meta["container"].(string) != "godpack-alpha" {
		t.Fatalf("ev0 meta = %v", ev.Meta)
	}
	if _, ok := ev.Meta["final"]; ok {
		t.Fatalf("ev0 не должно быть final: %v", ev.Meta)
	}
	fin := (*events)[2]
	if fin.Meta["final"] != true {
		t.Fatalf("ev2 должен быть final: %v", fin.Meta)
	}
	if fin.Meta["peak_mem_bytes"].(int64) != 300 || fin.Meta["peak_cpu_pct"].(float64) != 7 {
		t.Fatalf("пики = %v", fin.Meta)
	}
	if len(w.peaks) != 0 {
		t.Fatalf("peaks не очищены: %v", w.peaks)
	}
}

func TestContainerStatsTickSampleError(t *testing.T) {
	events := withContainerStatsSeams(t, func() ([]container.Stats, error) {
		return nil, errStatsTest
	})
	w := &containerStatsWorker{peaks: map[string]containerPeak{}}
	w.tick() // ошибка сэмплинга — только debug-лог, пики не тронуты
	if len(*events) != 0 {
		t.Fatalf("events = %d, want 0", len(*events))
	}
}
