package container

// egress.go — egress-прокси для контейнерных сессий:
// внутренняя сеть агентов (без прямого egress'а) + squid-прокси как
// единственная точка выхода. EnsureEgress — fail-closed гейт спавна:
// прокси нездоров → агенты не стартуют (иначе они оказались бы без сети).
//
// Все вызовы docker идут через seam dockerCmd (docker.go) — тесты не
// трогают реальный docker.

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// AgentsNetwork — внутренняя docker-сеть агентов (--internal):
	// прямого egress/LAN/host-loopback из неё нет, наружу — только
	// через прокси (DNS-имена резолвит squid, P0).
	AgentsNetwork = "godpack-agents"
	// EgressContainerName — имя контейнера squid-прокси.
	EgressContainerName = "godpack-egress"
	// DefaultEgressPort — порт squid внутри сети агентов.
	DefaultEgressPort = 3128
	// egressLabel — label контейнера прокси (идентификация/очистка).
	egressLabel = "godpack.egress"
	// egressSpecLabel — fingerprint спеки (image|network|port|logdir):
	// при смене спеки контейнер пересоздаётся (docker run-args immutable).
	egressSpecLabel = "godpack.egress.spec"
)

// egressHealthAttempts — сколько раз пробуем health после (пере)запуска
// (squid поднимается ~1с); var — тесты укорачивают.
var egressHealthAttempts = 10

// EgressSpec — параметры контейнера egress-прокси.
type EgressSpec struct {
	Name    string // имя контейнера; пусто = EgressContainerName
	Image   string // тег образа; пусто = DefaultEgressImage
	Network string // внутренняя сеть агентов; пусто = AgentsNetwork
	Port    int    // порт squid; 0 = DefaultEgressPort
	// LogDir — host-каталог для /var/log/squid (access.log на хосте,
	//); пусто = лог остаётся внутри контейнера.
	LogDir string
	// ConfDir — host-каталог сгенерированной политики:
	// монтируется ro в EgressConfMount, squid.conf образа делает include
	// policy.conf из него. Пусто = политика не управляется (режим до
	//: конфиг зашит в образ).
	ConfDir string
}

// WithDefaults — спека с подставленными дефолтами (имя, образ, сеть, порт).
func (e EgressSpec) WithDefaults() EgressSpec {
	if e.Name == "" {
		e.Name = EgressContainerName
	}
	if e.Image == "" {
		e.Image = DefaultEgressImage
	}
	if e.Network == "" {
		e.Network = AgentsNetwork
	}
	if e.Port <= 0 {
		e.Port = DefaultEgressPort
	}
	return e
}

// ProxyURL — адрес прокси для proxy-env контейнеров агентов. Имя
// контейнера резолвится внутренним DNS docker в сети агентов.
func (e EgressSpec) ProxyURL() string {
	e = e.WithDefaults()
	return "http://" + e.Name + ":" + strconv.Itoa(e.Port)
}

// Fingerprint — стабильный хэш спеки для label: смена любого поля =
// пересоздание контейнера (docker run-args immutable).
func (e EgressSpec) Fingerprint() string {
	e = e.WithDefaults()
	sum := sha1.Sum([]byte(strings.Join([]string{
		e.Image, e.Network, strconv.Itoa(e.Port), e.LogDir, e.ConfDir,
	}, "|")))
	return hex.EncodeToString(sum[:8])
}

// runArgs — argv для `docker run -d` (без "run -d"). Подключение к
// дефолтному bridge (сам egress) — отдельным `docker network connect`
// после старта: docker run принимает только одну --network.
func (e EgressSpec) runArgs() []string {
	e = e.WithDefaults()
	args := []string{
		"--name", e.Name,
		"--label", egressLabel + "=1",
		"--label", egressSpecLabel + "=" + e.Fingerprint(),
		"--restart=unless-stopped",
		"--network", e.Network,
	}
	if e.LogDir != "" {
		args = append(args, "-v", mount(e.LogDir, "/var/log/squid"))
	}
	//: каталог сгенерированной политики — ro (агенты в сети
	// прокси не должны править политику; пишет только listener на хосте).
	if e.ConfDir != "" {
		args = append(args, "-v", mountRO(e.ConfDir, EgressConfMount))
	}
	return append(args, e.Image)
}

