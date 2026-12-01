package main

// pins_egress_test.go — pins-контур egress-уровней:
// провайдер set_level (validate → saveConfig → reconcile → policy_changed),
// owner-only по модели (не-owner → отказ + аудит), смена уровня
// без пересоздания контейнера.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/pins"
)

const egressPinsConfig = `{
  "chat_id": 1,
  "container": {"egress": "proxy"},
  "sessions": {
    "bot":  {"path": "/bot", "container": true},
    "host": {"path": "/h"}
  }
}`

// egressPinsFixture — изолированный конфиг с container-сессией + моки
// reconcile-швов. Возвращает журнал применённых конфигов.
func egressPinsFixture(t *testing.T, raw string) *[]string {
	t.Helper()
	home := isolateHome(t)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	oldCfg := configStore.Snapshot()
	applies := withReconcileSeams(t, map[string]string{"bot": "172.20.0.2"}, nil, nil)
	t.Cleanup(func() { configStore.Replace(oldCfg) })
	return applies
}

func setLevelCall(payload map[string]any) pins.Call {
	return pins.Call{
		Pin:     "out.egress.set-level",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "test"},
		Payload: payload,
	}
}

func loadFixtureConfig(t *testing.T) *Config {
	t.Helper()
	cfg, err := loadConfigQuiet()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return cfg
}

func TestEgressSetLevelSessionHappyPath(t *testing.T) {
	applies := egressPinsFixture(t, egressPinsConfig)
	res, err := egressSetLevelProvider(context.Background(),
		setLevelCall(map[string]any{"session": "bot", "level": "locked"}))
	if err != nil || !res.OK {
		t.Fatalf("provider: res=%+v err=%v", res, err)
	}
	// Конфиг сохранён; контейнер НЕ пересоздаётся — только reconcile (apply).
	cfg := loadFixtureConfig(t)
	if got := cfg.SessionEgressLevel("bot"); got != "locked" {
		t.Fatalf("level = %q, want locked", got)
	}
	if len(*applies) != 1 || !strings.Contains((*applies)[0], "sess_bot locked_domains safe_webports") {
		t.Fatalf("apply должен применить locked-политику: %v", *applies)
	}
	// Detail несёт старый/новый уровень и факт применения.
	if res.Detail["old_level"] != "open" || res.Detail["new_level"] != "locked" ||
		res.Detail["applied"] != true || res.Detail["session"] != "bot" {
		t.Fatalf("detail = %v", res.Detail)
	}
}

func TestEgressSetLevelDefault(t *testing.T) {
	egressPinsFixture(t, egressPinsConfig)
	// Без session и с явным "default" — глобальный container.egress_level.
	for _, payload := range []map[string]any{
		{"level": "none"},
		{"session": "default", "level": "none"},
	} {
		res, err := egressSetLevelProvider(context.Background(), setLevelCall(payload))
		if err != nil || !res.OK {
			t.Fatalf("default: res=%+v err=%v", res, err)
		}
		cfg := loadFixtureConfig(t)
		if got := cfg.ContainerEgressLevel(); got != "none" {
			t.Fatalf("default level = %q, want none", got)
		}
	}
}

func TestEgressSetLevelValidation(t *testing.T) {
	egressPinsFixture(t, egressPinsConfig)
	cases := []struct {
		name    string
		payload map[string]any
		want    string
	}{
		{"no level", map[string]any{"session": "bot"}, "нужен level"},
		{"bad level", map[string]any{"session": "bot", "level": "off"}, "none|locked|open"},
		{"ttl not v1", map[string]any{"session": "bot", "level": "open", "ttl": "1h"}, "не в v1"},
		{"unknown session", map[string]any{"session": "ghost", "level": "open"}, "неизвестная сессия"},
		{"host session", map[string]any{"session": "host", "level": "open"}, "не контейнерная"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := egressSetLevelProvider(context.Background(), setLevelCall(c.payload))
			if err == nil || res.OK || !strings.Contains(res.Error+err.Error(), c.want) {
				t.Fatalf("res=%+v err=%v, want %q", res, err, c.want)
			}
		})
	}
	// Конфиг не испорчен неудачными вызовами.
	cfg := loadFixtureConfig(t)
	if got := cfg.SessionEgressLevel("bot"); got != "open" {
		t.Fatalf("level после отказов = %q, want open", got)
	}
}

