package container

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestContainerName(t *testing.T) {
	if got := ContainerName("proj"); got != "godpack-proj" {
		t.Fatalf("ContainerName = %q", got)
	}
}

func TestSafeName(t *testing.T) {
	cases := map[string]string{
		"proj":      "proj",
		"a/b c":     "a_b_c",
		"кириллица": "_________",
		"":          "session",
		"a-b_c":     "a-b_c",
	}
	for in, want := range cases {
		if got := SafeName(in); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionDirs(t *testing.T) {
	base, gp, home := SessionDirs("/h/.godpack", "proj")
	if base != filepath.Join("/h/.godpack", ".godpack-containers", "proj") {
		t.Fatalf("base = %q", base)
	}
	if gp != filepath.Join(base, "gp-home") || home != filepath.Join(base, "home") {
		t.Fatalf("gp/home = %q %q", gp, home)
	}
}

func TestSpecRunArgs(t *testing.T) {
	spec := Spec{
		Name:        "proj",
		Image:       "godpack-agent:latest",
		WorkDir:     "/Users/u/proj",
		GodpackHome: "/Users/u/.godpack-containers/proj/gp-home",
		SessionHome: "/Users/u/.godpack-containers/proj/home",
		LinuxBinary: "/Users/u/bin/godpack-linux-arm64",
	}
	args := spec.RunArgs()
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--name godpack-proj",
		"--label godpack.session=proj",
		"--restart=unless-stopped",
		"--cap-drop ALL",
		"--security-opt no-new-privileges:true",
		"--memory " + DefaultMemory,
		"--cpus " + DefaultCPUs,
		"--pids-limit 512",
		"-e HOME=/Users/u/.godpack-containers/proj/home",
		"-e GODPACK_HOME=/Users/u/.godpack-containers/proj/gp-home",
		"-e GODPACK_CONTAINER=1",
		"-v /Users/u/proj:/Users/u/proj",
		"-v /Users/u/.godpack-containers/proj/home:/Users/u/.godpack-containers/proj/home",
		"-v /Users/u/.godpack-containers/proj/gp-home:/Users/u/.godpack-containers/proj/gp-home",
		"-v /Users/u/bin/godpack-linux-arm64:/usr/local/bin/godpack:ro",
		"godpack-agent:latest sleep infinity",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("RunArgs missing %q: %v", want, args)
		}
	}
	if got := containerNameFromRunArgs(args); got != "godpack-proj" {
		t.Fatalf("containerNameFromRunArgs = %q", got)
	}
	// Без egress-политики — никакой сетевой проводки (поведение).
	for _, absent := range []string{"--network", "http_proxy", "HTTP_PROXY", "no_proxy"} {
		if strings.Contains(joined, absent) {
			t.Errorf("RunArgs without Egress must not contain %q: %v", absent, joined)
		}
	}
}

// : egress=proxy — internal-сеть + proxy-env в обоих
// регистрах; gateway (host.docker.internal) НЕ в NO_PROXY: он обязан
// идти через прокси (напрямую из internal-сети недоступен).
func TestSpecRunArgsEgress(t *testing.T) {
	spec := Spec{
		Name:    "proj",
		Image:   "img",
		WorkDir: "/w",
		Egress:  &EgressNetSpec{Network: "godpack-agents", ProxyURL: "http://godpack-egress:3128"},
	}
	joined := strings.Join(spec.RunArgs(), " ")
	for _, want := range []string{
		"--network godpack-agents",
		"-e http_proxy=http://godpack-egress:3128",
		"-e https_proxy=http://godpack-egress:3128",
		"-e all_proxy=http://godpack-egress:3128",
		"-e HTTP_PROXY=http://godpack-egress:3128",
		"-e HTTPS_PROXY=http://godpack-egress:3128",
		"-e ALL_PROXY=http://godpack-egress:3128",
		"-e no_proxy=localhost,127.0.0.1,::1",
		"-e NO_PROXY=localhost,127.0.0.1,::1",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("RunArgs missing %q: %v", want, joined)
		}
	}
	if strings.Contains(joined, "host.docker.internal") {
		t.Errorf("gateway must go through proxy (not in NO_PROXY): %v", joined)
	}
}

func TestSpecRunArgsCustomLimits(t *testing.T) {
	spec := Spec{
		Name:      "proj",
		Image:     "img",
		WorkDir:   "/w",
		Memory:    "8g",
		CPUs:      "4",
		PidsLimit: 1024,
	}
	joined := strings.Join(spec.RunArgs(), " ")
	for _, want := range []string{"--memory 8g", "--cpus 4", "--pids-limit 1024"} {
		if !strings.Contains(joined, want) {
			t.Errorf("RunArgs missing %q: %v", want, joined)
		}
	}
	if strings.Contains(joined, DefaultMemory) {
		t.Errorf("default memory leaked with custom limits: %v", joined)
	}
}

