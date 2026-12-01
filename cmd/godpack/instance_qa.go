package main

// instance_qa.go — тесты/QA как интеграционный gate (
// порция 6). Команда задаётся `instance.qa_command` или автоопределяется
// (go test / make test / npm test / pytest / cargo test). Отчёт пишется в
// harvest/<instance>/qa-report.md; finish/delete запускают gate до harvest
// и не удаляют worktree при провале (кроме явного --force).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
)

type qaResult struct {
	Command  string
	Skipped  bool
	Passed   bool
	ExitCode int
	Duration time.Duration
	Output   string
	Report   string
}

func detectQACommand(dest string) string {
	if _, err := os.Stat(filepath.Join(dest, "go.mod")); err == nil {
		return "go test ./..."
	}
	if data, err := os.ReadFile(filepath.Join(dest, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(data, &pkg) == nil && strings.TrimSpace(pkg.Scripts["test"]) != "" {
			return "npm test"
		}
	}
	if data, err := os.ReadFile(filepath.Join(dest, "Makefile")); err == nil {
		if regexp.MustCompile(`(?m)^test\s*:`).Match(data) {
			return "make test"
		}
	}
	for _, py := range []string{".venv/bin/pytest", "venv/bin/pytest"} {
		if _, err := os.Stat(filepath.Join(dest, py)); err == nil {
			return py + " -q"
		}
	}
	for _, f := range []string{"pyproject.toml", "pytest.ini", "setup.cfg"} {
		if _, err := os.Stat(filepath.Join(dest, f)); err == nil {
			return "pytest -q"
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "Cargo.toml")); err == nil {
		return "cargo test"
	}
	return ""
}

func runInstanceQA(ctx *ActionContext, rawID string) (qaResult, error) {
	base, root, _, instance, dest, err := resolveInstanceTarget(ctx, rawID)
	if err != nil {
		return qaResult{}, err
	}
	return runQAInDir(ctx, dest, filepath.Join(root, "harvest", instance, "qa-report.md"), instance, base)
}

// runQAInDir — QA-команда в произвольном worktree (ребёнок или parent
// после merge). reportPath задаёт, куда писать отчёт.
func runQAInDir(ctx *ActionContext, dest, reportPath, label, base string) (qaResult, error) {
	var res qaResult
	res.Report = reportPath
	if _, statErr := os.Stat(dest); statErr != nil {
		return res, ctx.Errorf("❌ worktree %s не найден: %v", dest, statErr)
	}
	cmdLine := ""
	if ctx.Config != nil {
		cmdLine = strings.TrimSpace(ctx.Config.Instance.QACommand)
	}
	if cmdLine == "" {
		cmdLine = detectQACommand(dest)
	}
	if cmdLine == "" {
		res.Skipped = true
		_ = writeQAReport(res, base, label, dest, "QA command не найден — gate пропущен (instance.qa_command)")
		ctx.Infof("⚠️ QA %s: команда не найдена — gate пропущен", label)
		return res, nil
	}
	timeout := 600 * time.Second
	if ctx.Config != nil && ctx.Config.Instance.QATimeoutSec > 0 {
		timeout = time.Duration(ctx.Config.Instance.QATimeoutSec) * time.Second
	}
	cctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(cctx, "sh", "-c", cmdLine)
	cmd.Dir = dest
	out, runErr := cmd.CombinedOutput()
	res.Command = cmdLine
	res.Duration = time.Since(start)
	res.Output = string(out)
	if runErr != nil {
		res.Passed = false
		res.ExitCode = -1
		if ee, ok := runErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		}
	} else {
		res.Passed = true
	}
	if err := writeQAReport(res, base, label, dest, ""); err != nil {
		return res, ctx.Errorf("❌ QA report: %v", err)
	}
	if res.Passed {
		ctx.Infof("✅ QA %s: %s (%s)", label, cmdLine, res.Duration.Round(time.Millisecond))
	} else {
		ctx.Infof("❌ QA %s: %s (exit %d, %s)\nreport: %s", label, cmdLine, res.ExitCode, res.Duration.Round(time.Millisecond), res.Report)
	}
	return res, nil
}

func writeQAReport(res qaResult, base, instance, dest, skipReason string) error {
	dir := filepath.Dir(res.Report)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# QA %s\n\n", instance)
	fmt.Fprintf(&b, "- Project: %s\n- Worktree: %s\n- Generated: %s\n", base, dest, time.Now().UTC().Format(time.RFC3339))
	if res.Skipped {
		fmt.Fprintf(&b, "- Status: SKIPPED (%s)\n", skipReason)
	} else {
		fmt.Fprintf(&b, "- Command: `%s`\n- Exit: %d\n- Passed: %v\n- Duration: %s\n",
			res.Command, res.ExitCode, res.Passed, res.Duration.Round(time.Millisecond))
	}
	b.WriteString("\n## Output\n\n```\n")
	out := res.Output
	if len(out) > 200_000 {
		out = out[:200_000] + "\n… (truncated)"
	}
	b.WriteString(out)
	if !strings.HasSuffix(out, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("```\n")
	return os.WriteFile(res.Report, []byte(b.String()), 0o644)
}

// qaGateForFinish возвращает ошибку, если QA провален. Отсутствие команды
// не блокирует: не у каждого проекта есть тесты. Для merged-экземпляра QA
// выполняется в parent: удаляемый child уже влит, интеграционная точка —
// родительский worktree.
func qaGateForFinish(ctx *ActionContext, rawID, finalStatus string, force bool) error {
	var (
		res qaResult
		err error
	)
	if finalStatus == instances.ClaimMerged {
		base, root, _, instance, _, rerr := resolveInstanceTarget(ctx, rawID)
		if rerr != nil {
			return rerr
		}
		parent := ctx.Config.Sessions[base]
		if parent == nil || parent.Path == "" {
			return ctx.Errorf("❌ parent-сессия %q не найдена или без path", base)
		}
		report := filepath.Join(root, "harvest", instance, "qa-parent-report.md")
		res, err = runQAInDir(ctx, parent.Path, report, instance+" (parent)", base)
	} else {
		res, err = runInstanceQA(ctx, rawID)
	}
	if err != nil {
		return err
	}
	if res.Skipped || res.Passed || force {
		return nil
	}
	return ctx.Errorf("❌ QA gate не пройден (%s, exit %d); исправь или повтори с --force\nreport: %s",
		res.Command, res.ExitCode, res.Report)
}
