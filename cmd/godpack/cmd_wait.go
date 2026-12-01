package main

// cmd_wait.go — блокирующее ожидание состояний (P0):
// `godpack session wait` и `godpack instance wait`. Нового state не
// вводят: читают существующие ~/.godpack-status.json (statusfeed) и
// реестр экземпляров (instances.Service). Exit-коды: 0 — состояние
// достигнуто, 2 — таймаут, 1 — ошибка.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

const (
	waitInterval       = time.Second
	waitDefaultTimeout = 30 * time.Minute
	waitExitTimeout    = 2
)

// cmdSession — `godpack session <sub>`.
func cmdSession(args []string) {
	if len(args) == 0 || args[0] != "wait" {
		fmt.Fprintln(os.Stderr, `Usage: godpack session wait <name> --until <state> [--timeout D] [--json]

  wait  Блокирующе ждать состояние сессии из statusfeed:
        question|error|working|draft|idle|done|unknown (или blocked =
        question|error). Exit: 0 — достигнуто, 2 — таймаут, 1 — ошибка.`)
		os.Exit(1)
	}
	cmdSessionWait(args[1:])
}

func cmdSessionWait(args []string) {
	f := parseRunFlags(args, "until", "timeout")
	if len(f.positional) != 1 || f.values["until"] == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack session wait <name> --until <state> [--timeout D] [--json]")
		os.Exit(1)
	}
	name := f.positional[0]
	want, err := parseSessionUntil(f.values["until"])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	dur, err := parseWaitTimeout(f.values["timeout"])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	deadline := time.Now().Add(dur)
	for {
		row, err := readSessionStatus(name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		if matchSessionState(row.State, want) {
			printWaitResult(f.bools["json"], row, name)
			return
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(os.Stderr, "Error: таймаут %s: сессия %q в состоянии %q (ждали %s)\n",
				dur, name, row.State, f.values["until"])
			os.Exit(waitExitTimeout)
		}
		time.Sleep(waitInterval)
	}
}

// readSessionStatus — строка сессии из текущего снимка statusfeed.
func readSessionStatus(name string) (statusfeed.SessionStatus, error) {
	data, err := os.ReadFile(dataFile(".godpack-status.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return statusfeed.SessionStatus{}, fmt.Errorf("status feed не найден — listener не запущен?")
		}
		return statusfeed.SessionStatus{}, err
	}
	snap, err := statusfeed.ValidateSnapshot(data)
	if err != nil {
		return statusfeed.SessionStatus{}, fmt.Errorf("status feed: %w", err)
	}
	for _, s := range snap.Sessions {
		if s.SessionID == name {
			return s, nil
		}
	}
	return statusfeed.SessionStatus{}, fmt.Errorf("сессия %q не найдена в status feed", name)
}

// parseSessionUntil — состояние(я) ожидания; blocked = question+error.
func parseSessionUntil(spec string) ([]statusfeed.State, error) {
	spec = strings.TrimSpace(spec)
	if spec == "blocked" {
		return []statusfeed.State{statusfeed.StateQuestion, statusfeed.StateError}, nil
	}
	var out []statusfeed.State
	for _, part := range strings.Split(spec, ",") {
		st := statusfeed.State(strings.TrimSpace(part))
		switch st {
		case statusfeed.StateQuestion, statusfeed.StateError, statusfeed.StateWorking,
			statusfeed.StateDraft, statusfeed.StateIdle, statusfeed.StateDone,
			statusfeed.StateUnknown:
			out = append(out, st)
		default:
			return nil, fmt.Errorf("неизвестное состояние %q (question|error|working|draft|idle|done|unknown|blocked)", part)
		}
	}
	return out, nil
}

func matchSessionState(state statusfeed.State, want []statusfeed.State) bool {
	for _, w := range want {
		if state == w {
			return true
		}
	}
	return false
}

// parseWaitTimeout — Go-duration или число секунд; пустое — дефолт.
func parseWaitTimeout(s string) (time.Duration, error) {
	if strings.TrimSpace(s) == "" {
		return waitDefaultTimeout, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return 0, fmt.Errorf("таймаут должен быть > 0")
		}
		return d, nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 {
			return 0, fmt.Errorf("таймаут должен быть > 0")
		}
		return time.Duration(n) * time.Second, nil
	}
	return 0, fmt.Errorf("таймаут %q: нужен duration (30m) или секунды", s)
}

