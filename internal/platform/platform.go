// Package platform owns listener service management: launchd on macOS,
// systemd (user units) on Linux. Single source of truth for install and
// status — setup and doctor both call it (; ранее логика
// дублировалась в service.go и doctor).
package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// Manager names the service manager detected on this machine.
type Manager string

const (
	Launchd Manager = "launchd"
	Systemd Manager = "systemd"
)

// Label is the launchd job label and the systemd unit name. One per
// machine: the label is global, so every contour (and every isolated
// run) addresses the same job.
const Label = "com.godpack"

// runCmd is the single seam for external commands: tests replace it so
// the guards below never touch a live launchd/systemd.
var runCmd = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// Status is the factual service state; presentation (doctor output,
// web UI) is built on top of it.
type Status struct {
	Manager     Manager
	Installed   bool
	Running     bool
	StartHint   string // как запустить, если установлен, но не работает
	InstallHint string // как установить, если не установлен
}

// Detect returns the service manager for this OS: launchd when /Library
// exists (macOS), otherwise systemd (Linux).
func Detect() Manager {
	if _, err := os.Stat("/Library"); err == nil {
		return Launchd
	}
	return Systemd
}

// PlistPath returns the launchd plist location (~Library/LaunchAgents).
func PlistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", "com.godpack.plist")
}

// SystemdUnitPath returns the systemd user unit location.
func SystemdUnitPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "systemd", "user", "godpack.service")
}

// Install writes the service unit and starts it for the detected manager.
func Install(binPath string) error {
	//: an isolated run has no right to install or replace the
	// machine-wide service. The label is global, so the plist written
	// under a temporary $HOME would hijack the live listener of another
	// contour on the next unload/load. Isolation is detected by the
	// overridden data root (GODPACK_HOME/TGTMUX_HOME) — scratch runs
	// always set it; start the listener directly for isolation.
	if paths.Isolated() {
		fmt.Println("ℹ️  service install skipped: GODPACK_HOME/TGTMUX_HOME is set (isolated run; start the listener directly with `godpack listen`)")
		return nil
	}
	home, _ := os.UserHomeDir()
	if Detect() == Launchd {
		return installLaunchd(home, binPath)
	}
	return installSystemd(home, binPath)
}

// Current reports the current service state for the detected manager.
func Current() Status {
	if Detect() == Launchd {
		return statusLaunchd()
	}
	return statusSystemd()
}

