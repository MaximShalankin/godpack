package main

// cmd_platform.go — CLI-шов launchd-хирургии: shell-скрипты
// (deploy.sh, litellm-*.sh, deploy_mini.sh) зовут `godpack platform
// ensure-job …` вместо inline launchctl. Вся логика — internal/platform.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/platform"
	"github.com/MaximShalankin/godpack/internal/proxy"
)

func cmdPlatform(args []string) {
	if len(args) == 0 {
		platformCLIUsage()
		os.Exit(1)
	}
	rest := args[1:]
	switch args[0] {
	case "ensure-job":
		platformEnsureJob(rest)
	case "stop-job":
		platformStopJob(rest)
	case "job-status":
		platformJobStatus(rest)
	case "ensure-proxy-jobs":
		platformEnsureProxyJobs(rest)
	case "check-proxy-jobs":
		platformCheckProxyJobs(rest)
	default:
		platformCLIUsage()
		os.Exit(1)
	}
}

func platformCLIUsage() {
	fmt.Fprintln(os.Stderr, `Usage: godpack platform <command>

  ensure-job <label> [--plist P] [--restart] [--domain gui|system] [--sudo]
      — идемпотентно загрузить job в домен и запустить (живой — no-op;
        --restart: bootout → bootstrap → kickstart)
  stop-job <label> [--plist P] [--domain gui|system] [--sudo]
      — выгрузить job и дождаться исчезновения из домена
  job-status <label> [--domain gui|system] [--sudo] [--json]
      — снимок job'а (loaded/pid/last exit code)
  ensure-proxy-jobs [--restart]
      — ensure-job для всех launchd-managed proxy из конфига
  check-proxy-jobs
      — гейт: job'ы в домене + health-порты launchd-managed proxy`)
}

// platformOpts — разбор общих флагов + label.
func platformOpts(args []string) (label, plist string, o platform.EnsureOptions, ok bool) {
	label = firstPositional(args)
	if label == "" {
		fmt.Fprintln(os.Stderr, "Error: не указан label job'а")
		return "", "", o, false
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--plist" && i+1 < len(args):
			plist = args[i+1]
			i++
		case a == "--domain" && i+1 < len(args):
			o.Domain = args[i+1]
			i++
		case strings.HasPrefix(a, "--domain="):
			o.Domain = strings.TrimPrefix(a, "--domain=")
		case a == "--restart":
			o.Restart = true
		case a == "--sudo":
			o.Sudo = true
		}
	}
	if plist == "" {
		home, _ := os.UserHomeDir()
		dir := filepath.Join(home, "Library", "LaunchAgents")
		if o.Domain == "system" {
			dir = "/Library/LaunchDaemons"
		}
		plist = filepath.Join(dir, label+".plist")
	}
	return label, plist, o, true
}

func platformEnsureJob(args []string) {
	label, plist, o, ok := platformOpts(args)
	if !ok {
		os.Exit(1)
	}
	if err := platform.EnsureJobOpts(label, plist, o); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func platformStopJob(args []string) {
	label, plist, o, ok := platformOpts(args)
	if !ok {
		os.Exit(1)
	}
	if err := platform.StopJob(label, plist, o); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func platformJobStatus(args []string) {
	label, _, o, ok := platformOpts(args)
	if !ok {
		os.Exit(1)
	}
	fmt.Println(platform.JobStatusJSON(label, o))
}

// proxyJobRef — launchd-job прокси: label + plist.
type proxyJobRef struct {
	name  string
	label string
	plist string
}

// launchdProxyJobs — все прокси, чей процесс должен жить под launchd:
// state managed_by=launchd ИЛИ plist агента существует на диске (job
// поставлен install-litellm-launchd.sh). Порядок стабильный.
func launchdProxyJobs() []proxyJobRef {
	cfg := proxyWiringConfig()
	if cfg == nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	var out []proxyJobRef
	for _, name := range config.ProxyNames(cfg) {
		if !config.ValidProxyName(name) {
			continue
		}
		label := "com.godpack." + name
		plist := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
		st := proxyMgr.Status(name)
		_, statErr := os.Stat(plist)
		if st.ManagedBy != "launchd" && statErr != nil {
			continue // не launchd-managed и агента нет — не наш job
		}
		out = append(out, proxyJobRef{name: name, label: label, plist: plist})
	}
	return out
}

func platformEnsureProxyJobs(args []string) {
	restart := false
	for _, a := range args {
		if a == "--restart" {
			restart = true
		}
	}
	jobs := launchdProxyJobs()
	if len(jobs) == 0 {
		fmt.Println("(нет launchd-managed proxy)")
		return
	}
	failed := false
	for _, j := range jobs {
		o := platform.EnsureOptions{Restart: restart}
		if err := platform.EnsureJobOpts(j.label, j.plist, o); err != nil {
			fmt.Fprintf(os.Stderr, "Error: proxy %s: %v\n", j.name, err)
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}

// proxyJobProblems — проблемы launchd-jobs прокси для гейта деплоя и
// doctor'а (п5): job отсутствует в домене при start=manual,
// last exit code=78 под KeepAlive, мёртвый health-порт.
func proxyJobProblems() []string {
	var problems []string
	for _, j := range launchdProxyJobs() {
		info := platformJobInfoFn(j.label, platform.EnsureOptions{})
		if !info.Loaded {
			problems = append(problems, fmt.Sprintf(
				"proxy %s: job %s отсутствует в домене (launchd-state есть, job'а нет — `godpack platform ensure-job %s --restart`)",
				j.name, j.label, j.label))
			continue
		}
		if info.LastExitCode == 78 {
			problems = append(problems, fmt.Sprintf(
				"proxy %s: job %s last exit code 78 (config error) — KeepAlive крутит рестарты",
				j.name, j.label))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st, err := proxyMgr.Check(ctx, j.name)
		cancel()
		if err != nil {
			problems = append(problems, fmt.Sprintf(
				"proxy %s: health-порт не отвечает (%v)", j.name, err))
			continue
		}
		if st.State == proxy.StateError {
			problems = append(problems, fmt.Sprintf("proxy %s: %s (%s)", j.name, st.State, st.LastError))
		}
	}
	return problems
}

func platformCheckProxyJobs([]string) {
	problems := proxyJobProblems()
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "❌ "+p)
		}
		os.Exit(1)
	}
	fmt.Println("✅ launchd proxy jobs: домен + health-порты в порядке")
}
