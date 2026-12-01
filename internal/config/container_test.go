package config

// container_test.go — контейнерный режим сессии:
// sessions.<name>.container = true | false | "profile"; отсутствие поля —
// host-сессия, JSON без поля не меняется.

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionContainerForms(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		enabled bool
		profile string
	}{
		{"bool true", `{"path":"/p","container":true}`, true, ""},
		{"bool false", `{"path":"/p","container":false}`, false, ""},
		{"profile", `{"path":"/p","container":"agent-big"}`, true, "agent-big"},
		{"empty profile", `{"path":"/p","container":""}`, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var s SessionInfo
			if err := json.Unmarshal([]byte(c.in), &s); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if s.ContainerEnabled() != c.enabled {
				t.Fatalf("ContainerEnabled = %v, want %v", s.ContainerEnabled(), c.enabled)
			}
			if s.Container == nil {
				t.Fatal("Container is nil")
			}
			if s.Container.Profile != c.profile {
				t.Fatalf("Profile = %q, want %q", s.Container.Profile, c.profile)
			}
		})
	}
}

func TestSessionWithoutContainerUnchanged(t *testing.T) {
	var s SessionInfo
	if err := json.Unmarshal([]byte(`{"path":"/p"}`), &s); err != nil {
		t.Fatal(err)
	}
	if s.Container != nil || s.ContainerEnabled() {
		t.Fatalf("container must be nil for legacy session: %#v", s.Container)
	}
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "container") {
		t.Fatalf("legacy session marshals container: %s", out)
	}
}

func TestContainerRefRoundTrip(t *testing.T) {
	for _, in := range []string{`true`, `false`, `"agent-big"`} {
		var c ContainerRef
		if err := json.Unmarshal([]byte(in), &c); err != nil {
			t.Fatalf("unmarshal %s: %v", in, err)
		}
		out, err := json.Marshal(c)
		if err != nil {
			t.Fatalf("marshal %s: %v", in, err)
		}
		if string(out) != in {
			t.Fatalf("round-trip %s -> %s", in, out)
		}
	}
}

func TestContainerRefInvalid(t *testing.T) {
	var c ContainerRef
	if err := json.Unmarshal([]byte(`{"enabled":true}`), &c); err == nil {
		t.Fatal("want error for object form")
	}
}

func TestConfigContainerImage(t *testing.T) {
	var cfg Config
	if err := json.Unmarshal([]byte(`{"bot_token":"x","container":{"image":"godpack-agent:test"}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Container.Image != "godpack-agent:test" {
		t.Fatalf("Container.Image = %q", cfg.Container.Image)
	}
}

// : container.egress — режим egress контейнеров. Дефолт off
// (поведение без конфига не меняется); proxy — только явное значение.
func TestContainerEgressMode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`{}`, "off"},
		{`{"container":{}}`, "off"},
		{`{"container":{"egress":"off"}}`, "off"},
		{`{"container":{"egress":"proxy"}}`, "proxy"},
		{`{"container":{"egress":"PROXY"}}`, "off"}, // регистр значим
		{`{"container":{"egress":"prxoy"}}`, "off"}, // опечатка → безопасный off
	}
	for _, c := range cases {
		var cfg Config
		if err := json.Unmarshal([]byte(c.in), &cfg); err != nil {
			t.Fatalf("unmarshal %s: %v", c.in, err)
		}
		if got := cfg.ContainerEgressMode(); got != c.want {
			t.Errorf("ContainerEgressMode(%s) = %q, want %q", c.in, got, c.want)
		}
	}
	var nilCfg *Config
	if nilCfg.ContainerEgressMode() != "off" {
		t.Fatal("nil config must be off")
	}
}

func TestConfigContainerEgressFields(t *testing.T) {
	var cfg Config
	in := `{"container":{"egress":"proxy","egress_image":"godpack-egress:test","egress_port":3129}}`
	if err := json.Unmarshal([]byte(in), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Container.EgressImage != "godpack-egress:test" || cfg.Container.EgressPort != 3129 {
		t.Fatalf("egress fields = %+v", cfg.Container)
	}
}