func installLaunchd(home, binPath string) error {
	plistPath := PlistPath()

	//: unload/load address the job by label globally. If a job
	// with our label is already loaded, only take it over when it is
	// backed by the plist of THIS contour ($HOME/Library/LaunchAgents).
	// A job from another home (e.g. a scratch $HOME) stays untouched:
	// replacing it would repoint the live listener into the scratch.
	if loaded, jobPath := launchdJobPlist(); loaded && !samePath(jobPath, plistPath) {
		return foreignJobError(Label, plistPath, jobPath)
	}

	plistDir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(plistDir, 0755); err != nil {
		return fmt.Errorf("failed to create LaunchAgents dir: %w", err)
	}

	logPath := paths.File(".godpack.log") // Р3.2: дата-путь через GODPACK_HOME

	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.godpack</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>listen</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>%s</string>
    <key>StandardErrorPath</key>
    <string>%s</string>
</dict>
</plist>
`, binPath, logPath, logPath)

	if err := os.WriteFile(plistPath, []byte(plist), 0644); err != nil {
		return fmt.Errorf("failed to write plist: %w", err)
	}

	// Unload if exists, then load (the guard above proved the loaded
	// job, if any, is ours).
	runCmd("launchctl", "unload", plistPath)
	if _, err := runCmd("launchctl", "load", plistPath); err != nil {
		return fmt.Errorf("failed to load service: %w", err)
	}

	fmt.Println("✅ Service installed and started (launchd)")
	return nil
}

// launchdJobPlist reports whether the Label job is loaded and, when
// launchd reveals it, the plist file backing that job. Read-only: the
// guard never bootouts/bootstraps or loads anything.
func launchdJobPlist() (loaded bool, plistPath string) {
	if _, err := runCmd("launchctl", "list", Label); err != nil {
		return false, ""
	}
	out, err := runCmd("launchctl", "print", fmt.Sprintf("gui/%d/%s", os.Getuid(), Label))
	if err != nil {
		// Loaded but not introspectable: treat as foreign — refuse in
		// the caller instead of guessing ownership.
		return true, ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "path = "); ok {
			return true, strings.TrimSpace(v)
		}
	}
	return true, ""
}

// foreignJobError explains a refused takeover. Empty jobPath
// means the running job could not be traced to a plist. Label — фактический
// job (: отказ воркеру аддона не должен читаться как «listener
// com.godpack» — хардкод Label вводил в заблуждение).
func foreignJobError(label, wantPath, jobPath string) error {
	where := jobPath
	if where == "" {
		where = "an unknown plist"
	}
	return fmt.Errorf("refusing to replace the job of another contour: %q is already loaded from %s, not %s; for isolated runs start `godpack listen` directly", label, where, wantPath)
}

// samePath compares paths after best-effort symlink resolution (scratch
// homes under /tmp vs /private/tmp on macOS).
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	return paths.ResolveBestEffort(a) == paths.ResolveBestEffort(b)
}

// SystemdUnit renders the user unit for binPath. Single source of truth
// for the unit template: the offline installer
// (scripts/offline/install.sh) embeds the same text, guarded by
// TestOfflineInstallerUnitInSync.
// Use %%h to escape % for fmt.Sprintf - systemd will receive %h (home directory)
func SystemdUnit(binPath string) string {
	return fmt.Sprintf(`[Unit]
Description=godpack
After=network.target

[Service]
ExecStart=%s listen
Restart=always
RestartSec=10
WorkingDirectory=%%h

[Install]
WantedBy=default.target
`, binPath)
}

func installSystemd(home, binPath string) error {
	servicePath := SystemdUnitPath()

	// (Linux counterpart): enable/start address the unit by name
	// in the shared user manager. A loaded unit backed by another
	// fragment (a different $HOME or /etc) belongs to another contour —
	// don't overwrite or restart it.
	if loaded, unitPath := systemdLoadedFragment(); loaded && !samePath(unitPath, servicePath) {
		return foreignJobError(Label, servicePath, unitPath)
	}

	serviceDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(serviceDir, 0755); err != nil {
		return fmt.Errorf("failed to create systemd dir: %w", err)
	}

	if err := os.WriteFile(servicePath, []byte(SystemdUnit(binPath)), 0644); err != nil {
		return fmt.Errorf("failed to write service file: %w", err)
	}

	// Reload and start
	runCmd("systemctl", "--user", "daemon-reload")
	runCmd("systemctl", "--user", "enable", "godpack")
	if _, err := runCmd("systemctl", "--user", "start", "godpack"); err != nil {
		return fmt.Errorf("failed to start service: %w", err)
	}

	fmt.Println("✅ Service installed and started (systemd)")
	return nil
}

// systemdLoadedFragment returns the FragmentPath of the loaded unit.
// Not loaded / systemd unavailable — (false, ""): don't block.
func systemdLoadedFragment() (loaded bool, unitPath string) {
	out, err := runCmd("systemctl", "--user", "show", "godpack", "-p", "FragmentPath")
	if err != nil {
		return false, ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "FragmentPath="); ok {
			if v = strings.TrimSpace(v); v != "" {
				return true, v
			}
		}
	}
	return false, ""
}

func statusLaunchd() Status {
	st := Status{
		Manager:     Launchd,
		StartHint:   "launchctl load ~/Library/LaunchAgents/com.godpack.plist",
		InstallHint: "godpack setup <token> (or manually create plist)",
	}
	if _, err := os.Stat(PlistPath()); err == nil {
		st.Installed = true
		if _, err := runCmd("launchctl", "list", Label); err == nil {
			st.Running = true
		}
		return st
	}
	//: headless-развёртывания (mac mini) ставят system
	// LaunchDaemon /Library/LaunchDaemons — gui-домена на такой машине
	// может не быть вовсе. Статус system-домена без sudo не читается —
	// показываем хотя бы установку (running — по sudo -n, если доступен).
	daemonPlist := filepath.Join("/Library/LaunchDaemons", Label+".plist")
	if _, err := os.Stat(daemonPlist); err == nil {
		st.Installed = true
		st.StartHint = "sudo launchctl kickstart -k system/" + Label
		st.InstallHint = ""
		if _, err := runCmd("sudo", "-n", "launchctl", "print", "system/"+Label); err == nil {
			st.Running = true
		}
	}
	return st
}

func statusSystemd() Status {
	st := Status{
		Manager:     Systemd,
		StartHint:   "systemctl --user start godpack",
		InstallHint: "godpack setup <token> (or manually create service)",
	}
	if output, err := runCmd("systemctl", "--user", "is-active", "godpack"); err == nil && strings.TrimSpace(string(output)) == "active" {
		st.Installed = true
		st.Running = true
		return st
	}
	if _, err := os.Stat(SystemdUnitPath()); err == nil {
		st.Installed = true
	}
	return st
}
