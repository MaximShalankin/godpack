package main

// egress_watch.go — наблюдаемость egress-прокси:
// access.log squid смонтирован на хост (~/.godpack-logs/egress/), воркер
// listener'а инкрементально читает его и deny-хиты (TCP_DENIED) шлёт
// троттленным пином in.egress.denied в шину; doctor показывает счётчик
// deny. Активно только в режиме container.egress=proxy.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// egressDeniedPin — пин deny-хитов egress-прокси.
const egressDeniedPin = "in.egress.denied"

var (
	// egressWatchScanEvery — период дочитки access.log.
	egressWatchScanEvery = 5 * time.Second
	// egressWatchEmitEvery — троттлинг пина: не чаще одного сводного за
	// окно (bursts deny не должны спамить шину/провода).
	egressWatchEmitEvery = time.Minute
	// egressWatchMaxSamples — сколько примеров deny кладём в payload.
	egressWatchMaxSamples = 5
)

// egressLogDir — host-каталог логов прокси (монтируется в контейнер как
// /var/log/squid; см. EgressSpec.LogDir).
func egressLogDir() string {
	return filepath.Join(paths.Home(), ".godpack-logs", "egress")
}

// egressConfDir — host-каталог сгенерированной squid-политики
// (; монтируется ro в прокси, см. EgressSpec.ConfDir).
func egressConfDir() string {
	return filepath.Join(paths.Home(), ".godpack-logs", "egress", "conf")
}

// egressAccessLogPath — access.log squid на хосте.
func egressAccessLogPath() string {
	return filepath.Join(egressLogDir(), "access.log")
}

// egressDenyEntry — один deny-хит access.log.
type egressDenyEntry struct {
	Client string // IP контейнера-клиента
	Method string // CONNECT/GET/...
	URL    string // целевой адресат
}

// parseEgressDenied — deny-хиты из новых строк access.log (чистая
// функция). Нативный формат squid:
//
//	<ts> <elapsed> <client> <code>/<status> <bytes> <method> <url> ...
func parseEgressDenied(data []byte) []egressDenyEntry {
	var out []egressDenyEntry
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 || !strings.HasPrefix(fields[3], "TCP_DENIED") {
			continue
		}
		out = append(out, egressDenyEntry{
			Client: fields[2],
			Method: fields[5],
			URL:    fields[6],
		})
	}
	return out
}

// egressDenyBatcher — накопление deny-хитов с троттлингом эмита:
// add возвращает батч не чаще раза за окно every.
type egressDenyBatcher struct {
	every    time.Duration
	lastEmit time.Time
	pending  []egressDenyEntry
}

// add добавляет хиты; если окно истекло и есть накопленное — возвращает
// батч для эмита (и сбрасывает накопленное), иначе nil.
func (b *egressDenyBatcher) add(now time.Time, entries []egressDenyEntry) []egressDenyEntry {
	b.pending = append(b.pending, entries...)
	if len(b.pending) == 0 || now.Sub(b.lastEmit) < b.every {
		return nil
	}
	out := b.pending
	b.pending = nil
	b.lastEmit = now
	return out
}

// egressLogReader — инкрементальный reader access.log: позиция внутри
// процесса (история при рестарте listener'а не реплеится), дочитка
// только до последней полной строки, переживает truncate/ротацию.
type egressLogReader struct {
	path   string
	offset int64
}

// newEgressLogReader — reader с конца файла (без replay истории).
func newEgressLogReader(path string) *egressLogReader {
	r := &egressLogReader{path: path}
	if fi, err := os.Stat(path); err == nil {
		r.offset = fi.Size()
	}
	return r
}

// readNew — новые полные строки с прошлого вызова. os.IsNotExist —
// не ошибка (лог ещё не создан): nil, nil.
func (r *egressLogReader) readNew() ([]byte, error) {
	fi, err := os.Stat(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if fi.Size() < r.offset {
		r.offset = 0 // truncate/ротация — читаем с начала
	}
	if fi.Size() == r.offset {
		return nil, nil
	}
	f, err := os.Open(r.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(r.offset, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	// Только до последней полной строки: хвост без '\n' дочитаем в
	// следующий проход (squid допишет строку).
	if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
		r.offset += int64(i) + 1
		return data[:i+1], nil
	}
	return nil, nil
}

// startEgressWatch — воркер listener'а. Только в режиме
// egress=proxy: в off access.log на хосте нет и смотреть не за чем.
func startEgressWatch(cfg *Config) {
	if cfg == nil || cfg.ContainerEgressMode() != "proxy" {
		return
	}
	reader := newEgressLogReader(egressAccessLogPath())
	batcher := &egressDenyBatcher{every: egressWatchEmitEvery}
	go func() {
		ticker := time.NewTicker(egressWatchScanEvery)
		defer ticker.Stop()
		for now := range ticker.C {
			data, err := reader.readNew()
			if err != nil {
				logDebug("egress-watch: read %s: %v", reader.path, err)
				continue
			}
			if len(data) == 0 {
				continue
			}
			if batch := batcher.add(now, parseEgressDenied(data)); batch != nil {
				emitEgressDenied(batch)
			}
		}
	}()
}

// egressDeniedSamples — payload-сэмплы deny-хитов (чистая функция).
// : сэмплы обогащаются session/level по reconcile-снимку
// (IP→session); неизвестный IP — без обогащения (implicit deny: такого
// клиента в политике нет).
func egressDeniedSamples(batch []egressDenyEntry, st egressAppliedState) []map[string]any {
	samples := batch
	if len(samples) > egressWatchMaxSamples {
		samples = samples[:egressWatchMaxSamples]
	}
	sessionByIP := make(map[string]string, len(st.IPs))
	for session, ip := range st.IPs {
		sessionByIP[ip] = session
	}
	list := make([]map[string]any, 0, len(samples))
	for _, e := range samples {
		sample := map[string]any{
			"client": e.Client,
			"method": e.Method,
			"url":    pinText(e.URL, 120),
		}
		if session, ok := sessionByIP[e.Client]; ok {
			sample["session"] = session
			if level := st.Levels[session]; level != "" {
				sample["level"] = level
			}
		}
		list = append(list, sample)
	}
	return list
}

// emitEgressDenied — сводный пин deny-хитов за окно (best-effort).
func emitEgressDenied(batch []egressDenyEntry) {
	emitPin(pins.Event{
		Pin:    egressDeniedPin,
		Source: "egress-watch",
		Payload: map[string]any{
			"kind":    "egress_denied",
			"count":   len(batch),
			"samples": egressDeniedSamples(batch, currentEgressState()),
		},
	})
}

// countEgressDenied — число deny-хитов в хвосте access.log (doctor,
// ). Файл может отсутствовать (прокси без mount'а логов)
// — тогда 0, nil.
func countEgressDenied(path string) (int, error) {
	const tail = 512 * 1024 // лог не ротируется — считаем по хвосту
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if fi.Size() > tail {
		if _, err := f.Seek(fi.Size()-tail, io.SeekStart); err != nil {
			return 0, err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return 0, err
	}
	return bytes.Count(data, []byte("TCP_DENIED")), nil
}
