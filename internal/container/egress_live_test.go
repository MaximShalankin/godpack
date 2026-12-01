package container

// egress_live_test.go — live-приёмка egress-уровней на scratch-ресурсах
//. Запуск ТОЛЬКО явно:
//
//	GODPACK_EGRESS_LIVE=1 go test ./internal/container -run Live -v
//
// Создаёт свои ресурсы с суффиксом (сеть, прокси-контейнер, агенты,
// образ) и убирает за собой; прод (godpack-egress, godpack-agents, живые
// сессии) не трогается. Суффикс — GODPACK_EGRESS_LIVE_SUFFIX (дефолт
// "-livetest"), чтобы параллельные прогоны не пересекались.
//
// Требует: docker, собранный scratch-образ прокси (тест собирает сам из
// images/egress), интернет (github.com/example.com), ~2 минуты.

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func liveSuffix(t *testing.T) string {
	t.Helper()
	if os.Getenv("GODPACK_EGRESS_LIVE") == "" {
		t.Skip("live-приёмка: GODPACK_EGRESS_LIVE=1")
	}
	if s := os.Getenv("GODPACK_EGRESS_LIVE_SUFFIX"); s != "" {
		return s
	}
	return "-livetest"
}

// liveEnv — scratch-окружение прогона.
type liveEnv struct {
	t       *testing.T
	suffix  string
	network string
	spec    EgressSpec
	gwPort  int // порт scratch-gateway на хосте
	gwSrv   *http.Server
}