func TestEgressSetLevelApplyError(t *testing.T) {
	egressPinsFixture(t, egressPinsConfig)
	oldApply := egressApplyFn
	egressApplyFn = func(spec container.EgressSpec, conf string) error {
		return errors.New("squid dead")
	}
	t.Cleanup(func() { egressApplyFn = oldApply })
	res, err := egressSetLevelProvider(context.Background(),
		setLevelCall(map[string]any{"session": "bot", "level": "locked"}))
	if err == nil || res.OK {
		t.Fatalf("ошибка apply должна пробрасываться: res=%+v err=%v", res, err)
	}
	// Уровень при этом СОХРАНЁН (ticker доконвергирует) — дизайн
	// validate → saveConfig → apply.
	cfg := loadFixtureConfig(t)
	if got := cfg.SessionEgressLevel("bot"); got != "locked" {
		t.Fatalf("level = %q, want locked (сохранён при ошибке apply)", got)
	}
	if res.Detail["applied"] != false {
		t.Fatalf("detail = %v", res.Detail)
	}
}

// Owner-only (модель): вызов через шину с не-owner субъектом →
// ErrForbidden до провайдера + запись в аудит. Шина локальная (temp
// audit), чтобы не шуметь в боевой pins.jsonl.
func TestEgressSetLevelOwnerOnly(t *testing.T) {
	home := egressPinsFixture2Home(t)
	reg := pins.NewRegistry()
	registerCorePins(reg)
	auditPath := filepath.Join(home, "pins.jsonl")
	audit, err := pins.NewAudit(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	bus := pins.NewBus(reg, permissionsAuthorizer{dangerous: dangerousPins}, audit)
	if err := bus.RegisterProvider("out.egress.set-level", "egress", egressSetLevelProvider); err != nil {
		t.Fatal(err)
	}

	// Внешний субъект со скоупом на все пины — всё равно отказ (dangerous
	// не выдан проекту по умолчанию).
	ext := pins.Principal{Kind: pins.PrincipalExternal, ID: "evil", Pins: []string{"*"}}
	res, err := bus.Call(context.Background(), pins.Call{
		Pin:     "out.egress.set-level",
		Caller:  ext,
		Payload: map[string]any{"session": "bot", "level": "none"},
	})
	if err == nil && res.OK {
		t.Fatalf("external не должен пройти: res=%+v err=%v", res, err)
	}
	// Аддон — тоже не owner.
	addon := pins.Principal{Kind: pins.PrincipalAddon, ID: "helper"}
	if res, err := bus.Call(context.Background(), pins.Call{
		Pin: "out.egress.set-level", Caller: addon,
		Payload: map[string]any{"session": "bot", "level": "none"},
	}); err == nil && res.OK {
		t.Fatalf("addon не должен пройти: res=%+v err=%v", res, err)
	}
	// Уровень не изменился.
	cfg := loadFixtureConfig(t)
	if got := cfg.SessionEgressLevel("bot"); got != "open" {
		t.Fatalf("после отказов level = %q, want open", got)
	}
	// Отказы — в аудите (попытки доступа к опасным пинам видны).
	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	denials := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if rec["pin"] == "out.egress.set-level" && rec["ok"] == false {
			denials++
		}
	}
	if denials != 2 {
		t.Fatalf("deny-записей в аудите = %d, want 2:\n%s", denials, data)
	}

	// Owner — полный доступ (смена применяется без пересоздания: только
	// reconcile-apply, никаких docker run/rm — провайдер их не вызывает
	// по построению).
	res, err = bus.Call(context.Background(), pins.Call{
		Pin:     "out.egress.set-level",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "owner"},
		Payload: map[string]any{"session": "bot", "level": "locked"},
	})
	if err != nil || !res.OK {
		t.Fatalf("owner: res=%+v err=%v", res, err)
	}
	cfg = loadFixtureConfig(t)
	if got := cfg.SessionEgressLevel("bot"); got != "locked" {
		t.Fatalf("owner смена: level = %q", got)
	}
}

// egressPinsFixture2Home — как egressPinsFixture, но возвращает home.
func egressPinsFixture2Home(t *testing.T) string {
	t.Helper()
	home := isolateHome(t)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(egressPinsConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	oldCfg := configStore.Snapshot()
	withReconcileSeams(t, map[string]string{"bot": "172.20.0.2"}, nil, nil)
	t.Cleanup(func() { configStore.Replace(oldCfg) })
	return home
}