// EnsureNetwork — внутренняя сеть агентов существует (идемпотентно).
// Существующая НЕ-internal сеть — ошибка: такая сеть дала бы прямой
// egress мимо прокси (fail-closed, пересоздать руками).
func EnsureNetwork(name string) error {
	out, err := dockerCmd("network", "inspect", "-f", "{{.Internal}}", name)
	if err == nil {
		if strings.TrimSpace(string(out)) != "true" {
			return fmt.Errorf("container: сеть %s существует, но НЕ internal — прямой egress мимо прокси; пересоздайте: docker network rm %s", name, name)
		}
		return nil
	}
	// «Сеть не найдена» у docker — два сообщения: "No such network" (часть
	// версий) и "network <name> not found" (Docker Desktop, поймано live в
	// приёмке). Прочие ошибки — наверх, это не «отсутствует».
	low := strings.ToLower(string(out))
	if !strings.Contains(string(out), "No such") && !strings.Contains(low, "not found") {
		return fmt.Errorf("container: network inspect %s: %w (%s)", name, err, strings.TrimSpace(string(out)))
	}
	if out, err := dockerCmd("network", "create", "--internal", name); err != nil {
		return fmt.Errorf("container: network create %s: %w (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// EnsureEgress — прокси запущен и здоров (fail-closed гейт спавна,
// ). Идемпотентен: существующий контейнер с той же спекой
// стартуется, со сменившейся — пересоздаётся.
func EnsureEgress(spec EgressSpec) error {
	spec = spec.WithDefaults()
	if err := EnsureNetwork(spec.Network); err != nil {
		return err
	}
	// LogDir обязан существовать до docker run: иначе docker создаст его
	// сам (root-owned — watcher/doctor на хосте не прочитают, P5).
	if spec.LogDir != "" {
		if err := os.MkdirAll(spec.LogDir, 0o700); err != nil {
			return fmt.Errorf("container: mkdir egress logdir %s: %w", spec.LogDir, err)
		}
	}
	//: файл политики обязан существовать до docker run —
	// squid.conf образа делает include policy.conf, без файла прокси не
	// стартует. Bootstrap fail-closed (gateway + deny all), реальные
	// уровни применит reconciler (P3).
	if err := spec.EnsurePolicyFile(SquidPolicy{Port: spec.Port, GatewayPort: DefaultGatewayPort}); err != nil {
		return err
	}
	// Существование проверяем через ps (не через текст ошибки inspect:
	// docker версии/демоны отвечают по-разному — "No such object",
	// "not found", template parsing error на -f; две live-находки
	// приёмки). ps на отсутствующее имя — пусто без ошибки.
	psOut, err := dockerCmd("ps", "-a", "--filter", "name=^"+spec.Name+"$", "--format", "{{.Names}}")
	if err != nil {
		return fmt.Errorf("container: ps для %s: %w (%s)", spec.Name, err, strings.TrimSpace(string(psOut)))
	}
	if strings.TrimSpace(string(psOut)) == "" {
		if err := runEgress(spec); err != nil {
			return err
		}
	} else {
		out, err := dockerCmd("inspect", "-f",
			`{{.State.Running}} {{index .Config.Labels "`+egressSpecLabel+`"}}`, spec.Name)
		if err != nil {
			return fmt.Errorf("container: inspect %s: %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
		}
		fields := strings.Fields(strings.TrimSpace(string(out)))
		running := len(fields) > 0 && fields[0] == "true"
		fp := ""
		if len(fields) > 1 {
			fp = fields[1]
		}
		switch {
		case fp != spec.Fingerprint():
			// Спека сменилась (image/port/logdir) или контейнер создан
			// вне EnsureEgress (нет fingerprint-label) — run-args и
			// mount'ы immutable, конвергируем пересозданием.
			if out, err := dockerCmd("rm", "-f", spec.Name); err != nil {
				return fmt.Errorf("container: rm %s (spec changed): %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
			}
			if err := runEgress(spec); err != nil {
				return err
			}
		case !running:
			if out, err := dockerCmd("start", spec.Name); err != nil {
				return fmt.Errorf("container: start %s: %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
			}
		}
	}
	if err := connectEgressBridge(spec.Name); err != nil {
		return err
	}
	return waitEgressHealthy(spec.Name)
}

// runEgress — docker run прокси на внутренней сети.
func runEgress(spec EgressSpec) error {
	if out, err := dockerCmd(append([]string{"run", "-d"}, spec.runArgs()...)...); err != nil {
		return fmt.Errorf("container: run %s: %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// connectEgressBridge — прокси нужен и дефолтный bridge (через него сам
// egress в интернет и к host.docker.internal). Идемпотентно: «already
// exists» — не ошибка.
func connectEgressBridge(name string) error {
	out, err := dockerCmd("network", "connect", "bridge", name)
	if err != nil && !strings.Contains(string(out), "already exists") {
		return fmt.Errorf("container: network connect bridge %s: %w (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// waitEgressHealthy — squid жив (signal 0 по pid-файлу, `squid -k check`).
// Ретрай: после run/start мастер-процесс поднимается ~1с.
func waitEgressHealthy(name string) error {
	var last error
	for i := 0; i < egressHealthAttempts; i++ {
		out, err := dockerCmd("exec", name, "squid", "-k", "check")
		if err == nil {
			return nil
		}
		last = fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(out)))
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("container: egress-прокси %s нездоров: %v", name, last)
}

// SessionIPs — IP запущенных контейнеров сессий в сети агентов
// (reconciler): значение label godpack.session (SafeName
// сессии) → IP в указанной сети. Контейнер без IP в этой сети
// пропускается (он вне контура proxy-режима).
func SessionIPs(network string) (map[string]string, error) {
	sessions, err := ListSessions()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(sessions))
	for _, s := range sessions {
		ip, err := containerNetworkIP(ContainerName(s), network)
		if err != nil {
			return nil, err
		}
		if ip != "" {
			out[s] = ip
		}
	}
	return out, nil
}

// containerNetworkIP — IP контейнера в конкретной сети ("" — не подключён).
func containerNetworkIP(fullName, network string) (string, error) {
	out, err := dockerCmd("inspect", "-f",
		fmt.Sprintf("{{with index .NetworkSettings.Networks %q}}{{.IPAddress}}{{end}}", network), fullName)
	if err != nil {
		return "", fmt.Errorf("container: inspect ip %s: %w (%s)", fullName, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// EgressStatus — read-only снимок состояния прокси для doctor.
type EgressStatus struct {
	NetworkOK bool   // сеть есть и internal
	Running   bool   // контейнер запущен
	Healthy   bool   // squid -k check
	Detail    string // пояснение при проблеме
}

// EgressStatusOf — статус прокси без побочных эффектов (doctor).
func EgressStatusOf(spec EgressSpec) EgressStatus {
	spec = spec.WithDefaults()
	st := EgressStatus{}
	out, err := dockerCmd("network", "inspect", "-f", "{{.Internal}}", spec.Network)
	st.NetworkOK = err == nil && strings.TrimSpace(string(out)) == "true"
	if !st.NetworkOK {
		st.Detail = "сеть " + spec.Network + " отсутствует или не internal"
		return st
	}
	psOut, err := dockerCmd("ps", "-a", "--filter", "name=^"+spec.Name+"$", "--format", "{{.Names}}")
	if err != nil || strings.TrimSpace(string(psOut)) == "" {
		st.Detail = "контейнер " + spec.Name + " отсутствует"
		return st
	}
	out, err = dockerCmd("inspect", "-f", "{{.State.Running}}", spec.Name)
	if err != nil {
		st.Detail = "контейнер " + spec.Name + " не читается"
		return st
	}
	st.Running = strings.TrimSpace(string(out)) == "true"
	if !st.Running {
		st.Detail = "контейнер " + spec.Name + " остановлен"
		return st
	}
	if _, err := dockerCmd("exec", spec.Name, "squid", "-k", "check"); err != nil {
		st.Detail = "squid в " + spec.Name + " не отвечает"
		return st
	}
	st.Healthy = true
	return st
}
