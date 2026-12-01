package webui

// addons_worker_pins_test.go — сокеты ядра для внешних воркеров аддонов
//:
// - advisory-пины из pins.provides дискового манифеста регистрируются в
// шине, emit воркера по HTTP доходит до подписчиков;
// - реле out.*-пинов: POST /api/pins/call → очередь → long-poll
// GET /api/addons/<id>/worker/calls (at-most-once, receipt {queued:true});
// - аддон без capability "worker" не получает ручку воркера;
// - гибрид статики: дисковый файл переопределяет обработчик ядра,
// остальные пути достаются обработчику (waves);
// - вызов out-пина без подключённого воркера — ошибка, а не подвес.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// workerManifestT — манифест дискового аддона с внешним воркером:
// in-пин (снапшоты воркера) + out-пин (вызовы из панели/ядра).
func workerManifestT(id string) string {
	return fmt.Sprintf(`{
	  "title": "Worker test %s",
	  "version": "1",
	  "capabilities": ["worker"],
	  "pins": { "provides": ["in.%s.snap", "out.%s.ping"] }
	}`, id, id, id)
}

// swapWorkerCalls — свежий общепроцессный мост на время теста: очереди
// параллельных тестов не должны пересекаться.
func swapWorkerCalls(t *testing.T) *addons.WorkerBridge {
	t.Helper()
	old := addons.WorkerCalls
	bridge := addons.NewWorkerBridge()
	addons.WorkerCalls = bridge
	t.Cleanup(func() { addons.WorkerCalls = old })
	return bridge
}

func TestAdvisoryPinsRegisteredAndEmit(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)

	writeDiskAddon(t, "wdem1", map[string]string{
		"manifest.json": workerManifestT("wdem1"),
	})
	ScanExternalAddons()

	// Дескрипторы из манифеста: in — state, out — call, домен = id аддона.
	d, ok := bus.Registry().Lookup("in.wdem1.snap")
	if !ok || d.Kind != pins.KindIn || d.Mode != pins.ModeState {
		t.Fatalf("in-пин не зарегистрирован из манифеста: %+v %v", d, ok)
	}
	if d, ok := bus.Registry().Lookup("out.wdem1.ping"); !ok || d.Kind != pins.KindOut || d.Mode != pins.ModeCall {
		t.Fatalf("out-пин не зарегистрирован: %+v %v", d, ok)
	}
	if ids := bus.ProviderIDs("out.wdem1.ping"); len(ids) != 1 || ids[0] != "wdem1" {
		t.Fatalf("реле-провайдер не встал на out-пин: %v", ids)
	}

	// Подписчик шины получает emit воркера (POST /api/pins/emit/…).
	sub, err := bus.Subscribe("in.wdem1.snap", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	resp, body := pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.wdem1.snap",
		`{"source":"wdem1","payload":{"rows":[{"provider":"GLM","left_pct":42}],"cycle":7}}`, srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("emit: status=%d body=%s", resp.StatusCode, body)
	}
	var em struct {
		OK       bool   `json:"ok"`
		Pin      string `json:"pin"`
		Revision int    `json:"revision"`
	}
	if err := json.Unmarshal(body, &em); err != nil {
		t.Fatal(err)
	}
	if !em.OK || em.Pin != "in.wdem1.snap" || em.Revision != 1 {
		t.Fatalf("emit response = %+v", em)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !sub.Wait(ctx) {
		t.Fatal("подписчик не дождался события")
	}
	evs, _ := sub.Poll()
	if len(evs) != 1 {
		t.Fatalf("событий = %d", len(evs))
	}
	var payload struct {
		Cycle int `json:"cycle"`
		Rows  []struct {
			Provider string `json:"provider"`
			LeftPct  int    `json:"left_pct"`
		} `json:"rows"`
	}
	raw, err := json.Marshal(evs[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Cycle != 7 || len(payload.Rows) != 1 || payload.Rows[0].LeftPct != 42 {
		t.Fatalf("payload = %+v", payload)
	}
	if evs[0].Source != "wdem1" {
		t.Fatalf("source = %q", evs[0].Source)
	}

	// Пин, не объявленный в манифесте, — не принимается.
	resp, body = pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.wdem1.secret",
		`{"payload":{"x":1}}`, srv.token)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("undeclared pin accepted: %s", body)
	}
}

