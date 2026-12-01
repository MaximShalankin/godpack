package container

// stats.go — сэмплинг потребления ресурсов контейнерами (
// фаза 0): `docker stats --no-stream` по запущенным контейнерам с
// SessionLabel. Используется воркером телеметрии в listener'е; данные
// уходят в eventlog сессии-владельца (событие container_stats).

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Stats — снимок потребления одного контейнера.
type Stats struct {
	Name          string  // полное имя контейнера (godpack-<session>)
	Session       string  // значение label godpack.session
	MemBytes      int64   // текущее потребление памяти
	MemLimitBytes int64   // лимит (--memory)
	CPUPercent    float64 // загрузка CPU в процентах (100% = 1 ядро)
	PIDs          int64   // число процессов
}

// SampleStats — снимок по всем запущенным контейнерам сессий godpack.
// Остановленные не учитываются (ps без -a): исчезновение контейнера из
// выборки — сигнал «остановлен» для воркера (final-событие с пиками).
func SampleStats() ([]Stats, error) {
	psOut, err := dockerCmd("ps", "--filter", "label="+SessionLabel,
		"--format", `{{.Names}}	{{.Label "`+SessionLabel+`"}}`)
	if err != nil {
		return nil, fmt.Errorf("container: stats ps: %w (%s)", err, strings.TrimSpace(string(psOut)))
	}
	sessions := map[string]string{}
	var names []string
	for _, line := range strings.Split(string(psOut), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, session, _ := strings.Cut(line, "\t")
		if name = strings.TrimSpace(name); name != "" {
			sessions[name] = strings.TrimSpace(session)
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	args := append([]string{"stats", "--no-stream", "--format", "{{json .}}"}, names...)
	statsOut, err := dockerCmd(args...)
	if err != nil {
		return nil, fmt.Errorf("container: stats: %w (%s)", err, strings.TrimSpace(string(statsOut)))
	}
	var out []Stats
	for _, line := range strings.Split(string(statsOut), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		st, err := parseStatsLine(line)
		if err != nil {
			return nil, err
		}
		// Гонка «ps → stats» (контейнер умер между вызовами) — пропускаем.
		session, ok := sessions[st.Name]
		if !ok {
			continue
		}
		st.Session = session
		out = append(out, st)
	}
	return out, nil
}

// statsJSON — строка `docker stats --format '{{json .}}'`.
type statsJSON struct {
	Name     string `json:"Name"`
	CPUPerc  string `json:"CPUPerc"`  // "12.34%"
	MemUsage string `json:"MemUsage"` // "61.5MiB / 4GiB"
	PIDs     string `json:"PIDs"`     // "42"
}

func parseStatsLine(line string) (Stats, error) {
	var raw statsJSON
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return Stats{}, fmt.Errorf("container: stats json: %w (%s)", err, truncateLine(line, 120))
	}
	var st Stats
	st.Name = raw.Name
	cpu, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(raw.CPUPerc), "%"), 64)
	if err != nil {
		return Stats{}, fmt.Errorf("container: stats cpu %q: %w", raw.CPUPerc, err)
	}
	st.CPUPercent = cpu
	used, limit, ok := strings.Cut(raw.MemUsage, "/")
	if !ok {
		return Stats{}, fmt.Errorf("container: stats mem %q: нет разделителя /", raw.MemUsage)
	}
	if st.MemBytes, err = ParseHumanBytes(strings.TrimSpace(used)); err != nil {
		return Stats{}, fmt.Errorf("container: stats mem %q: %w", raw.MemUsage, err)
	}
	if st.MemLimitBytes, err = ParseHumanBytes(strings.TrimSpace(limit)); err != nil {
		return Stats{}, fmt.Errorf("container: stats mem limit %q: %w", raw.MemUsage, err)
	}
	st.PIDs, err = strconv.ParseInt(strings.TrimSpace(raw.PIDs), 10, 64)
	if err != nil {
		return Stats{}, fmt.Errorf("container: stats pids %q: %w", raw.PIDs, err)
	}
	return st, nil
}

// ParseHumanBytes — размер в формате docker («1.5GiB», «512MiB», «1024KiB»,
// «0B») в байты. Суффиксы IEC (KiB/MiB/GiB/TiB) — бинарные; SI-варианты
// (kB/MB/GB) docker stats не выдаёт, но принимаем как бинарные для
// устойчивости.
func ParseHumanBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{
		{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
		{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"kB", 1 << 10},
		{"B", 1},
	} {
		if strings.HasSuffix(s, u.suffix) {
			mult = u.mult
			s = strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			break
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("число %q: %w", s, err)
	}
	return int64(v * float64(mult)), nil
}

// truncateLine — короткий хвост строки для сообщений об ошибках.
func truncateLine(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
