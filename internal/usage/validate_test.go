package usage

// validate_test.go — версия схемы записи: AppendTo/AppendManyTo
// проставляют v, валидатор различает legacy/ok/bad.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAppendToSetsSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	rec := Record{Project: "p", Backend: "b", Model: "m", MsgID: "x", In: 1}
	if err := AppendTo(dir, rec); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("файлов: %d", len(files))
	}
	rep, err := ValidateFile(files[0], 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 1 || rep.Legacy != 0 || rep.Bad != 0 {
		t.Fatalf("rep = %+v, ожидалась 1 валидная версионная запись", rep)
	}
}

func TestAppendManyToSetsSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	recs := []Record{
		{Project: "p", Backend: "b", MsgID: "a", TS: time.Date(2026, 11, 20, 1, 0, 0, 0, time.Local)},
		{Project: "p", Backend: "b", MsgID: "b", TS: time.Date(2026, 11, 21, 1, 0, 0, 0, time.UTC)},
	}
	if err := AppendManyTo(dir, recs); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	bad := 0
	for _, f := range files {
		rep, err := ValidateFile(f, 0)
		if err != nil {
			t.Fatal(err)
		}
		bad += rep.Bad + rep.Legacy
	}
	if bad != 0 {
		t.Fatalf("legacy/bad записей после AppendManyTo: %d", bad)
	}
}

func TestValidateFileLegacyAndBad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "2026-01-01.jsonl")
	content := `{"ts":"2026-01-01T00:00:00Z","project":"p","backend":"b","model":"m","msg_id":"l"}` + "\n" + // legacy
		"{oops\n" +
		`{"v":999,"project":"p"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := ValidateFile(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 3 || rep.Legacy != 1 || rep.Bad != 2 {
		t.Fatalf("rep = %+v, want Total=3 Legacy=1 Bad=2", rep)
	}
}
