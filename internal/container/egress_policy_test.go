package container

// egress_policy_test.go — рендер squid-политики и цикл применения
//: табличные тесты рендера (порядок правил, уровни,
// allowlist'ы, детерминизм), golden-фикстура полного конфига, сценарии
// ApplySquidPolicy (parse → подмена → reconfigure → last-good) на
// dockerCmd-шве без реального docker.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testPolicy — политика для golden-фикстуры и табличных проверок:
// три уровня, per-session доп.домены, глобальное расширение.
func testPolicy() SquidPolicy {
	return SquidPolicy{
		Port:        3128,
		GatewayHost: "host.docker.internal",
		GatewayPort: 4000,
		AllowExtra:  []string{"example.com"},
		Rules: []EgressRule{
			{Session: "web", Level: EgressLevelOpen, IP: "172.20.0.3"},
			{Session: "bot", Level: EgressLevelLocked, IP: "172.20.0.2"},
			{Session: "scraper", Level: EgressLevelLocked, IP: "172.20.0.4", Allow: []string{"example.org"}},
			{Session: "silent", Level: EgressLevelNone, IP: "172.20.0.5"},
		},
	}
}

func TestRenderSquidPolicyGolden(t *testing.T) {
	conf, err := RenderSquidPolicy(testPolicy())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	golden := filepath.Join("testdata", "egress_policy_golden.conf")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(conf), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("golden: %v (UPDATE_GOLDEN=1 для пересоздания)", err)
	}
	if conf != string(want) {
		t.Fatalf("конфиг отличается от golden %s:\n%s", golden, conf)
	}
}

func TestRenderSquidPolicyStructure(t *testing.T) {
	conf, err := RenderSquidPolicy(testPolicy())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	// Обязательные фрагменты.
	for _, want := range []string{
		"dns_v4_first on",
		"http_port 3128",
		"acl gateway dstdomain host.docker.internal",
		"acl gateway_port port 4000",
		"acl safe_webports port 80 443",
		"acl locked_domains dstdomain api.telegram.org github.com .githubusercontent.com " +
			"registry.npmjs.org pypi.org files.pythonhosted.org example.com",
		"acl sess_bot src 172.20.0.2/32",
		"acl sess_web src 172.20.0.3/32",
		"acl sess_scraper src 172.20.0.4/32",
		// per-session доп.домены — отдельный ACL поверх curated+глобальных.
		"acl sess_scraper_domains dstdomain api.telegram.org github.com .githubusercontent.com " +
			"registry.npmjs.org pypi.org files.pythonhosted.org example.com example.org",
		//: gateway — только инференс-роуты (/v1/*), не /ui+/key*.
		"acl gateway_paths urlpath_regex ^/v1/",
		"http_access allow gateway gateway_port gateway_paths",
		"http_access deny localnet",
		"http_access allow sess_bot locked_domains safe_webports",
		"http_access allow sess_scraper sess_scraper_domains safe_webports",
		"http_access allow sess_web",
		"http_access deny all",
		"access_log daemon:/var/log/squid/access.log squid",
		"cache deny all",
	} {
		if !strings.Contains(conf, want) {
			t.Errorf("нет фрагмента %q:\n%s", want, conf)
		}
	}
	// none-сессии не получают ни src-ACL, ни правила (implicit deny all).
	if strings.Contains(conf, "silent") {
		t.Errorf("none-сессия не должна попадать в конфиг:\n%s", conf)
	}
	// Порядок http_access: gateway → deny localnet → per-session → deny all.
	order := []string{
		"http_access allow gateway gateway_port gateway_paths",
		"http_access deny localnet",
		"http_access allow sess_bot",
		"http_access allow sess_scraper",
		"http_access allow sess_web",
		"http_access deny all",
	}
	pos := -1
	for _, frag := range order {
		i := strings.Index(conf, frag)
		if i < 0 || i < pos {
			t.Fatalf("порядок правил нарушен на %q (pos %d после %d):\n%s", frag, i, pos, conf)
		}
		pos = i
	}
}