func TestWorkerCallsRelayRoundTrip(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	swapWorkerCalls(t)

	writeDiskAddon(t, "wdem2", map[string]string{
		"manifest.json": workerManifestT("wdem2"),
	})
	ScanExternalAddons()

	// Вызов out-пина блокируется до pickup — шлём в горутине.
	type callOut struct {
		status int
		body   string
		res    pins.Result
		err    error
	}
	done := make(chan callOut, 1)
	go func() {
		// Без t.Fatal: goroutine не тестовая — ошибки возвращаем в канал.
		req, rerr := http.NewRequest(http.MethodPost, ts.URL+"/api/pins/call/out.wdem2.ping",
			strings.NewReader(`{"payload":{"display":true},"timeout_ms":5000}`))
		if rerr != nil {
			done <- callOut{err: rerr}
			return
		}
		req.Header.Set("X-Godpack-Token", srv.token)
		req.Header.Set("Content-Type", "application/json")
		resp, derr := http.DefaultClient.Do(req)
		if derr != nil {
			done <- callOut{err: derr}
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var res pins.Result
		_ = json.Unmarshal(raw, &res)
		done <- callOut{status: resp.StatusCode, body: string(raw), res: res}
	}()

	// Воркер забирает вызов long-poll'ом.
	deadline := time.Now().Add(4 * time.Second)
	var calls []addons.WorkerCall
	for time.Now().Before(deadline) && len(calls) == 0 {
		resp, body := pinsReq(t, ts, http.MethodGet, "/api/addons/wdem2/worker/calls?wait=2", "", srv.token)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("worker/calls: status=%d body=%s", resp.StatusCode, body)
		}
		var poll struct {
			Addon string              `json:"addon"`
			Calls []addons.WorkerCall `json:"calls"`
		}
		if err := json.Unmarshal(body, &poll); err != nil {
			t.Fatal(err)
		}
		if poll.Addon != "wdem2" {
			t.Fatalf("addon = %q", poll.Addon)
		}
		calls = poll.Calls
	}
	if len(calls) != 1 {
		t.Fatalf("воркер не забрал вызов: %v", calls)
	}
	c := calls[0]
	if c.Pin != "out.wdem2.ping" || c.ID == "" {
		t.Fatalf("call = %+v", c)
	}
	if disp, _ := c.Payload["display"].(bool); !disp {
		t.Fatalf("payload = %+v", c.Payload)
	}
	if !strings.HasPrefix(c.Caller, "owner") {
		t.Fatalf("caller = %q", c.Caller)
	}

	// Реле отвечает квитанцией {queued:true} — как только вызов забран.
	out := <-done
	if out.err != nil {
		t.Fatalf("call: %v", out.err)
	}
	if out.status != http.StatusOK {
		t.Fatalf("call status = %d body = %s", out.status, out.body)
	}
	if !out.res.OK || len(out.res.Results) != 1 || !out.res.Results[0].OK {
		t.Fatalf("call result = %+v", out.res)
	}
	queued, _ := out.res.Results[0].Detail["queued"].(bool)
	if !queued {
		t.Fatalf("detail без queued: %+v", out.res.Results[0].Detail)
	}
	if got, _ := out.res.Results[0].Detail["call_id"].(string); got != c.ID {
		t.Fatalf("call_id = %q, want %q", got, c.ID)
	}

	// At-most-once: второй poll пуст.
	resp, body := pinsReq(t, ts, http.MethodGet, "/api/addons/wdem2/worker/calls?wait=1", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second poll: %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), `"calls":[]`) {
		t.Fatalf("вызов отдан повторно: %s", body)
	}

	// Без токена очередь вызовов не отдаётся (payload'ы мутаций).
	resp, _ = pinsReq(t, ts, http.MethodGet, "/api/addons/wdem2/worker/calls", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("worker/calls без токена: %d", resp.StatusCode)
	}
}

