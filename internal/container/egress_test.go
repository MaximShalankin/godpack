package container

import (
	"errors"
	"strings"
	"testing"
)

func TestEgressSpecDefaults(t *testing.T) {
	e := EgressSpec{}.WithDefaults()
	if e.Name != EgressContainerName || e.Image != DefaultEgressImage ||
		e.Network != AgentsNetwork || e.Port != DefaultEgressPort {
		t.Fatalf("defaults = %+v", e)
	}
	custom := EgressSpec{Name: "n", Image: "i", Network: "net", Port: 9999}
	if got := custom.WithDefaults(); got != custom {
		t.Fatalf("explicit fields must survive: %+v", got)
	}
}

func TestEgressProxyURL(t *testing.T) {
	if got := (EgressSpec{}).ProxyURL(); got != "http://godpack-egress:3128" {
		t.Fatalf("ProxyURL = %q", got)
	}
	if got := (EgressSpec{Name: "gp", Port: 4000}).ProxyURL(); got != "http://gp:4000" {
		t.Fatalf("ProxyURL custom = %q", got)
	}
}

func TestEgressFingerprint(t *testing.T) {
	base := EgressSpec{}
	if (EgressSpec{Image: "other:1"}).Fingerprint() == base.Fingerprint() {
		t.Fatal("image change must change fingerprint")
	}
	if (EgressSpec{LogDir: "/x"}).Fingerprint() == base.Fingerprint() {
		t.Fatal("logdir change must change fingerprint")
	}
	// Дефолты и явные значения по умолчанию — один fingerprint.
	explicit := EgressSpec{Name: EgressContainerName, Image: DefaultEgressImage,
		Network: AgentsNetwork, Port: DefaultEgressPort}
	if explicit.Fingerprint() != base.Fingerprint() {
		t.Fatal("explicit defaults must match empty-spec fingerprint")
	}
}

func TestEgressRunArgs(t *testing.T) {
	args := EgressSpec{LogDir: "/host/logs"}.runArgs()
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--name godpack-egress",
		"--label godpack.egress=1",
		"--label godpack.egress.spec=" + EgressSpec{LogDir: "/host/logs"}.Fingerprint(),
		"--restart=unless-stopped",
		"--network godpack-agents",
		"-v /host/logs:/var/log/squid",
		DefaultEgressImage,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("runArgs missing %q: %v", want, joined)
		}
	}
	// Без LogDir — без mount'а логов.
	bare := strings.Join(EgressSpec{}.runArgs(), " ")
	if strings.Contains(bare, "/var/log/squid") {
		t.Errorf("empty LogDir must not mount logs: %v", bare)
	}
	// Порт не публикуется на хост: прокси доступен только из сети агентов.
	if strings.Contains(joined, "-p ") || strings.Contains(joined, "--publish") {
		t.Errorf("proxy port must not be published: %v", joined)
	}
}

func TestEnsureNetworkCreatesInternal(t *testing.T) {
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		if args[0] == "network" && args[1] == "inspect" {
			return []byte("Error: No such network: godpack-agents"), errors.New("exit 1")
		}
		return nil, nil
	}, okLook)
	if err := EnsureNetwork(AgentsNetwork); err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	created := false
	for _, c := range *calls {
		if c == "network create --internal godpack-agents" {
			created = true
		}
	}
	if !created {
		t.Fatalf("network create --internal not called: %v", *calls)
	}
}

func TestEnsureNetworkCreatesOnDockerDesktopMessage(t *testing.T) {
	// Docker Desktop отвечает "network <name> not found" (не "No such") —
	// live-приёмка: EnsureNetwork отказывал вместо создания.
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		if args[0] == "network" && args[1] == "inspect" {
			return []byte("Error response from daemon: network godpack-agents not found"), errors.New("exit status 1")
		}
		return nil, nil
	}, okLook)
	if err := EnsureNetwork(AgentsNetwork); err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	created := false
	for _, c := range *calls {
		if c == "network create --internal godpack-agents" {
			created = true
		}
	}
	if !created {
		t.Fatalf("network create not called on docker-desktop message: %v", *calls)
	}
}

func TestEnsureNetworkExistsInternal(t *testing.T) {
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("true\n"), nil
	}, okLook)
	if err := EnsureNetwork(AgentsNetwork); err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "network create") {
			t.Fatalf("existing internal network must not be recreated: %v", *calls)
		}
	}
}

func TestEnsureNetworkRejectsNonInternal(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("false\n"), nil
	}, okLook)
	err := EnsureNetwork(AgentsNetwork)
	if err == nil || !strings.Contains(err.Error(), "НЕ internal") {
		t.Fatalf("want non-internal error, got %v", err)
	}
}

func TestEnsureNetworkInspectError(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("permission denied"), errors.New("exit 1")
	}, okLook)
	if err := EnsureNetwork(AgentsNetwork); err == nil {
		t.Fatal("want inspect error")
	}
}

// egressFakeDocker — dockerCmd-фабрика для сценариев EnsureEgress:
// inspect отдаёт state, остальные вызовы успешны.
func egressFakeDocker(state string, execErr error) func(args ...string) ([]byte, error) {
	return func(args ...string) ([]byte, error) {
		switch args[0] {
		case "network":
			if args[1] == "inspect" {
				return []byte("true\n"), nil
			}
			return []byte("Error: endpoint already exists in network bridge"), errors.New("exit 1")
		case "ps":
			// Существование контейнера определяется через ps (
			// приёмка: текст ошибок inspect нестабилен между docker).
			if state == "absent" {
				return nil, nil
			}
			return []byte("godpack-egress\n"), nil
		case "inspect":
			return []byte(state), nil
		case "exec":
			return nil, execErr
		}
		return nil, nil
	}
}

