package main

// container_tmux_bridge_test.go — host-сторона моста tmux (P2.2):
// запросы из per-session run-dir исполняются в хостовом tmux, чужие
// tmux-сессии запрещены, host-run-dir не сканируется.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeBridgeRequest(t *testing.T, dir, op, tmux, keys string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tmux-bridge-test-"+op+"-"+tmux+".json")
	data, err := json.Marshal(tmuxBridgeRequest{Op: op, Tmux: tmux, Keys: keys})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readBridgeResponse(t *testing.T, reqPath string) tmuxBridgeResponse {
	t.Helper()
	data, err := os.ReadFile(reqPath + ".resp")
	if err != nil {
		t.Fatalf("response missing: %v", err)
	}
	var resp tmuxBridgeResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestContainerTmuxBridgeProcessesRequests(t *testing.T) {
	home := isolateHome(t)
	withContainerResolvers(t, home)
	dir := containerRunDirForSession("cont")

	var sendCalls []string
	oldE, oldS := bridgeSessionExists, bridgeSendKeys
	t.Cleanup(func() { bridgeSessionExists, bridgeSendKeys = oldE, oldS })
	bridgeSessionExists = func(name string) bool { return true }
	bridgeSendKeys = func(name, keys string) error {
		sendCalls = append(sendCalls, name+"|"+keys)
		return nil
	}

	existsReq := writeBridgeRequest(t, dir, "exists", "claude-cont", "")
	processContainerTmuxRequests(time.Now())
	resp := readBridgeResponse(t, existsReq)
	if !resp.OK || !resp.Exists {
		t.Fatalf("exists resp = %+v", resp)
	}
	if _, err := os.Stat(existsReq); !os.IsNotExist(err) {
		t.Fatalf("request not consumed: %v", err)
	}

	sendReq := writeBridgeRequest(t, dir, "send_keys", "claude-cont", "2")
	processContainerTmuxRequests(time.Now())
	resp = readBridgeResponse(t, sendReq)
	if !resp.OK {
		t.Fatalf("send resp = %+v", resp)
	}
	if len(sendCalls) != 1 || sendCalls[0] != "claude-cont|2" {
		t.Fatalf("send calls = %v", sendCalls)
	}

	// Чужая tmux-сессия запрещена (изоляция pane'ов).
	badReq := writeBridgeRequest(t, dir, "send_keys", "claude-host", "rm -rf /")
	processContainerTmuxRequests(time.Now())
	resp = readBridgeResponse(t, badReq)
	if resp.OK || !strings.Contains(resp.Error, "forbidden") {
		t.Fatalf("forbidden resp = %+v", resp)
	}
	if len(sendCalls) != 1 {
		t.Fatalf("forbidden request executed: %v", sendCalls)
	}

	// Host-run-dir не сканируется: файл остаётся нетронутым.
	hostReq := writeBridgeRequest(t, filepath.Join(home, ".godpack-run"), "send_keys", "claude-host", "1")
	processContainerTmuxRequests(time.Now())
	if _, err := os.Stat(hostReq); err != nil {
		t.Fatalf("host request must stay untouched: %v", err)
	}
}

func TestContainerTmuxBridgeRejectsSymlinkRunDir(t *testing.T) {
	home := isolateHome(t)
	withContainerResolvers(t, home)
	dir := containerRunDirForSession("cont")

	var sendCalls []string
	oldE, oldS := bridgeSessionExists, bridgeSendKeys
	t.Cleanup(func() { bridgeSessionExists, bridgeSendKeys = oldE, oldS })
	bridgeSessionExists = func(name string) bool { return true }
	bridgeSendKeys = func(name, keys string) error {
		sendCalls = append(sendCalls, name+"|"+keys)
		return nil
	}

	// Контейнер (rw gp-home) переподставил .godpack-run симлинком на
	// чужой host-каталог с «запросом».
	evil := filepath.Join(home, "evil-dir")
	req := writeBridgeRequest(t, evil, "send_keys", "claude-cont", "rm -rf /")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evil, dir); err != nil {
		t.Fatal(err)
	}
	processContainerTmuxRequests(time.Now())
	// Запрос в чужом каталоге не тронут, .resp не создан, send не выполнен.
	if _, err := os.Stat(req); err != nil {
		t.Fatalf("symlinked run-dir request must stay untouched: %v", err)
	}
	if _, err := os.Stat(req + ".resp"); !os.IsNotExist(err) {
		t.Fatalf("response must not be written outside run-dir: %v", err)
	}
	if len(sendCalls) != 0 {
		t.Fatalf("request through symlink executed: %v", sendCalls)
	}

	// Симлинк-ФАЙЛ запроса в честном run-dir тоже не обрабатывается.
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "host-secret.json")
	if err := os.WriteFile(target, []byte(`{"op":"send_keys","tmux":"claude-cont","keys":"x"}`), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "tmux-bridge-link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	processContainerTmuxRequests(time.Now())
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("symlink target must stay untouched: %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("symlink request must stay untouched: %v", err)
	}
	if len(sendCalls) != 0 {
		t.Fatalf("symlink request executed: %v", sendCalls)
	}
}