func TestSpecRunArgsGitMounts(t *testing.T) {
	spec := Spec{
		Name:        "proj--i001",
		Image:       "img",
		WorkDir:     "/Users/u/instances/proj--i001",
		GodpackHome: "/gp",
		SessionHome: "/home",
		LinuxBinary: "/Users/u/bin/godpack-linux-arm64",
		Git: &GitMounts{
			GitDir:    "/Users/u/proj/.git/worktrees/proj--i001",
			CommonDir: "/Users/u/proj/.git",
			RefDir:    "refs/heads/inst",
			RefName:   "refs/heads/inst/i001",
			MaskDir:   "/gp-mask",
			MaskRefs:  []string{"i002"},
			HooksDir:  "/Users/u/proj/.git/godpack-hooks/proj--i001",
			HasInfo:   true,
		},
	}
	args := spec.RunArgs()
	joined := strings.Join(args, " ")
	for _, want := range []string{
		// rw: свой gitdir, objects, каталог своей ветки и ФАЙЛ своего reflog.
		"-v /Users/u/proj/.git/worktrees/proj--i001:/Users/u/proj/.git/worktrees/proj--i001 ",
		"-v /Users/u/proj/.git/objects:/Users/u/proj/.git/objects ",
		"-v /Users/u/proj/.git/refs/heads/inst:/Users/u/proj/.git/refs/heads/inst ",
		"-v /Users/u/proj/.git/logs/refs/heads/inst/i001:/Users/u/proj/.git/logs/refs/heads/inst/i001 ",
		// ro: HEAD, config, info, hooks, symref-маска sibling ref.
		"-v /Users/u/proj/.git/HEAD:/Users/u/proj/.git/HEAD:ro",
		"-v /Users/u/proj/.git/config:/Users/u/proj/.git/config:ro",
		"-v /Users/u/proj/.git/info:/Users/u/proj/.git/info:ro",
		"-v /Users/u/proj/.git/godpack-hooks/proj--i001:/Users/u/proj/.git/godpack-hooks/proj--i001:ro",
		"-v /gp-mask/i002:/Users/u/proj/.git/refs/heads/inst/i002:ro",
		// commit-хуки вызывают "$HOME/bin/godpack".
		"-v /Users/u/bin/godpack-linux-arm64:/home/bin/godpack:ro",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("RunArgs missing %q: %v", want, joined)
		}
	}
	//: refs-дерево, logs-дерево и packed-refs НЕ монтируются —
	// чужие ветки/tags/reflog'и невидимы.
	for _, absent := range []string{
		"-v /Users/u/proj/.git/refs:",
		"-v /Users/u/proj/.git/logs:",
		"packed-refs",
	} {
		if strings.Contains(joined, absent) {
			t.Errorf("must not mount %q: %v", absent, joined)
		}
	}
	// Порядок: каталог ветки rw раньше symref-маски sibling'а (маска ro
	// поверх rw-каталога, иначе окажется скрыта под ним).
	idx := func(sub string) int { return strings.Index(joined, sub) }
	if idx(".git/refs/heads/inst:") > idx("refs/heads/inst/i002:ro") {
		t.Error("refdir rw must be mounted before sibling mask")
	}
	// Чужие worktrees не монтируются (только собственный gitdir).
	if strings.Contains(joined, "/worktrees:") {
		t.Errorf("common worktrees dir must not be mounted: %v", joined)
	}
	// Без RefDir/HooksDir/масок — нет соответствующих mount'ов.
	minimal := Spec{Name: "p", Image: "i", WorkDir: "/w", Git: &GitMounts{
		GitDir: "/m/.git/worktrees/p", CommonDir: "/m/.git",
	}}
	mj := strings.Join(minimal.RunArgs(), " ")
	for _, absent := range []string{"packed-refs", "/info:", "godpack-hooks", "/logs", "/refs/heads"} {
		if strings.Contains(mj, absent) {
			t.Errorf("minimal GitMounts must not mount %q: %v", absent, mj)
		}
	}
	// Git=nil — никаких git-mount'ов.
	plain := Spec{Name: "p", Image: "i", WorkDir: "/w"}
	if pj := strings.Join(plain.RunArgs(), " "); strings.Contains(pj, "/.git/") {
		t.Errorf("nil Git must not mount git paths: %v", pj)
	}
}

func TestSpecRunArgsSeccomp(t *testing.T) {
	spec := Spec{
		Name:           "proj",
		Image:          "img",
		WorkDir:        "/w",
		SeccompProfile: "/state/proj/seccomp.json",
	}
	joined := strings.Join(spec.RunArgs(), " ")
	if !strings.Contains(joined, "--security-opt seccomp=/state/proj/seccomp.json") {
		t.Errorf("seccomp flag missing: %v", joined)
	}
	// Пустой путь — без флага (legacy).
	plain := Spec{Name: "p", Image: "i", WorkDir: "/w"}
	if pj := strings.Join(plain.RunArgs(), " "); strings.Contains(pj, "seccomp=") {
		t.Errorf("empty profile must not add flag: %v", pj)
	}
}