func TestEnsureEgressCreatesWhenAbsent(t *testing.T) {
	calls := withDockerSeams(t, egressFakeDocker("absent", nil), okLook)
	if err := EnsureEgress(EgressSpec{}); err != nil {
		t.Fatalf("EnsureEgress: %v", err)
	}
	var run, connect, health bool
	for _, c := range *calls {
		switch {
		case strings.HasPrefix(c, "run -d --name godpack-egress"):
			run = true
		case c == "network connect bridge godpack-egress":
			connect = true
		case c == "exec godpack-egress squid -k check":
			health = true
		}
	}
	if !run || !connect || !health {
		t.Fatalf("want run+connect+health: run=%v connect=%v health=%v calls=%v", run, connect, health, *calls)
	}
}

func TestEnsureEgressRunningSameSpecNoRecreate(t *testing.T) {
	state := "true " + EgressSpec{}.Fingerprint() + "\n"
	calls := withDockerSeams(t, egressFakeDocker(state, nil), okLook)
	if err := EnsureEgress(EgressSpec{}); err != nil {
		t.Fatalf("EnsureEgress: %v", err)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "run ") || strings.HasPrefix(c, "rm ") || strings.HasPrefix(c, "start ") {
			t.Fatalf("healthy same-spec proxy must be untouched: %v", *calls)
		}
	}
}

func TestEnsureEgressRecreatesOnSpecChange(t *testing.T) {
	calls := withDockerSeams(t, egressFakeDocker("true deadbeef\n", nil), okLook)
	if err := EnsureEgress(EgressSpec{}); err != nil {
		t.Fatalf("EnsureEgress: %v", err)
	}
	var rm, run bool
	for _, c := range *calls {
		if c == "rm -f godpack-egress" {
			rm = true
		}
		if strings.HasPrefix(c, "run -d --name godpack-egress") {
			run = true
		}
	}
	if !rm || !run {
		t.Fatalf("spec change must rm+run: rm=%v run=%v calls=%v", rm, run, *calls)
	}
}

func TestEnsureEgressStartsStopped(t *testing.T) {
	state := "false " + EgressSpec{}.Fingerprint() + "\n"
	calls := withDockerSeams(t, egressFakeDocker(state, nil), okLook)
	if err := EnsureEgress(EgressSpec{}); err != nil {
		t.Fatalf("EnsureEgress: %v", err)
	}
	var start bool
	for _, c := range *calls {
		if c == "start godpack-egress" {
			start = true
		}
		if strings.HasPrefix(c, "run ") || strings.HasPrefix(c, "rm ") {
			t.Fatalf("stopped same-spec proxy must be started, not recreated: %v", *calls)
		}
	}
	if !start {
		t.Fatalf("docker start not called: %v", *calls)
	}
}

func TestEnsureEgressUnhealthyFails(t *testing.T) {
	old := egressHealthAttempts
	egressHealthAttempts = 2
	t.Cleanup(func() { egressHealthAttempts = old })
	state := "true " + EgressSpec{}.Fingerprint() + "\n"
	withDockerSeams(t, egressFakeDocker(state, errors.New("exit 1")), okLook)
	err := EnsureEgress(EgressSpec{})
	if err == nil || !strings.Contains(err.Error(), "нездоров") {
		t.Fatalf("want unhealthy error, got %v", err)
	}
}

func TestEnsureEgressNetworkErrorPropagates(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("false\n"), nil // сеть существует, но не internal
	}, okLook)
	err := EnsureEgress(EgressSpec{})
	if err == nil || !strings.Contains(err.Error(), "НЕ internal") {
		t.Fatalf("network error must abort before container ops, got %v", err)
	}
}

func TestEgressStatusOf(t *testing.T) {
	cases := []struct {
		name                          string
		docker                        func(args ...string) ([]byte, error)
		wantNet, wantRun, wantHealthy bool
	}{
		{"network missing", func(args ...string) ([]byte, error) {
			return []byte("No such"), errors.New("exit 1")
		}, false, false, false},
		{"network not internal", func(args ...string) ([]byte, error) {
			return []byte("false\n"), nil
		}, false, false, false},
		{"container absent", func(args ...string) ([]byte, error) {
			if args[0] == "network" {
				return []byte("true\n"), nil
			}
			return []byte("No such object"), errors.New("exit 1")
		}, true, false, false},
		{"container stopped", func(args ...string) ([]byte, error) {
			if args[0] == "network" {
				return []byte("true\n"), nil
			}
			return []byte("false\n"), nil
		}, true, false, false},
		{"unhealthy", func(args ...string) ([]byte, error) {
			switch args[0] {
			case "network":
				return []byte("true\n"), nil
			case "exec":
				return nil, errors.New("exit 1")
			}
			return []byte("true\n"), nil
		}, true, true, false},
		{"healthy", func(args ...string) ([]byte, error) {
			return []byte("true\n"), nil
		}, true, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withDockerSeams(t, c.docker, okLook)
			st := EgressStatusOf(EgressSpec{})
			if st.NetworkOK != c.wantNet || st.Running != c.wantRun || st.Healthy != c.wantHealthy {
				t.Fatalf("status = %+v, want net=%v run=%v healthy=%v",
					st, c.wantNet, c.wantRun, c.wantHealthy)
			}
			if !st.Healthy && st.Detail == "" {
				t.Fatal("problem status must carry Detail")
			}
		})
	}
}
