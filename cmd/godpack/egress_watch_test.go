package main

// egress_watch_test.go — наблюдаемость egress-прокси:
// парсер access.log, троттлинг батчера, инкрементальный reader, счётчик
// deny для doctor. Docker/шина не требуются.

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

const egressSampleLog = `1795413856.405    331 172.19.0.3 TCP_TUNNEL/200 6817 CONNECT api.github.com:443 - HIER_DIRECT/140.82.121.6 -
1795413879.550      0 172.19.0.3 TCP_DENIED/403 3418 GET http://host.docker.internal:8787/ - HIER_NONE/- text/html
1795413879.862    146 172.19.0.3 TCP_DENIED/403 3390 GET http://192.168.1.1/ - HIER_NONE/- text/html
1795413880.000      1 172.19.0.3 TCP_MISS/200 3393 GET http://host.docker.internal:4000/ - HIER_DIRECT/192.168.65.254 text/html
`

func TestParseEgressDenied(t *testing.T) {
	got := parseEgressDenied([]byte(egressSampleLog))
	want := []egressDenyEntry{
		{Client: "172.19.0.3", Method: "GET", URL: "http://host.docker.internal:8787/"},
		{Client: "172.19.0.3", Method: "GET", URL: "http://192.168.1.1/"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseEgressDenied = %+v, want %+v", got, want)
	}
	// Пустой/мусорный ввод — без паники и без хитов.
	for _, in := range []string{"", "\n\n", "garbage\n", "a b c d e f\n"} {
		if got := parseEgressDenied([]byte(in)); len(got) != 0 {
			t.Errorf("parseEgressDenied(%q) = %+v, want none", in, got)
		}
	}
}

func TestEgressDenyBatcherThrottle(t *testing.T) {
	b := &egressDenyBatcher{every: time.Minute}
	t0 := time.Now()
	hit := []egressDenyEntry{{Client: "c", Method: "GET", URL: "u"}}
	// Первый батч уходит сразу (свежий deny — своевременный сигнал).
	if got := b.add(t0, hit); len(got) != 1 {
		t.Fatalf("first batch must emit: %v", got)
	}
	// Внутри окна — копим.
	if got := b.add(t0.Add(10*time.Second), hit); got != nil {
		t.Fatalf("within window must not emit: %v", got)
	}
	if got := b.add(t0.Add(30*time.Second), hit); got != nil {
		t.Fatalf("within window must not emit: %v", got)
	}
	// Окно истекло — сводный батч из накопленного.
	if got := b.add(t0.Add(61*time.Second), nil); len(got) != 2 {
		t.Fatalf("window flush = %v, want 2 accumulated", got)
	}
	// Пустой вход после флаша не эмитит.
	if got := b.add(t0.Add(2*time.Minute), nil); got != nil {
		t.Fatalf("empty pending must not emit: %v", got)
	}
}

func TestEgressLogReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(path, []byte(egressSampleLog), 0o600); err != nil {
		t.Fatal(err)
	}
	// Reader стартует с конца: история не реплеится.
	r := newEgressLogReader(path)
	if data, err := r.readNew(); err != nil || data != nil {
		t.Fatalf("initial readNew = %q, %v; want nil", data, err)
	}
	// Дописали полную строку — читается она.
	line := "1795413881.000 0 172.19.0.4 TCP_DENIED/403 100 GET http://10.0.0.1/ - HIER_NONE/- text/html\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
	f.Close()
	data, err := r.readNew()
	if err != nil || string(data) != line {
		t.Fatalf("readNew = %q, %v; want appended line", data, err)
	}
	// Незавершённая строка (без \n) откладывается на следующий проход.
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("partial-without-newline")
	f.Close()
	if data, err := r.readNew(); err != nil || data != nil {
		t.Fatalf("partial line must wait: %q, %v", data, err)
	}
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("-done\n")
	f.Close()
	data, err = r.readNew()
	if err != nil || string(data) != "partial-without-newline-done\n" {
		t.Fatalf("completed line = %q, %v", data, err)
	}
	// Truncate (ротация): offset > size → читаем с начала.
	if err := os.WriteFile(path, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err = r.readNew()
	if err != nil || string(data) != "new\n" {
		t.Fatalf("after truncate = %q, %v", data, err)
	}
	// Отсутствующий файл — не ошибка.
	missing := newEgressLogReader(filepath.Join(t.TempDir(), "absent.log"))
	if data, err := missing.readNew(); err != nil || data != nil {
		t.Fatalf("missing file = %q, %v; want nil,nil", data, err)
	}
}

func TestCountEgressDenied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(path, []byte(egressSampleLog), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := countEgressDenied(path)
	if err != nil || n != 2 {
		t.Fatalf("countEgressDenied = %d, %v; want 2", n, err)
	}
	// Отсутствующий файл — 0 без ошибки (прокси мог быть без mount'а).
	n, err = countEgressDenied(filepath.Join(t.TempDir(), "absent.log"))
	if err != nil || n != 0 {
		t.Fatalf("absent = %d, %v; want 0,nil", n, err)
	}
}

// : deny-сэмплы обогащаются session/level по reconcile-снимку.
func TestEgressDeniedSamplesEnrichment(t *testing.T) {
	batch := []egressDenyEntry{
		{Client: "172.20.0.2", Method: "CONNECT", URL: "webhook.site:443"},
		{Client: "172.20.0.9", Method: "CONNECT", URL: "evil.example:443"},
	}
	st := egressAppliedState{
		Levels: map[string]string{"bot": "locked"},
		IPs:    map[string]string{"bot": "172.20.0.2"},
	}
	samples := egressDeniedSamples(batch, st)
	if len(samples) != 2 {
		t.Fatalf("samples = %v", samples)
	}
	if samples[0]["session"] != "bot" || samples[0]["level"] != "locked" {
		t.Fatalf("known client must be enriched: %v", samples[0])
	}
	if _, ok := samples[1]["session"]; ok {
		t.Fatalf("unknown client stays without session (implicit deny): %v", samples[1])
	}
	// Без reconcile-снимка — чистые сэмплы (поведение).
	plain := egressDeniedSamples(batch, egressAppliedState{})
	if _, ok := plain[0]["session"]; ok {
		t.Fatalf("empty state must not enrich: %v", plain[0])
	}
}
