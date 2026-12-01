package main

// egress_reconcile.go — reconciler egress-политики:
// конвергенция «конфиг (уровни сессий) + реальность (IP контейнеров)» →
// сгенерированный squid.conf живого прокси. Триггеры: старт listener'а,
// spawn контейнерной сессии (расширение fail-closed гейта: уровень сессии
// обязан примениться), set_level (P4) и ticker ≤60с (IP контейнера может
// смениться при recreate — P0-проба 3).
//
// Fail-closed свойства:
// - контейнер не из конфига (orphan) — правила не получает → deny all;
// - неизвестный src-IP — нет ACL → deny all (implicit deny);
// - ошибка render/apply — активный конфиг не тронут (ApplySquidPolicy),
// состояние с ошибкой видно в state-пине.
//
// Последнее применённое состояние хранится в памяти listener'а и
// публикуется пином in.egress.state (ModeState: подписчик при подключении
// получает снапшот).

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// egressStatePin — state-пин применённой egress-политики.
const egressStatePin = "in.egress.state"

// egressReconcileEvery — период ticker-конвергенции (≤60с по дизайну;
// var — тесты укорачивают).
var egressReconcileEvery = 45 * time.Second

// Seams для тестов (без реального docker).
var (
	egressSessionIPsFn = container.SessionIPs
	egressApplyFn      = container.ApplySquidPolicy
)

// egressAppliedState — снимок последнего применения политики.
type egressAppliedState struct {
	Applied bool              // политика с Hash успешно применена к прокси
	Hash    string            // hash применённого конфига (SquidPolicyHash)
	Levels  map[string]string // session → эффективный уровень
	IPs     map[string]string // session → IP в сети агентов
	Err     string            // последняя ошибка reconcile
	At      time.Time
}

var (
	egressStateMu sync.Mutex
	egressState   egressAppliedState
)

// setEgressState — обновить снимок (копии map — без разделяемых ссылок).
func setEgressState(st egressAppliedState) {
	egressStateMu.Lock()
	defer egressStateMu.Unlock()
	egressState = st
}

// currentEgressState — копия снимка для читателей (state-пин, deny-обогащение).
func currentEgressState() egressAppliedState {
	egressStateMu.Lock()
	defer egressStateMu.Unlock()
	return egressState
}

// reconcileEgressPolicy — одна конвергенция: прочитать IP контейнеров,
// собрать правила из конфига, отрендерить, применить (пропуская no-op по
// hash). Возвращает снимок состояния (и при ошибке — он же с Err).
func reconcileEgressPolicy(cfg *Config) (egressAppliedState, error) {
	st := egressAppliedState{
		Levels: map[string]string{},
		IPs:    map[string]string{},
		At:     time.Now(),
	}
	if cfg == nil || cfg.ContainerEgressMode() != "proxy" {
		return st, nil
	}
	spec := egressSpecFor(cfg).WithDefaults()
	ips, err := egressSessionIPsFn(spec.Network)
	if err != nil {
		st.Err = err.Error()
		setEgressState(st)
		emitEgressStatePin(st)
		return st, fmt.Errorf("egress reconcile: список IP: %w", err)
	}
	// Итерация по КОНФИГУ (не по label'ам): label контейнера — SafeName
	// сессии, ключи конфига — канонические имена. Контейнер без сессии в
	// конфиге правила не получает (implicit deny — fail-closed).
	var rules []container.EgressRule
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		ip, ok := ips[container.SafeName(name)]
		if !ok {
			continue // контейнер не запущен — src-ACL не из чего строить
		}
		level := cfg.SessionEgressLevel(name)
		st.Levels[name] = level
		st.IPs[name] = ip
		rules = append(rules, container.EgressRule{
			Session: name, Level: level, IP: ip, Allow: info.EgressAllow,
		})
	}
	conf, err := container.RenderSquidPolicy(container.SquidPolicy{
		Port:        spec.Port,
		GatewayPort: container.DefaultGatewayPort,
		AllowExtra:  cfg.Container.EgressAllow,
		Rules:       rules,
	})
	if err != nil {
		st.Err = err.Error()
		setEgressState(st)
		emitEgressStatePin(st)
		return st, fmt.Errorf("egress reconcile: render: %w", err)
	}
	st.Hash = container.SquidPolicyHash(conf)
	// no-op: тот же hash уже применён — docker exec parse/reconfigure не
	// нужен (ticker не должен дёргать squid без изменений).
	if prev := currentEgressState(); prev.Applied && prev.Hash == st.Hash {
		st.Applied = true
		setEgressState(st)
		return st, nil
	}
	if err := egressApplyFn(spec, conf); err != nil {
		st.Err = err.Error()
		setEgressState(st)
		emitEgressStatePin(st)
		return st, fmt.Errorf("egress reconcile: apply: %w", err)
	}
	st.Applied = true
	setEgressState(st)
	emitEgressStatePin(st)
	return st, nil
}

// applyEgressForSpawn — spawn-гейт: после старта контейнера
// уровень сессии обязан примениться к прокси (иначе агент сидит без сети
// или — хуже — политика не та). Расширение fail-closed гейта:
// прокси здоров И политика применена. Режим off — no-op.
func applyEgressForSpawn(cfg *Config, name string) error {
	if cfg == nil || cfg.ContainerEgressMode() != "proxy" {
		return nil
	}
	st, err := reconcileEgressPolicy(cfg)
	if err != nil {
		return fmt.Errorf("container: egress-политика не применена: %w", err)
	}
	if _, ok := st.IPs[name]; !ok {
		return fmt.Errorf("container: egress-уровень сессии %q не применён "+
			"(контейнер без IP в сети агентов) — spawn отказан", name)
	}
	return nil
}

// emitEgressStatePin — state-пин применённой политики (best-effort).
func emitEgressStatePin(st egressAppliedState) {
	payload := map[string]any{
		"applied":     st.Applied,
		"config_hash": st.Hash,
		"levels":      st.Levels,
		"ips":         st.IPs,
		"at":          st.At.Format(time.RFC3339),
	}
	if st.Err != "" {
		payload["error"] = pinText(st.Err, 200)
	}
	emitPin(pins.Event{
		Pin:     egressStatePin,
		Source:  "egress-reconcile",
		Payload: payload,
	})
}

// startEgressReconcile — воркер listener'а: начальная
// конвергенция + ticker. Только в режиме egress=proxy: при off политики
// нет вовсе. Ошибки — в лог и state-пин (воркер живёт дальше: transient
// docker-ошибка не должна останавливать конвергенцию).
func startEgressReconcile(cfg *Config) {
	if cfg == nil || cfg.ContainerEgressMode() != "proxy" {
		return
	}
	if _, err := reconcileEgressPolicy(cfg); err != nil {
		log.Printf("[godpack] WARNING: egress reconcile (start): %v", err)
	}
	go func() {
		ticker := time.NewTicker(egressReconcileEvery)
		defer ticker.Stop()
		for range ticker.C {
			if _, err := reconcileEgressPolicy(currentConfig()); err != nil {
				log.Printf("[godpack] WARNING: egress reconcile (tick): %v", err)
			}
		}
	}()
}
