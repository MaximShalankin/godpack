package hooks

// tmux_bridge.go — mode-aware транспорт tmux для hook-процессов
//. Внутри контейнера tmux нет: проверка сессии и
// отправка клавиш делаются файловыми запросами в per-session run-dir
// (gp-home/.godpack-run), а исполняет их host-listener, у которого tmux
// есть. Host-сессии работают напрямую через tmuxx — без изменений.
//
// Протокол: <run-dir>/tmux-bridge-<ns>-<pid>-<rand>.json
// {"op":"exists"|"send_keys","tmux":"...","keys":"..."}
// ответ — тот же путь + ".resp": {"ok":true,"exists":true,"error":""}.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

// timeouts — переменные, чтобы тесты не ждали секунды.
var (
	tmuxBridgeExistsTimeout   = 3 * time.Second
	tmuxBridgeSendKeysTimeout = 5 * time.Second
)

// inContainerProcess — процесс запущен в контейнере (Spec ставит
// GODPACK_CONTAINER=1; /.dockerenv — fallback для ручных запусков).
func inContainerProcess() bool {
	if os.Getenv("GODPACK_CONTAINER") == "1" {
		return true
	}
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

type tmuxBridgeRequest struct {
	Op   string `json:"op"` // exists | send_keys
	Tmux string `json:"tmux"`
	Keys string `json:"keys,omitempty"`
}

type tmuxBridgeResponse struct {
	OK     bool   `json:"ok"`
	Exists bool   `json:"exists,omitempty"`
	Error  string `json:"error,omitempty"`
}

// tmuxExistsForHook — mode-aware SessionExists.
func tmuxExistsForHook(tmuxName string) bool {
	if !inContainerProcess() {
		return tmuxx.SessionExists(tmuxName)
	}
	resp, err := tmuxBridgeCall(tmuxBridgeRequest{Op: "exists", Tmux: tmuxName}, tmuxBridgeExistsTimeout)
	if err != nil {
		// Fail-open: недоступный мост не должен обрывать wait-loop и
		// зачищать состояние AskUserQuestion (live-блокер P2.2).
		logDebug("tmux-bridge: exists %s: %v (fail-open)", tmuxName, err)
		return true
	}
	return resp.Exists
}

// tmuxSendKeysForHook — mode-aware SendKeys.
func tmuxSendKeysForHook(tmuxName, keys string) error {
	if !inContainerProcess() {
		return tmuxx.SendKeys(tmuxName, keys)
	}
	resp, err := tmuxBridgeCall(tmuxBridgeRequest{Op: "send_keys", Tmux: tmuxName, Keys: keys}, tmuxBridgeSendKeysTimeout)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("tmux-bridge: %s", resp.Error)
	}
	return nil
}

// tmuxBridgeCall — запрос + ожидание ответа; файлы после — удаляются.
func tmuxBridgeCall(req tmuxBridgeRequest, timeout time.Duration) (tmuxBridgeResponse, error) {
	var resp tmuxBridgeResponse
	if err := paths.EnsureRunDir(""); err != nil {
		return resp, err
	}
	dir := paths.RunDir()
	name := fmt.Sprintf("tmux-bridge-%d-%d-%s.json", time.Now().UnixNano(), os.Getpid(), randHex(4))
	reqPath := filepath.Join(dir, name)
	respPath := reqPath + ".resp"

	data, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	tmp := reqPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return resp, err
	}
	if err := os.Rename(tmp, reqPath); err != nil {
		return resp, err
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rdata, err := os.ReadFile(respPath)
		if err == nil {
			os.Remove(reqPath)
			os.Remove(respPath)
			if json.Unmarshal(rdata, &resp) != nil {
				return tmuxBridgeResponse{}, fmt.Errorf("tmux-bridge: bad response")
			}
			return resp, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	os.Remove(reqPath)
	return tmuxBridgeResponse{}, fmt.Errorf("tmux-bridge: timeout %s (op=%s)", timeout, req.Op)
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