func TestWorkerCallsRequiresWorkerCapability(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	swapWorkerCalls(t)

	writeDiskAddon(t, "wdem3", map[string]string{
		"manifest.json": `{"title":"Plain","version":"1"}`,
	})
	ScanExternalAddons()

	// Аддон есть, но capability "worker" не объявлена → 404.
	resp, body := pinsReq(t, ts, http.MethodGet, "/api/addons/wdem3/worker/calls?wait=1", "", srv.token)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("plain addon: status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "воркера") {
		t.Fatalf("body = %s", body)
	}
	// Неизвестный аддон → 404.
	resp, _ = pinsReq(t, ts, http.MethodGet, "/api/addons/ghost/worker/calls?wait=1", "", srv.token)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("ghost: %d", resp.StatusCode)
	}
}

func TestAddonStaticDiskOverridesHandler(t *testing.T) {
	// newTestWebUI: отдача статики проходит гейт конфига (s.config),
	// а в pins-харнессе конфига на диске нет.
	srv, ts := newTestWebUI(t)

	// Гибрид waves: Go-обработчик ядра (API) + дисковая панель. Файл на
	// диске переопределяет обработчик, остальные пути — обработчику.
	addons.RegisterHandler("wdisk4", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "handler:%s", r.URL.Path)
	}))
	writeDiskAddon(t, "wdisk4", map[string]string{
		"manifest.json": `{"title":"Disk hybrid","version":"1",
		  "panels":[{"slot":"overview","title":"D","entry":"panel.js"}]}`,
		"panel.js": "// disk panel",
	})
	ScanExternalAddons()

	// Статический файл есть на диске → отдаётся диск, не обработчик.
	resp, body := pinsReq(t, ts, http.MethodGet, "/addons/wdisk4/panel.js", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("panel.js: %d", resp.StatusCode)
	}
	if got := string(body); got != "// disk panel" {
		t.Fatalf("panel.js = %q (ожидался диск, а не обработчик)", got)
	}

	// Пути без дискового файла (API обработчика) → обработчик ядра.
	resp, body = pinsReq(t, ts, http.MethodGet, "/addons/wdisk4/api/data.json", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("api: %d", resp.StatusCode)
	}
	if got := string(body); got != "handler:/api/data.json" {
		t.Fatalf("api = %q", got)
	}
}

func TestRelayWithoutWorkerFails(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	swapWorkerCalls(t)

	writeDiskAddon(t, "wdem5", map[string]string{
		"manifest.json": workerManifestT("wdem5"),
	})
	ScanExternalAddons()

	// Воркер не подключён: реле ждёт pickup в бюджете вызова
	// (timeout_ms - запас) и отвечает ошибкой — вызов не подвисает.
	start := time.Now()
	resp, body := pinsReq(t, ts, http.MethodPost, "/api/pins/call/out.wdem5.ping",
		`{"payload":{},"timeout_ms":1200}`, srv.token)
	elapsed := time.Since(start)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var res pins.Result
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Status != pins.OpFailed {
		t.Fatalf("res = %+v", res)
	}
	if len(res.Results) != 1 || !strings.Contains(res.Results[0].Error, "не подключён") {
		t.Fatalf("results = %+v", res.Results)
	}
	if elapsed < 500*time.Millisecond {
		t.Fatalf("реле не дожидалось pickup: %v", elapsed)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("реле вышло за бюджет вызова: %v", elapsed)
	}
}
