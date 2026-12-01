package proxy

// fallbacks.go — наблюдение за срабатываниями fallback LiteLLM
//. LiteLLM отдаёт счётчики
// litellm_deployment_{successful,failed}_fallbacks{requested_model,
// fallback_model,...} на /metrics/ (callback prometheus включён в
// litellm.yaml). Watcher диффит счётчики с persisted baseline и отдаёт
// FallbackEvent наружу; listener пишет их в eventlog (сессия gateway),
// чтобы деградация не была тихой.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	fallbackMetricSuccessful = "litellm_deployment_successful_fallbacks"
	fallbackMetricFailed     = "litellm_deployment_failed_fallbacks"
	// fallbackMetricsLimit — предел тела /metrics/ (там бывают тысячи
	// серий; нам нужны только два счётчика).
	fallbackMetricsLimit int64 = 8 << 20
)

// FallbackCounter — одна серия счётчика fallback.
type FallbackCounter struct {
	Requested string  `json:"requested_model"`
	Fallback  string  `json:"fallback_model"`
	Failed    bool    `json:"failed,omitempty"`
	Value     float64 `json:"value"`
}

func (c FallbackCounter) Key() string { return fallbackKey(c.Requested, c.Fallback, c.Failed) }

// FallbackEvent — дельта счётчика между двумя опросами.
type FallbackEvent struct {
	Requested string
	Fallback  string
	Failed    bool
	Count     int
}

func (e FallbackEvent) Key() string { return fallbackKey(e.Requested, e.Fallback, e.Failed) }

func fallbackKey(requested, fallback string, failed bool) string {
	status := "ok"
	if failed {
		status = "failed"
	}
	return requested + "\x1f" + fallback + "\x1f" + status
}

// ParseFallbackMetrics разбирает Prometheus-текст и возвращает серии
// fallback-счётчиков. Дублирующиеся серии суммируются.
func ParseFallbackMetrics(text string) []FallbackCounter {
	byKey := make(map[string]FallbackCounter)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ev, ok := parseFallbackSeries(line)
		if !ok {
			continue
		}
		k := ev.Key()
		if prev, ok := byKey[k]; ok {
			prev.Value += ev.Value
			byKey[k] = prev
			continue
		}
		byKey[k] = ev
	}
	out := make([]FallbackCounter, 0, len(byKey))
	for _, ev := range byKey {
		out = append(out, ev)
	}
	return out
}

func parseFallbackSeries(line string) (FallbackCounter, bool) {
	var ev FallbackCounter
	nameEnd := strings.IndexAny(line, "{ ")
	if nameEnd <= 0 {
		return ev, false
	}
	name := strings.TrimSuffix(line[:nameEnd], "_total")
	switch name {
	case fallbackMetricSuccessful:
	case fallbackMetricFailed:
		ev.Failed = true
	default:
		return ev, false
	}
	rest := line[nameEnd:]
	if strings.HasPrefix(rest, "{") {
		closeIdx := strings.LastIndex(rest, "}")
		if closeIdx < 0 {
			return ev, false
		}
		labels := parsePromLabels(rest[1:closeIdx])
		ev.Requested = labels["requested_model"]
		ev.Fallback = labels["fallback_model"]
		rest = rest[closeIdx+1:]
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return ev, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return ev, false
	}
	ev.Value = v
	if ev.Requested == "" || ev.Fallback == "" {
		return ev, false
	}
	return ev, true
}

// parsePromLabels разбирает содержимое фигурных скобок Prometheus:
// key="value",key2="value2" (с экранированием \\, \", \n).
func parsePromLabels(s string) map[string]string {
	out := make(map[string]string)
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == ',' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && s[i] != '=' {
			i++
		}
		key := strings.TrimSpace(s[start:i])
		if i >= len(s) {
			break
		}
		i++ // '='
		if i >= len(s) || s[i] != '"' {
			for i < len(s) && s[i] != ',' {
				i++
			}
			continue
		}
		i++
		var b strings.Builder
		for i < len(s) {
			c := s[i]
			if c == '\\' && i+1 < len(s) {
				switch s[i+1] {
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				default:
					b.WriteByte(s[i+1])
				}
				i += 2
				continue
			}
			if c == '"' {
				i++
				break
			}
			b.WriteByte(c)
			i++
		}
		if key != "" {
			out[key] = b.String()
		}
	}
	return out
}

type fallbackState struct {
	UpdatedAt time.Time         `json:"updated_at"`
	Counters  []FallbackCounter `json:"counters"`
}

