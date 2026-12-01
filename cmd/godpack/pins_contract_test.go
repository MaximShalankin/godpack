package main

// pins_contract_test.go — контрактные инварианты каталога (T1):
// канонические payload'ы проходят схемы; у каждого out-пина есть
// провайдер, либо он опасный/отложенный; дескрипторы полны.

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestCorePinSchemasAcceptCanonicalPayloads(t *testing.T) {
	bus := pinsBus
	if bus == nil {
		t.Fatal("pinsBus не инициализирован")
	}
	in := []struct {
		pin     string
		payload map[string]any
	}{
		{"in.agent.event", map[string]any{"event": "turn_end"}},
		{"in.session.state", map[string]any{"state": "working"}},
		{"in.sessions.snapshot", map[string]any{"sessions": []any{}}},
		{"in.inbox.message", map[string]any{"from": "proj", "kind": "request"}},
		{"in.transcript.error", map[string]any{"kind": "api_error"}},
		{"in.interp.note", map[string]any{"trigger": "pretooluse"}},
		{"in.instance.event", map[string]any{"project": "p", "instance": "i001", "kind": "created"}},
		{"in.schedule.tick", map[string]any{"name": "a", "outcome": "executed"}},
		{"in.telegram.update", map[string]any{"kind": "message"}},
		{"in.web.action", map[string]any{"action": "send"}},
	}
	for _, tc := range in {
		d, ok := bus.Registry().Lookup(tc.pin)
		if !ok {
			t.Errorf("%s: нет в каталоге", tc.pin)
			continue
		}
		if err := d.Schemas.Payload.Validate(tc.payload); err != nil {
			t.Errorf("%s: payload не проходит схему: %v", tc.pin, err)
		}
		// Мутационная страховка: без обязательных полей схема отвергает.
		if len(d.Schemas.Payload.Required) > 0 {
			if err := d.Schemas.Payload.Validate(map[string]any{}); err == nil {
				t.Errorf("%s: пустой payload прошёл схему", tc.pin)
			}
		}
	}

	out := []struct {
		pin     string
		payload map[string]any
	}{
		{"out.notify.text", map[string]any{"text": "hi"}},
		{"out.notify.edit", map[string]any{"text": "x", "message_id": 1}},
		{"out.notify.media", map[string]any{"kind": "photo", "path": "/tmp/x.png"}},
		{"out.notify.topic", map[string]any{"session": "demo"}},
		{"out.notify.keyboard", map[string]any{"text": "hi", "buttons": []any{[]any{
			map[string]any{"text": "OK", "data": "ok"},
		}}}},
		{"out.session.send", map[string]any{"text": "hi", "session": "demo"}},
		{"out.session.stop", map[string]any{"session": "demo"}},
		{"out.automation.run", map[string]any{"name": "a"}},
		{"out.session.spawn", map[string]any{"session": "demo"}},
		{"out.instance.request", map[string]any{"project": "p"}},
		{"out.session.answer", map[string]any{"session": "demo"}},
		{"out.session.attach", map[string]any{"session": "demo", "path": "/tmp/x"}},
		{"out.session.action", map[string]any{"name": "last"}},
		{"out.event.append", map[string]any{"session": "demo", "type": "system"}},
		{"out.http.request", map[string]any{"url": "http://127.0.0.1/"}},
		{"out.shell.exec", map[string]any{"cmd": "echo hi"}},
		{"out.fs.write", map[string]any{"path": "/tmp/x"}},
	}
	for _, tc := range out {
		d, ok := bus.Registry().Lookup(tc.pin)
		if !ok {
			t.Errorf("%s: нет в каталоге", tc.pin)
			continue
		}
		if err := d.Schemas.Input.Validate(tc.payload); err != nil {
			t.Errorf("%s: input не проходит схему: %v", tc.pin, err)
		}
		if len(d.Schemas.Input.Required) > 0 {
			if err := d.Schemas.Input.Validate(map[string]any{}); err == nil {
				t.Errorf("%s: пустой input прошёл схему", tc.pin)
			}
		}
	}
}

func TestDescriptorInvariants(t *testing.T) {
	bus := pinsBus
	for _, d := range bus.Registry().List() {
		if !pins.ValidID(d.ID) {
			t.Errorf("%s: неверный id", d.ID)
		}
		if d.V != 1 {
			t.Errorf("%s: v=%d", d.ID, d.V)
		}
		if d.Title == "" {
			t.Errorf("%s: пустой title", d.ID)
		}
		if d.Stability != pins.StabilityStable && d.Stability != pins.StabilityBeta &&
			d.Stability != pins.StabilityExperimental {
			t.Errorf("%s: stability=%q", d.ID, d.Stability)
		}
		if d.Limits.MaxPayloadBytes <= 0 || d.Limits.MaxSubscriptions <= 0 {
			t.Errorf("%s: limits=%+v", d.ID, d.Limits)
		}
	}
}

// TestOutPinsHaveProviderOrDeferred — новый out-пин без провайдера должен
// быть либо опасным (выключен), либо явно отложенным. Иначе он «есть в
// каталоге, но вызвать нельзя» — незамеченный долг.
func TestOutPinsHaveProviderOrDeferred(t *testing.T) {
	deferred := map[string]bool{} // все out-пины должны иметь провайдера
	for id := range dangerousPins {
		deferred[id] = true
	}
	for _, d := range pinsBus.Registry().List() {
		if d.Kind != pins.KindOut {
			continue
		}
		if len(pinsBus.ProviderIDs(d.ID)) > 0 {
			continue
		}
		if deferred[d.ID] {
			continue
		}
		t.Errorf("%s: out-пин без провайдера и не помечен отложенным", d.ID)
	}
}
