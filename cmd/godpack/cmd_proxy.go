package main

// cmd_proxy.go — CLI локальных API-шлюзов:
// list|status|start|stop|logs. Менеджер работает и без listener'а:
// spawn detached, state/flock — файловые.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/proxy"
)

func cmdProxy(args []string) {
	if len(args) == 0 {
		proxyCLIUsage()
		return
	}
	m := proxy.New(currentConfig)
	switch args[0] {
	case "list":
		proxyList(m, args[1:])
	case "status":
		proxyStatus(m, args[1:])
	case "start":
		proxyStart(m, args[1:])
	case "stop":
		proxyStop(m, args[1:])
	case "logs":
		proxyLogs(m, args[1:])
	case "run":
		proxyRun(m, args[1:])
	default:
		proxyCLIUsage()
		os.Exit(1)
	}
}

func proxyCLIUsage() {
	fmt.Fprintln(os.Stderr, `Usage: godpack proxy <command>

  list   [--json] [--all]      — all proxies: state, pid, backends
  status <name> [--json]       — live health probe and state
  start  <name>                — start/adopt a gateway
  stop   <name> [--force]      — stop (external needs --force)
  logs   <name> [--tail N] [--raw] — log tail (default 100; redacted)
  run    <name>                — foreground (launchd) wrapper: exec gateway`)
}

// flagValue — значение --name=value или следующего аргумента.
func flagValue(args []string, name string) (string, bool) {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1], true
		}
		if strings.HasPrefix(a, name+"=") {
			return strings.TrimPrefix(a, name+"="), true
		}
	}
	return "", false
}

func boolFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name || a == name+"=true" {
			return true
		}
	}
	return false
}

func firstPositional(args []string) string {
	skip := map[string]bool{"--json": true, "--all": true, "--force": true, "--raw": true}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if skip[a] {
			continue
		}
		if a == "--tail" {
			i++ // пропустить значение
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

func proxyList(m *proxy.Manager, args []string) {
	var list []proxy.Status
	if boolFlag(args, "--all") {
		list = m.ListAll()
	} else {
		list = m.List()
	}
	if boolFlag(args, "--json") {
		data, _ := json.MarshalIndent(list, "", "  ")
		fmt.Println(string(data))
		return
	}
	if len(list) == 0 {
		fmt.Println("(no proxies configured)")
		return
	}
	fmt.Printf("%-24s %-9s %-8s %s\n", "NAME", "STATE", "PID", "BACKENDS")
	anyRestart := false
	for _, st := range list {
		pid := "-"
		if st.PID > 0 {
			pid = fmt.Sprint(st.PID)
		}
		state := string(st.State)
		if st.RestartNeeded {
			state += "*"
			anyRestart = true
		}
		fmt.Printf("%-24s %-9s %-8s %s\n", st.Name, state, pid, strings.Join(st.Backends, ","))
	}
	if anyRestart {
		fmt.Println("\n* config changed — restart needed")
	}
}

func proxyStatus(m *proxy.Manager, args []string) {
	name := firstPositional(args)
	if name == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack proxy status <name> [--json]")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := m.Check(ctx, name)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if boolFlag(args, "--json") {
		data, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(data))
		return
	}
	pid := "-"
	if st.PID > 0 {
		pid = fmt.Sprint(st.PID)
	}
	fmt.Printf("proxy %s: %s (pid %s, managed_by=%q, managed=%v)\n", st.Name, st.State, pid, st.ManagedBy, st.Managed)
	modes := map[string]bool{}
	for _, b := range st.Backends {
		if _, mode := proxy.ProxyForBackendMode(currentConfig(), b); mode != "" {
			modes[string(mode)] = true
		}
	}
	modeList := make([]string, 0, len(modes))
	for mode := range modes {
		modeList = append(modeList, mode)
	}
	sort.Strings(modeList)
	if len(modeList) == 0 {
		modeList = []string{string(proxy.ModeGateway)}
	}
	fmt.Printf("  mode: %s\n", strings.Join(modeList, ","))
	fmt.Printf("  backends: %s\n", strings.Join(st.Backends, ", "))
	if st.ProcessCommand != "" {
		fmt.Printf("  process: %s\n", st.ProcessCommand)
	}
	if !st.Since.IsZero() {
		fmt.Printf("  since: %s\n", st.Since.Format(time.RFC3339))
	}
	if !st.LastOK.IsZero() {
		fmt.Printf("  last_ok: %s\n", st.LastOK.Format(time.RFC3339))
	}
	fmt.Printf("  restarts: %d, failures: %d\n", st.Restarts, st.Failures)
	if !st.NextRetryAt.IsZero() {
		fmt.Printf("  next_retry: %s\n", st.NextRetryAt.Format(time.RFC3339))
	}
	if st.RestartNeeded {
		fmt.Println("  restart needed: yes (config changed)")
	}
	if st.LastError != "" {
		fmt.Printf("  last_error: %s\n", st.LastError)
	}
}

func proxyStart(m *proxy.Manager, args []string) {
	name := firstPositional(args)
	if name == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack proxy start <name>")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st, err := m.Ensure(ctx, name)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	fmt.Printf("proxy %s: %s\n", st.Name, st.State)
}

func proxyStop(m *proxy.Manager, args []string) {
	name := firstPositional(args)
	if name == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack proxy stop <name> [--force]")
		os.Exit(1)
	}
	if err := m.Stop(name, boolFlag(args, "--force")); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	fmt.Printf("proxy %s: stopped\n", name)
}

func proxyRun(m *proxy.Manager, args []string) {
	name := firstPositional(args)
	if name == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack proxy run <name>")
		os.Exit(1)
	}
	if err := m.RunForeground(name); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func proxyLogs(m *proxy.Manager, args []string) {
	name := firstPositional(args)
	if name == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack proxy logs <name> [--tail N] [--raw]")
		os.Exit(1)
	}
	n := 100
	if v, ok := flagValue(args, "--tail"); ok {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			n = parsed
		}
	}
	path := m.LogPath(name)
	if path == "" {
		fmt.Fprintln(os.Stderr, "Error: недопустимое имя прокси")
		os.Exit(1)
	}
	lines, err := tailLines(path, n)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	fmt.Printf("# %s (last %d lines; LiteLLM may log request bodies)\n", path, len(lines))
	raw := boolFlag(args, "--raw")
	for _, line := range lines {
		if raw {
			fmt.Println(line)
			continue
		}
		fmt.Println(m.Redact(name, line))
	}
}

func tailLines(path string, n int) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 {
		data = data[len(data)-(1<<20):]
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil, nil
	}
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}
