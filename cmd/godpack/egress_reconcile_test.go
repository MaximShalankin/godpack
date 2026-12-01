package main

// egress_reconcile_test.go — reconciler egress-политики:
// сборка правил из конфига+IP, no-op по hash, orphan-контейнеры,
// spawn-гейт, состояние с ошибкой. Docker и apply — швы.

import (
	"errors"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/container"
)

// reconcileFixture — конфиг с тремя container-сессиями разных уровней +
// host-сессией; швы IPs/apply подменяются в каждом тесте.
func reconcileFixture(t *testing.T) *Config {
	t.Helper()
	isolateHome(t)
	cfg := &Config{Sessions: map[string]*SessionInfo{}}
	cfg.Container.Egress = "proxy"
	cfg.Sessions["web"] = &SessionInfo{Path: "/web", Container: newContainerRef()}
	cfg.Sessions["bot"] = &SessionInfo{Path: "/bot", Container: newContainerRef(), EgressLevel: "locked"}
	cfg.Sessions["quiet"] = &SessionInfo{Path: "/q", Container: newContainerRef(), EgressLevel: "none"}
	cfg.Sessions["host"] = &SessionInfo{Path: "/h"}
	return cfg
}

// withReconcileSeams — подмена швов reconcile; возвращает журнал apply-вызовов.
func withReconcileSeams(t *testing.T, ips map[string]string, ipsErr error, applyErr error) *[]string {
	t.Helper()
	oldIPs, oldApply := egressSessionIPsFn, egressApplyFn
	var applies []string
	egressSessionIPsFn = func(string) (map[string]string, error) { return ips, ipsErr }
	egressApplyFn = func(spec container.EgressSpec, conf string) error {
		applies = append(applies, conf)
		return applyErr
	}
	setEgressState(egressAppliedState{}) // чистое состояние на тест
	t.Cleanup(func() {
		egressSessionIPsFn, egressApplyFn = oldIPs, oldApply
		setEgressState(egressAppliedState{})
	})
	return &applies
}

func TestReconcileBuildsRules(t *testing.T) {
	cfg := reconcileFixture(t)
	applies := withReconcileSeams(t, map[string]string{
		"web":    "172.20.0.3",
		"bot":    "172.20.0.2",
		"quiet":  "172.20.0.5",
		"orphan": "172.20.0.9", // контейнер без сессии в конфиге — implicit deny
	}, nil, nil)
	st, err := reconcileEgressPolicy(cfg)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if !st.Applied || st.Hash == "" {
		t.Fatalf("state = %+v", st)
	}
	// Уровни/IP по сессиям с запущенными контейнерами; quiet (none) тоже
	// отражена в state (её deny — implicit), orphan — нет.
	if st.Levels["web"] != "open" || st.Levels["bot"] != "locked" || st.Levels["quiet"] != "none" {
		t.Fatalf("levels = %v", st.Levels)
	}
	if _, ok := st.Levels["orphan"]; ok {
		t.Fatal("orphan не должен попадать в state")
	}
	if len(*applies) != 1 {
		t.Fatalf("apply calls = %d", len(*applies))
	}
	conf := (*applies)[0]
	// none-сессия правила не получает (implicit deny); orphan — тоже.
	for _, want := range []string{"acl sess_web src 172.20.0.3/32", "http_access allow sess_web",
		"acl sess_bot src 172.20.0.2/32", "http_access allow sess_bot locked_domains safe_webports"} {
		if !strings.Contains(conf, want) {
			t.Errorf("conf: нет %q:\n%s", want, conf)
		}
	}
	if strings.Contains(conf, "quiet") || strings.Contains(conf, "orphan") {
		t.Errorf("none/orphan не должны попадать в конфиг:\n%s", conf)
	}
}

func TestReconcileNoOpByHash(t *testing.T) {
	cfg := reconcileFixture(t)
	ips := map[string]string{"web": "172.20.0.3"}
	applies := withReconcileSeams(t, ips, nil, nil)
	if _, err := reconcileEgressPolicy(cfg); err != nil {
		t.Fatal(err)
	}
	st, err := reconcileEgressPolicy(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(*applies) != 1 {
		t.Fatalf("повторный reconcile с тем же hash не должен дёргать squid: %d apply", len(*applies))
	}
	if !st.Applied {
		t.Fatal("no-op reconcile остаётся applied")
	}
	// Смена IP (recreate контейнера) → hash меняется → apply.
	ips["web"] = "172.20.0.44"
	if _, err := reconcileEgressPolicy(cfg); err != nil {
		t.Fatal(err)
	}
	if len(*applies) != 2 {
		t.Fatalf("смена IP должна применить новую политику: %d apply", len(*applies))
	}
	if !strings.Contains((*applies)[1], "172.20.0.44/32") {
		t.Fatalf("новый IP не в конфиге:\n%s", (*applies)[1])
	}
}

func TestReconcileErrors(t *testing.T) {
	cfg := reconcileFixture(t)
	// Ошибка docker при снятии IP.
	withReconcileSeams(t, nil, errors.New("docker down"), nil)
	st, err := reconcileEgressPolicy(cfg)
	if err == nil || st.Applied || !strings.Contains(st.Err, "docker down") {
		t.Fatalf("state=%+v err=%v", st, err)
	}
	// Ошибка apply — состояние с ошибкой, applied=false.
	withReconcileSeams(t, map[string]string{"web": "172.20.0.3"}, nil, errors.New("parse failed"))
	st, err = reconcileEgressPolicy(cfg)
	if err == nil || st.Applied || !strings.Contains(st.Err, "parse failed") {
		t.Fatalf("state=%+v err=%v", st, err)
	}
}

func TestReconcileOffModeNoop(t *testing.T) {
	cfg := reconcileFixture(t)
	cfg.Container.Egress = ""
	applies := withReconcileSeams(t, map[string]string{"web": "1.1.1.1"}, nil, nil)
	st, err := reconcileEgressPolicy(cfg)
	if err != nil || st.Applied || len(*applies) != 0 {
		t.Fatalf("off-режим — no-op: state=%+v applies=%d err=%v", st, len(*applies), err)
	}
	if _, err := reconcileEgressPolicy(nil); err != nil {
		t.Fatal(err)
	}
}

func TestApplyEgressForSpawn(t *testing.T) {
	cfg := reconcileFixture(t)
	withReconcileSeams(t, map[string]string{"web": "172.20.0.3"}, nil, nil)
	// Сессия с IP — гейт пройден.
	if err := applyEgressForSpawn(cfg, "web"); err != nil {
		t.Fatalf("spawn gate: %v", err)
	}
	// Контейнер без IP (не в сети агентов) — отказ.
	err := applyEgressForSpawn(cfg, "bot")
	if err == nil || !strings.Contains(err.Error(), "bot") {
		t.Fatalf("spawn gate без IP должен отказать: %v", err)
	}
	// Режим off — no-op.
	cfg.Container.Egress = ""
	if err := applyEgressForSpawn(cfg, "bot"); err != nil {
		t.Fatalf("off: %v", err)
	}
}

func TestApplyEgressForSpawnApplyError(t *testing.T) {
	cfg := reconcileFixture(t)
	withReconcileSeams(t, map[string]string{"web": "172.20.0.3"}, nil, errors.New("squid dead"))
	err := applyEgressForSpawn(cfg, "web")
	if err == nil || !strings.Contains(err.Error(), "squid dead") {
		t.Fatalf("spawn gate при ошибке apply: %v", err)
	}
}
