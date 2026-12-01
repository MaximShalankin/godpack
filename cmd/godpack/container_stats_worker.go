package main

// container_stats_worker.go — телеметрия потребления контейнеров
// (фаза 0). Периодически сэмплирует `docker stats` по
// контейнерам сессий и пишет событие container_stats в eventlog
// сессии-владельца. При исчезновении контейнера — финальная запись с
// пиками (peak_mem_bytes / peak_cpu_pct) за время наблюдения.
//
// Зачем постоянно, а не разово: будущий мониторинг падений и анализ
// расширения флота (калькулятор ёмкости, docs/container-capacity.md).
//
// Ограничение: пики живут в памяти listener'а — контейнер, умерший,
// пока listener был выключен, финальной записи не получит.

import (
	"time"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// DefaultContainerStatsInterval — дефолтный интервал сэмплинга.
const DefaultContainerStatsInterval = 10 * time.Second

// containerStatsSeams — точки подмены для тестов.
var (
	containerStatsSample = container.SampleStats
	containerStatsAppend = appendSessionEvent
)

// containerPeak — накопленные пики по контейнеру.
type containerPeak struct {
	session string
	mem     int64
	cpu     float64
}

type containerStatsWorker struct {
	interval time.Duration
	peaks    map[string]containerPeak
}

// containerStatsInterval — интервал из конфига: 0/пусто = дефолт,
// <0 = телеметрия выключена.
func containerStatsInterval(cfg *Config) time.Duration {
	if cfg != nil && cfg.Container.StatsIntervalSec < 0 {
		return -1
	}
	if cfg != nil && cfg.Container.StatsIntervalSec > 0 {
		return time.Duration(cfg.Container.StatsIntervalSec) * time.Second
	}
	return DefaultContainerStatsInterval
}

// startContainerStatsWorker поднимает воркер (startBackgroundWorkers).
func startContainerStatsWorker(cfg *Config) {
	interval := containerStatsInterval(cfg)
	if interval < 0 {
		return
	}
	w := &containerStatsWorker{interval: interval, peaks: map[string]containerPeak{}}
	go w.loop()
}

func (w *containerStatsWorker) loop() {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for range ticker.C {
		w.tick()
	}
}

// tick — один цикл сэмплинга: событие на каждый живой контейнер +
// финальные события по исчезнувшим. Ошибки сэмплинга (docker
// недоступен) — в debug-лог, следующий тик повторит.
func (w *containerStatsWorker) tick() {
	stats, err := containerStatsSample()
	if err != nil {
		logDebug("container-stats: %v", err)
		return
	}
	seen := make(map[string]bool, len(stats))
	for _, st := range stats {
		if st.Session == "" {
			continue
		}
		seen[st.Name] = true
		p := w.peaks[st.Name]
		p.session = st.Session
		if st.MemBytes > p.mem {
			p.mem = st.MemBytes
		}
		if st.CPUPercent > p.cpu {
			p.cpu = st.CPUPercent
		}
		w.peaks[st.Name] = p
		containerStatsAppend(st.Session, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeContainerStats,
			Role:   eventlog.RoleSystem,
			Meta: map[string]any{
				"container":       st.Name,
				"mem_bytes":       st.MemBytes,
				"mem_limit_bytes": st.MemLimitBytes,
				"cpu_pct":         st.CPUPercent,
				"pids":            st.PIDs,
			},
		})
	}
	for name, p := range w.peaks {
		if seen[name] {
			continue
		}
		containerStatsAppend(p.session, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeContainerStats,
			Role:   eventlog.RoleSystem,
			Text:   "📦 контейнер остановлен",
			Meta: map[string]any{
				"container":      name,
				"final":          true,
				"peak_mem_bytes": p.mem,
				"peak_cpu_pct":   p.cpu,
			},
		})
		delete(w.peaks, name)
	}
}
