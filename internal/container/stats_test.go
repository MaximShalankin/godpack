package container

import (
	"strings"
	"testing"
)

func TestParseHumanBytes(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"0B", 0},
		{"1024B", 1024},
		{"1KiB", 1 << 10},
		{"61.5MiB", int64(61.5 * (1 << 20))},
		{"512MiB", 512 << 20},
		{"4GiB", 4 << 30},
		{"1.5GiB", int64(1.5 * (1 << 30))},
		{"2TiB", 2 << 40},
		{"  4GiB  ", 4 << 30},
	}
	for _, c := range cases {
		got, err := ParseHumanBytes(c.in)
		if err != nil {
			t.Fatalf("ParseHumanBytes(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("ParseHumanBytes(%q) = %d, want %d", c.in, got, c.want)
		}
	}
	if _, err := ParseHumanBytes("abc"); err == nil {
		t.Fatal("ParseHumanBytes(abc): ожидалась ошибка")
	}
}

func TestParseStatsLine(t *testing.T) {
	line := `{"BlockIO":"0B / 0B","CPUPerc":"12.34%","Container":"abc","ID":"abc","MemPerc":"1.47%","MemUsage":"61.5MiB / 4GiB","Name":"godpack-demo","NetIO":"1kB / 2kB","PIDs":"42"}`
	st, err := parseStatsLine(line)
	if err != nil {
		t.Fatalf("parseStatsLine: %v", err)
	}
	if st.Name != "godpack-demo" {
		t.Fatalf("Name = %q", st.Name)
	}
	if st.CPUPercent != 12.34 {
		t.Fatalf("CPUPercent = %v", st.CPUPercent)
	}
	if st.MemBytes != int64(61.5*(1<<20)) {
		t.Fatalf("MemBytes = %d", st.MemBytes)
	}
	if st.MemLimitBytes != 4<<30 {
		t.Fatalf("MemLimitBytes = %d", st.MemLimitBytes)
	}
	if st.PIDs != 42 {
		t.Fatalf("PIDs = %d", st.PIDs)
	}
}

func TestParseStatsLineBad(t *testing.T) {
	for _, line := range []string{
		`{not json`,
		`{"Name":"x","CPUPerc":"abc%","MemUsage":"1MiB / 1GiB","PIDs":"1"}`,
		`{"Name":"x","CPUPerc":"1%","MemUsage":"1MiB","PIDs":"1"}`,
		`{"Name":"x","CPUPerc":"1%","MemUsage":"1MiB / 1GiB","PIDs":"x"}`,
	} {
		if _, err := parseStatsLine(line); err == nil {
			t.Fatalf("parseStatsLine(%s): ожидалась ошибка", line)
		}
	}
}

func TestSampleStats(t *testing.T) {
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte("godpack-alpha\talpha\ngodpack-beta\tbeta\n"), nil
		case "stats":
			return []byte(strings.Join([]string{
				`{"CPUPerc":"5.00%","MemUsage":"100MiB / 4GiB","Name":"godpack-alpha","PIDs":"10"}`,
				`{"CPUPerc":"50.00%","MemUsage":"1GiB / 4GiB","Name":"godpack-beta","PIDs":"99"}`,
				// гонка ps→stats: контейнер уже не в ps — пропускается
				`{"CPUPerc":"1.00%","MemUsage":"1MiB / 4GiB","Name":"godpack-ghost","PIDs":"1"}`,
			}, "\n") + "\n"), nil
		}
		t.Fatalf("unexpected args: %v", args)
		return nil, nil
	}, okLook)

	stats, err := SampleStats()
	if err != nil {
		t.Fatalf("SampleStats: %v", err)
	}
	if len(stats) != 2 {
		t.Fatalf("len(stats) = %d, want 2", len(stats))
	}
	if stats[0].Session != "alpha" || stats[1].Session != "beta" {
		t.Fatalf("sessions = %q, %q", stats[0].Session, stats[1].Session)
	}
	// stats вызван одним вызовом с обоими именами
	joined := strings.Join(*calls, "\n")
	if !strings.Contains(joined, "stats --no-stream --format {{json .}} godpack-alpha godpack-beta") {
		t.Fatalf("stats call: %s", joined)
	}
}

func TestSampleStatsNoContainers(t *testing.T) {
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		if args[0] != "ps" {
			t.Fatalf("stats без контейнеров не должен вызываться: %v", args)
		}
		return []byte(""), nil
	}, okLook)
	stats, err := SampleStats()
	if err != nil || len(stats) != 0 {
		t.Fatalf("SampleStats = %v, %v", stats, err)
	}
	_ = calls
}