// FallbackWatcher — поллинг /metrics/ шлюза и эмит дельт. Поля-швы
// (Client/Now/Emit/Logf/StatePath) подменяются в тестах.
type FallbackWatcher struct {
	Config    func() *config.Config
	ProxyName string // по умолчанию litellm
	Interval  time.Duration
	Client    *http.Client
	StatePath string
	Logf      func(format string, args ...any)
	Emit      func(FallbackEvent)
	Now       func() time.Time
}

// Run — блокирующий цикл (горутина listener'а). Первый опрос — сразу,
// дальше по интервалу (30s по умолчанию).
func (w *FallbackWatcher) Run(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	w.logf("fallback watcher started (%s, tick=%s)", w.proxyName(), interval)
	for {
		if err := w.Scan(ctx); err != nil && ctx.Err() == nil {
			w.logf("fallback watcher: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Scan — один опрос и дифф. Ошибки не фатальны для цикла.
func (w *FallbackWatcher) Scan(ctx context.Context) error {
	cfg := w.Config()
	if cfg == nil {
		return nil
	}
	name := w.proxyName()
	p, ok := cfg.Proxies[name]
	if !ok {
		return nil
	}
	key := strings.TrimSpace(p.Env["LITELLM_MASTER_KEY"])
	if key == "" {
		return fmt.Errorf("%s: нет LITELLM_MASTER_KEY в proxies.env", name)
	}
	origin, err := config.NormalizeOrigin(p.HealthURL)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	counters, err := w.fetchCounters(ctx, origin+"/metrics/", key)
	if err != nil {
		return err
	}

	path := w.statePath()
	st, existed := loadFallbackState(path)
	now := w.now()

	if !existed {
		// Первый запуск: не выдумываем события из исторических счётчиков.
		return saveFallbackState(path, fallbackState{UpdatedAt: now, Counters: counters})
	}

	if fallbackReset(st, counters) {
		w.logf("fallback watcher: счётчики сброшены (рестарт LiteLLM?) — baseline обновлён")
		return saveFallbackState(path, fallbackState{UpdatedAt: now, Counters: counters})
	}

	prev := make(map[string]float64, len(st.Counters))
	for _, c := range st.Counters {
		prev[c.Key()] = c.Value
	}
	for _, c := range counters {
		delta := c.Value - prev[c.Key()]
		if delta <= 0 {
			continue
		}
		ev := FallbackEvent{Requested: c.Requested, Fallback: c.Fallback, Failed: c.Failed, Count: int(delta)}
		if w.Emit != nil {
			w.Emit(ev)
		}
		w.logf("fallback: %s → %s failed=%v count=%d", c.Requested, c.Fallback, c.Failed, int(delta))
	}
	return saveFallbackState(path, fallbackState{UpdatedAt: now, Counters: counters})
}

// fallbackReset — счётчики уменьшились или исчезли: процесс шлюза
// перезапускался, значения несравнимы.
func fallbackReset(st fallbackState, cur []FallbackCounter) bool {
	if len(st.Counters) == 0 {
		return false
	}
	curByKey := make(map[string]float64, len(cur))
	for _, c := range cur {
		curByKey[c.Key()] = c.Value
	}
	for _, old := range st.Counters {
		v, ok := curByKey[old.Key()]
		if !ok || v < old.Value {
			return true
		}
	}
	return false
}

func (w *FallbackWatcher) fetchCounters(ctx context.Context, url, key string) ([]FallbackCounter, error) {
	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metrics: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, fallbackMetricsLimit))
	if err != nil {
		return nil, err
	}
	return ParseFallbackMetrics(string(data)), nil
}

func (w *FallbackWatcher) proxyName() string {
	if strings.TrimSpace(w.ProxyName) != "" {
		return w.ProxyName
	}
	return "litellm"
}

func (w *FallbackWatcher) statePath() string {
	if strings.TrimSpace(w.StatePath) != "" {
		return w.StatePath
	}
	return paths.LogsJoin("gateway", "fallback-counters.json")
}

func (w *FallbackWatcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *FallbackWatcher) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	}
}

func loadFallbackState(path string) (fallbackState, bool) {
	var st fallbackState
	data, err := os.ReadFile(path)
	if err != nil {
		return st, false
	}
	if json.Unmarshal(data, &st) != nil {
		return fallbackState{}, false
	}
	return st, true
}

func saveFallbackState(path string, st fallbackState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fallback-counters.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