func printWaitResult(asJSON bool, v any, name string) {
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
		return
	}
	switch row := v.(type) {
	case statusfeed.SessionStatus:
		fmt.Printf("%s: %s (since %s)\n", name, row.State, row.StateSince.Format(time.RFC3339))
	case *instances.Instance:
		fmt.Printf("%s: %s", row.ID, row.Status)
		if row.FinishState != "" {
			fmt.Printf(" (finish_state=%s)", row.FinishState)
		}
		fmt.Println()
	}
}

// cmdInstanceWait — `godpack instance wait <id> --until finish|failed`.
func cmdInstanceWait(args []string) {
	f := parseRunFlags(args, "until", "timeout", "project", "cwd")
	if len(f.positional) != 1 {
		fmt.Fprintln(os.Stderr, "Usage: godpack instance wait <id> [--until finish|failed|merged|deleted] [--timeout D] [--project P] [--json]")
		os.Exit(1)
	}
	id := f.positional[0]
	want := strings.TrimSpace(f.values["until"])
	if want == "" {
		want = "finish"
	}
	switch want {
	case "finish", "failed", "merged", "deleted":
	default:
		fmt.Fprintf(os.Stderr, "Error: --until: finish|failed|merged|deleted, got %q\n", want)
		os.Exit(1)
	}
	dur, err := parseWaitTimeout(f.values["timeout"])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	base := f.values["project"]
	if base == "" {
		base, err = instanceProjectForCWD(f.values["cwd"])
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
	svc := instances.NewService(paths.Home())
	if _, ok, err := svc.Get(base, id); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	} else if !ok {
		fmt.Fprintf(os.Stderr, "Error: экземпляр %s/%s не найден\n", base, id)
		os.Exit(1)
	}

	in, err := waitInstanceLoop(svc, base, id, want, dur)
	if err == nil {
		printWaitResult(f.bools["json"], in, id)
		return
	}
	if errors.Is(err, errWaitTimeout) {
		state := "?"
		if in != nil {
			state = in.Status
			if in.FinishState != "" {
				state += "/" + in.FinishState
			}
		}
		fmt.Fprintf(os.Stderr, "Error: таймаут %s: %s/%s в состоянии %s (ждали %q)\n",
			dur, base, id, state, want)
		os.Exit(waitExitTimeout)
	}
	fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	os.Exit(1)
}

// errWaitTimeout — состояние не достигнуто за отведённое время.
var errWaitTimeout = errors.New("wait timeout")

// waitInstanceLoop — общий цикл ожидания (CLI wait и instance new --wait).
func waitInstanceLoop(svc *instances.Service, project, id, want string, dur time.Duration) (*instances.Instance, error) {
	deadline := time.Now().Add(dur)
	var last *instances.Instance
	for {
		in, ok, err := svc.Get(project, id)
		if err != nil {
			return last, err
		}
		if ok {
			last = in
			if matchInstanceState(in, want) {
				return in, nil
			}
		}
		if time.Now().After(deadline) {
			return last, errWaitTimeout
		}
		time.Sleep(waitInterval)
	}
}

// matchInstanceState — finish = merged|deleted|finish_state=finished;
// failed = status failed|finish_state=failed.
func matchInstanceState(in *instances.Instance, want string) bool {
	if in == nil {
		return false
	}
	switch want {
	case "finish":
		return in.Status == instances.StatusMerged || in.Status == instances.StatusDeleted ||
			in.FinishState == instances.FinishDone
	case "failed":
		return in.Status == instances.StatusFailed || in.FinishState == instances.FinishFailed
	case "merged":
		return in.Status == instances.StatusMerged
	case "deleted":
		return in.Status == instances.StatusDeleted
	case "done": // --wait: закончил, чем бы это ни кончилось
		return in.Status == instances.StatusMerged || in.Status == instances.StatusDeleted ||
			in.Status == instances.StatusFailed ||
			in.FinishState == instances.FinishDone || in.FinishState == instances.FinishFailed
	}
	return false
}