func newLiveEnv(t *testing.T) *liveEnv {
	t.Helper()
	suffix := liveSuffix(t)
	tmp := t.TempDir()
	env := &liveEnv{
		t:       t,
		suffix:  suffix,
		network: "godpack-agents" + suffix,
		gwPort:  4999,
		spec: EgressSpec{
			Name:    "godpack-egress" + suffix,
			Image:   "godpack-egress" + suffix + ":latest",
			Network: "godpack-agents" + suffix,
			Port:    DefaultEgressPort,
			LogDir:  filepath.Join(tmp, "logs"),
			ConfDir: filepath.Join(tmp, "conf"),
		},
	}
	// Scratch-gateway на host loopback: эмуляция LiteLLM :4000 для
	// none-проверки и drip-эндпойнт для теста «живой CONNECT не рвётся».
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("/drip", func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		w.WriteHeader(200)
		for i := 0; i < 8; i++ {
			fmt.Fprintf(w, "chunk-%d\n", i)
			if fl != nil {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	})
	env.gwSrv = &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", env.gwPort), Handler: mux}
	go func() { _ = env.gwSrv.ListenAndServe() }()
	t.Cleanup(func() { _ = env.gwSrv.Close() })

	// Образ прокси с include-stub squid.conf (images/egress).
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	imgDir := filepath.Join(strings.TrimSpace(string(root)), "images", "egress")
	if out, err := exec.Command("docker", "build", "-q", "-t", env.spec.Image, imgDir).CombinedOutput(); err != nil {
		t.Fatalf("docker build egress: %v (%s)", err, out)
	}
	t.Cleanup(func() {
		_, _ = dockerCmd("rm", "-f", env.spec.Name)
		_, _ = dockerCmd("network", "rm", env.network)
		_, _ = dockerCmd("rmi", "-f", env.spec.Image)
	})
	if err := EnsureEgress(env.spec); err != nil {
		t.Fatalf("EnsureEgress: %v", err)
	}
	return env
}

// agent — scratch-контейнер «сессии» с proxy-env в сети агентов.
// Имя/label — по конвенции прода: label godpack.session=<session>,
// контейнер godpack-<session> (SessionIPs резолвит IP именно так).
// Session-имя содержит суффикс прогона — пересечений с прод-сессиями нет.
func (e *liveEnv) agent(name string) string {
	e.t.Helper()
	session := "lvl" + e.suffix + "-" + name
	full := ContainerName(session)
	proxy := "http://" + e.spec.Name + ":3128"
	args := []string{"run", "-d", "--name", full, "--network", e.network,
		"--label", SessionLabel + "=" + session,
		"-e", "http_proxy=" + proxy, "-e", "https_proxy=" + proxy,
		"-e", "HTTP_PROXY=" + proxy, "-e", "HTTPS_PROXY=" + proxy,
		"-e", "no_proxy=localhost,127.0.0.1", "-e", "NO_PROXY=localhost,127.0.0.1",
		"godpack-agent:latest", "sleep", "infinity"}
	if out, err := dockerCmd(args...); err != nil {
		e.t.Fatalf("agent run %s: %v (%s)", full, err, out)
	}
	e.t.Cleanup(func() { _, _ = dockerCmd("rm", "-f", full) })
	return full
}

// curl — HTTP-код ответа через прокси из контейнера ("000" при сетевой
// ошибке). dockerCmd склеивает stderr с stdout: при CONNECT-deny squid
// отвечает 403, но curl кладёт её в stderr ("CONNECT tunnel failed,
// response 403"), а %{http_code} остаётся 000 — сначала ищем код в
// stderr, иначе берём последнее поле stdout.
func (e *liveEnv) curl(container, url string) string {
	e.t.Helper()
	out, _ := dockerCmd("exec", container, "curl", "-sS", "-o", "/dev/null",
		"-w", "\n%{http_code}", "--max-time", "15", url)
	s := string(out)
	if i := strings.Index(s, " response "); i >= 0 {
		if code := strings.TrimSpace(s[i+len(" response "):]); len(code) >= 3 {
			return code[:3]
		}
	}
	lines := strings.Fields(strings.TrimSpace(s))
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

// curlBody — тело ответа (drip-тест).
func (e *liveEnv) curlBody(container, url string) (string, error) {
	out, err := dockerCmd("exec", container, "curl", "-sS", "--max-time", "20", url)
	return strings.TrimSpace(string(out)), err
}

// agentIP — IP агента в сети агентов.
func (e *liveEnv) agentIP(full string) string {
	e.t.Helper()
	ip, err := containerNetworkIP(full, e.network)
	if err != nil {
		e.t.Fatalf("agent ip: %v", err)
	}
	return ip
}

// apply — render + ApplySquidPolicy для заданных правил.
func (e *liveEnv) apply(rules []EgressRule) string {
	e.t.Helper()
	conf, err := RenderSquidPolicy(SquidPolicy{
		Port:        e.spec.Port,
		GatewayPort: e.gwPort,
		Rules:       rules,
	})
	if err != nil {
		e.t.Fatalf("render: %v", err)
	}
	if err := ApplySquidPolicy(e.spec, conf); err != nil {
		e.t.Fatalf("apply: %v", err)
	}
	return conf
}

// TestLiveEgressLevelMatrix — per-level матрица: none/locked/open ×
// позитив/негатив + implicit deny неизвестного контейнера.
func TestLiveEgressLevelMatrix(t *testing.T) {
	env := newLiveEnv(t)
	agtNone := env.agent("none")
	agtLocked := env.agent("locked")
	agtOpen := env.agent("open")
	agtGhost := env.agent("ghost") // без правила — implicit deny

	env.apply([]EgressRule{
		{Session: "none", Level: EgressLevelNone, IP: env.agentIP(agtNone)},
		{Session: "locked", Level: EgressLevelLocked, IP: env.agentIP(agtLocked)},
		{Session: "open", Level: EgressLevelOpen, IP: env.agentIP(agtOpen)},
	})

	cases := []struct {
		name, agent, url, want string
	}{
		// none: только gateway; внешний мир deny.
		{"none gateway ok", agtNone, fmt.Sprintf("http://host.docker.internal:%d/ok", env.gwPort), "200"},
		{"none github deny", agtNone, "https://github.com", "403"},
		{"none example deny", agtNone, "https://example.com", "403"},
		// locked: allowlist ok, остальное deny.
		{"locked github ok", agtLocked, "https://github.com", "200"},
		{"locked npm ok", agtLocked, "https://registry.npmjs.org", "200"},
		{"locked example deny", agtLocked, "https://example.com", "403"},
		// open: всё через прокси.
		{"open example ok", agtOpen, "https://example.com", "200"},
		{"open github ok", agtOpen, "https://github.com", "200"},
		// неизвестный src-IP — implicit deny (даже github).
		{"ghost deny", agtGhost, "https://github.com", "403"},
		{"ghost gateway deny-note", agtGhost, "https://example.com", "403"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := env.curl(c.agent, c.url); got != c.want {
				t.Errorf("curl %s = %s, want %s", c.url, got, c.want)
			}
		})
	}
	// access.log виден на хосте (LogDir mount).
	if _, err := os.Stat(filepath.Join(env.spec.LogDir, "access.log")); err != nil {
		t.Errorf("access.log на хосте: %v", err)
	}
}

// TestLiveEgressRuntimeSwitch — runtime-смена уровня без пересоздания
// контейнера и без обрыва живого CONNECT (drip через reconfigure).
func TestLiveEgressRuntimeSwitch(t *testing.T) {
	env := newLiveEnv(t)
	agt := env.agent("web")
	ip := env.agentIP(agt)

	env.apply([]EgressRule{{Session: "web", Level: EgressLevelOpen, IP: ip}})
	if got := env.curl(agt, "https://example.com"); got != "200" {
		t.Fatalf("open: example.com = %s, want 200", got)
	}

	// Живой CONNECT (drip ~4с) переживает reconfigure (P0-проба 1).
	type dripRes struct {
		body string
		err  error
	}
	done := make(chan dripRes, 1)
	go func() {
		body, err := env.curlBody(agt, fmt.Sprintf("http://host.docker.internal:%d/drip", env.gwPort))
		done <- dripRes{body, err}
	}()
	time.Sleep(time.Second) // трансфер идёт
	// open → locked посреди трансфера.
	env.apply([]EgressRule{{Session: "web", Level: EgressLevelLocked, IP: ip}})
	res := <-done
	if res.err != nil || !strings.Contains(res.body, "chunk-7") {
		t.Fatalf("drip не пережил reconfigure: body=%q err=%v", res.body, res.err)
	}

	// После locked: example deny, github ok — тот же контейнер, тот же IP.
	if got := env.curl(agt, "https://example.com"); got != "403" {
		t.Fatalf("locked: example.com = %s, want 403", got)
	}
	if got := env.curl(agt, "https://github.com"); got != "200" {
		t.Fatalf("locked: github.com = %s, want 200", got)
	}
	// И обратно locked → open.
	env.apply([]EgressRule{{Session: "web", Level: EgressLevelOpen, IP: ip}})
	if got := env.curl(agt, "https://example.com"); got != "200" {
		t.Fatalf("open again: example.com = %s, want 200", got)
	}
}

// TestLiveEgressIPChange — recreate контейнера (новый IP) → reconcile
// (SessionIPs + render + apply) восстанавливает уровень.
func TestLiveEgressIPChange(t *testing.T) {
	env := newLiveEnv(t)
	agt := env.agent("web")
	oldIP := env.agentIP(agt)

	env.apply([]EgressRule{{Session: "web", Level: EgressLevelLocked, IP: oldIP}})
	if got := env.curl(agt, "https://github.com"); got != "200" {
		t.Fatalf("locked до recreate: github = %s, want 200", got)
	}

	// rm/run — IP может смениться (P0-проба 3); reconcile обязан собрать
	// политику по НОВОМУ IP через SessionIPs (как делает ticker).
	if _, err := dockerCmd("rm", "-f", agt); err != nil {
		t.Fatal(err)
	}
	agt = env.agent("web")
	newIP := env.agentIP(agt)
	t.Logf("IP: %s → %s", oldIP, newIP)

	ips, err := SessionIPs(env.network)
	if err != nil {
		t.Fatal(err)
	}
	key := "lvl" + env.suffix + "-web"
	if ips[key] != newIP {
		t.Fatalf("SessionIPs: %s=%q, want %q (все: %v)", key, ips[key], newIP, ips)
	}
	conf := env.apply([]EgressRule{{Session: key, Level: EgressLevelLocked, IP: ips[key]}})
	if !strings.Contains(conf, newIP+"/32") {
		t.Fatalf("новый IP не в конфиге:\n%s", conf)
	}
	if got := env.curl(agt, "https://github.com"); got != "200" {
		t.Fatalf("locked после recreate: github = %s, want 200", got)
	}
	if got := env.curl(agt, "https://example.com"); got != "403" {
		t.Fatalf("locked после recreate: example = %s, want 403", got)
	}
}

// TestLiveEgressLastGood — битый конфиг не роняет действующую политику:
// parse-ошибка оставляет активный конфиг и прокси живым.
func TestLiveEgressLastGood(t *testing.T) {
	env := newLiveEnv(t)
	agt := env.agent("web")
	env.apply([]EgressRule{{Session: "web", Level: EgressLevelOpen, IP: env.agentIP(agt)}})
	if got := env.curl(agt, "https://example.com"); got != "200" {
		t.Fatalf("open: %s, want 200", got)
	}
	// Невалидная директива → parse-ошибка → активный конфиг не тронут.
	if err := ApplySquidPolicy(env.spec, "definitely_not_a_squid_directive on\n"); err == nil {
		t.Fatal("parse битого конфига должен отказать")
	}
	if got := env.curl(agt, "https://example.com"); got != "200" {
		t.Fatalf("политика после parse-ошибки: %s, want 200 (last-good)", got)
	}
}