func TestRenderSquidPolicyDeterministic(t *testing.T) {
	p := testPolicy()
	first, err := RenderSquidPolicy(p)
	if err != nil {
		t.Fatal(err)
	}
	// Порядок правил на входе не влияет на результат (сортировка внутри).
	shuffled := testPolicy()
	shuffled.Rules = []EgressRule{p.Rules[3], p.Rules[2], p.Rules[1], p.Rules[0]}
	second, err := RenderSquidPolicy(shuffled)
	if err != nil {
		t.Fatal(err)
	}
	if first != second || SquidPolicyHash(first) != SquidPolicyHash(second) {
		t.Fatal("рендер должен быть детерминирован по содержимому, не по порядку входа")
	}
	// Смена уровня меняет hash (reconciler не пропустит применение).
	changed := testPolicy()
	changed.Rules[0].Level = EgressLevelLocked
	third, err := RenderSquidPolicy(changed)
	if err != nil {
		t.Fatal(err)
	}
	if SquidPolicyHash(first) == SquidPolicyHash(third) {
		t.Fatal("смена уровня должна менять hash")
	}
}

func TestRenderSquidPolicyErrors(t *testing.T) {
	cases := []struct {
		name  string
		rules []EgressRule
		want  string
	}{
		{"unknown level", []EgressRule{{Session: "a", Level: "off", IP: "1.1.1.1"}}, "неизвестный egress level"},
		{"empty ip", []EgressRule{{Session: "a", Level: EgressLevelOpen}}, "пустой IP"},
		{"acl collision", []EgressRule{
			{Session: "a b", Level: EgressLevelOpen, IP: "1.1.1.1"},
			{Session: "a_b", Level: EgressLevelOpen, IP: "1.1.1.2"},
		}, "не уникально"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := RenderSquidPolicy(SquidPolicy{GatewayPort: 4000, Rules: c.rules})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// Bootstrap без правил: gateway доступен, всё остальное deny (fail-closed
// до первого reconcile).
func TestRenderSquidPolicyBootstrap(t *testing.T) {
	conf, err := RenderSquidPolicy(SquidPolicy{GatewayPort: DefaultGatewayPort})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "http_access allow gateway gateway_port") ||
		!strings.HasSuffix(strings.TrimSpace(conf), "cache deny all") ||
		!strings.Contains(conf, "http_access deny all") {
		t.Fatalf("bootstrap конфиг неверен:\n%s", conf)
	}
	if strings.Contains(conf, "sess_") {
		t.Fatalf("bootstrap не должен содержать per-session правил:\n%s", conf)
	}
}

// --- ApplySquidPolicy ---

// applyFakeDocker — успешные exec (parse/reconfigure).
func applyFakeDocker(args ...string) ([]byte, error) { return nil, nil }

func TestApplySquidPolicyHappyPath(t *testing.T) {
	dir := t.TempDir()
	calls := withDockerSeams(t, applyFakeDocker, okLook)
	spec := EgressSpec{ConfDir: dir}
	if err := ApplySquidPolicy(spec, "conf-v1"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// Последовательность: parse временного → reconfigure (подмена между
	// ними — файловая, в calls не видна).
	want := []string{
		"exec godpack-egress squid -k parse -f /etc/squid/godpack/policy.conf.new",
		"exec godpack-egress squid -k reconfigure",
	}
	if len(*calls) != len(want) {
		t.Fatalf("calls = %v, want %v", *calls, want)
	}
	for i := range want {
		if (*calls)[i] != want[i] {
			t.Fatalf("call[%d] = %q, want %q", i, (*calls)[i], want[i])
		}
	}
	// Активный конфиг подменён, временный убран, last-good создан.
	if data, err := os.ReadFile(filepath.Join(dir, "policy.conf")); err != nil || string(data) != "conf-v1" {
		t.Fatalf("policy.conf = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "policy.conf.new")); !os.IsNotExist(err) {
		t.Fatal("временный файл должен быть убран")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "policy.conf.last-good")); err != nil || string(data) != "conf-v1" {
		t.Fatalf("last-good = %q, %v", data, err)
	}
}

func TestApplySquidPolicyParseErrorKeepsActive(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "policy.conf"), []byte("active"), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		if args[0] == "exec" && strings.Contains(strings.Join(args, " "), "parse") {
			return []byte("FATAL: Bungled config"), errors.New("exit 1")
		}
		return nil, nil
	}, okLook)
	err := ApplySquidPolicy(EgressSpec{ConfDir: dir}, "broken")
	if err == nil || !strings.Contains(err.Error(), "parse") {
		t.Fatalf("err = %v, want parse error", err)
	}
	// Активный конфиг не тронут, временный удалён, reconfigure не вызывался.
	if data, _ := os.ReadFile(filepath.Join(dir, "policy.conf")); string(data) != "active" {
		t.Fatal("активный конфиг не должен меняться при ошибке parse")
	}
	if _, err := os.Stat(filepath.Join(dir, "policy.conf.new")); !os.IsNotExist(err) {
		t.Fatal("временный файл должен быть удалён")
	}
	for _, c := range *calls {
		if strings.Contains(c, "reconfigure") {
			t.Fatalf("reconfigure после ошибки parse недопустим: %v", *calls)
		}
	}
}

