package statusfeed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// F4 T1: свежий валидный снимок → ok; границы stale/dead; невалидное и
// отсутствующее — invalid с причиной; Snapshot не nil во всех «живых»
// статусах (читатель может рендерить кадр с плашкой).
func TestReadSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")

	genAt := time.Date(2026, 10, 10, 14, 0, 0, 0, time.UTC)
	fresh := strings.Replace(string(readFixture(t, "valid.json")),
		"2026-10-10T14:00:00+03:00", genAt.Format(time.RFC3339), 1)
	if err := os.WriteFile(path, []byte(fresh), 0644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		now  time.Time
		want ReadStatus
	}{
		{"fresh", genAt.Add(10 * time.Second), ReadOK},
		{"boundary stale", genAt.Add(31 * time.Second), ReadStale},
		{"stale", genAt.Add(2 * time.Minute), ReadStale},
		{"boundary dead", genAt.Add(5*time.Minute + time.Second), ReadDead},
		{"reader clock ahead", genAt.Add(-time.Minute), ReadOK}, // не штрафуем
	}
	for _, c := range cases {
		res := ReadSnapshot(path, c.now)
		if res.Status != c.want {
			t.Errorf("%s: status=%s, want %s", c.name, res.Status, c.want)
		}
		if res.Snapshot == nil {
			t.Errorf("%s: snapshot must be non-nil for %s", c.name, c.want)
		}
	}

	// Нет файла.
	res := ReadSnapshot(filepath.Join(dir, "absent.json"), genAt)
	if res.Status != ReadInvalid || res.Snapshot != nil || res.Reason == "" {
		t.Errorf("absent file: %+v", res)
	}
	// Битый JSON.
	os.WriteFile(path, []byte("{oops"), 0644)
	res = ReadSnapshot(path, genAt)
	if res.Status != ReadInvalid || res.Snapshot != nil {
		t.Errorf("corrupt: %+v", res)
	}
	// Несовместимая версия схемы — invalid с упоминанием версии.
	os.WriteFile(path, readFixture(t, "bad_version.json"), 0644)
	res = ReadSnapshot(path, genAt)
	if res.Status != ReadInvalid || !strings.Contains(res.Reason, "schema_version") {
		t.Errorf("bad version: %+v", res)
	}
}