func TestApplySquidPolicyReconfigureErrorRestoresLastGood(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "policy.conf"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.conf.last-good"), []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	var reconfigures int
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "reconfigure") {
			reconfigures++
			if reconfigures == 1 {
				return []byte("ERROR"), errors.New("exit 1")
			}
		}
		return nil, nil
	}, okLook)
	err := ApplySquidPolicy(EgressSpec{ConfDir: dir}, "new")
	if err == nil || !strings.Contains(err.Error(), "reconfigure") {
		t.Fatalf("err = %v, want reconfigure error", err)
	}
	// Активный конфиг откачен на last-good, повторный reconfigure вызван.
	if data, _ := os.ReadFile(filepath.Join(dir, "policy.conf")); string(data) != "good" {
		t.Fatal("активный конфиг должен откатиться на last-good")
	}
	if reconfigures != 2 {
		t.Fatalf("reconfigure calls = %d, want 2 (применение + откат)", reconfigures)
	}
}

func TestApplySquidPolicyRequiresConfDir(t *testing.T) {
	withDockerSeams(t, applyFakeDocker, okLook)
	if err := ApplySquidPolicy(EgressSpec{}, "x"); err == nil {
		t.Fatal("без ConfDir применение политики невозможно")
	}
}

func TestEnsurePolicyFileBootstrap(t *testing.T) {
	dir := t.TempDir()
	spec := EgressSpec{ConfDir: dir}
	if err := spec.EnsurePolicyFile(SquidPolicy{GatewayPort: DefaultGatewayPort}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "policy.conf"))
	if err != nil {
		t.Fatalf("bootstrap не создан: %v", err)
	}
	if !strings.Contains(string(data), "http_access deny all") {
		t.Fatalf("bootstrap должен быть fail-closed:\n%s", data)
	}
	// Идемпотентно: существующий файл не перезаписывается.
	if err := os.WriteFile(filepath.Join(dir, "policy.conf"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := spec.EnsurePolicyFile(SquidPolicy{}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "policy.conf")); string(data) != "real" {
		t.Fatal("существующая политика не должна перезаписываться bootstrap'ом")
	}
	// Пустой ConfDir — no-op (режим до).
	if err := (EgressSpec{}).EnsurePolicyFile(SquidPolicy{}); err != nil {
		t.Fatal(err)
	}
}

// ConfDir участвует в runArgs (ro-mount) и fingerprint (пересоздание при
// смене каталога).
func TestEgressRunArgsConfDir(t *testing.T) {
	args := strings.Join(EgressSpec{ConfDir: "/host/conf"}.runArgs(), " ")
	if !strings.Contains(args, "-v /host/conf:/etc/squid/godpack:ro") {
		t.Fatalf("conf dir mount отсутствует: %v", args)
	}
	bare := strings.Join(EgressSpec{}.runArgs(), " ")
	if strings.Contains(bare, "/etc/squid/godpack") {
		t.Fatalf("без ConfDir mount'а быть не должно: %v", bare)
	}
	if (EgressSpec{ConfDir: "/x"}).Fingerprint() == (EgressSpec{}).Fingerprint() {
		t.Fatal("ConfDir должен входить в fingerprint")
	}
}

// SessionIPs — IP контейнеров в сети агентов (reconciler P3): ps по
// label + inspect per контейнер; контейнер без IP в сети пропускается.
func TestSessionIPs(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte("alpha\nbeta\n"), nil
		case "inspect":
			switch args[len(args)-1] {
			case "godpack-alpha":
				return []byte("172.20.0.2\n"), nil
			case "godpack-beta":
				return []byte("\n"), nil // контейнер не в этой сети
			}
		}
		return nil, nil
	}, okLook)
	ips, err := SessionIPs(AgentsNetwork)
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) != 1 || ips["alpha"] != "172.20.0.2" {
		t.Fatalf("ips = %v", ips)
	}
}

func TestSessionIPsErrorPropagates(t *testing.T) {
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return []byte("daemon down"), errors.New("exit 1")
	}, okLook)
	if _, err := SessionIPs(AgentsNetwork); err == nil {
		t.Fatal("ошибка docker должна пробрасываться")
	}
}
