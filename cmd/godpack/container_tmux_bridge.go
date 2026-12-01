package main

// container_tmux_bridge.go — host-сторона моста tmux для container-hook'ов
//: в контейнере tmux нет, поэтому хук кладёт запрос
// exists/send_keys в per-session run-dir, а listener исполняет его в
// хостовом tmux. Валидация: запрос принимается только для tmux-сессии
// этой же сессии (по короткому имени или по имени от cwd) — контейнер не
// получает контроль над чужими панелями.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

var (
	tmuxBridgeScanEvery  = 300 * time.Millisecond
	tmuxBridgeStaleAfter = 2 * time.Minute

	// Seams для тестов.
	bridgeSessionExists = tmuxx.SessionExists
	bridgeSendKeys      = tmuxx.SendKeys
)

type tmuxBridgeRequest struct {
	Op   string `json:"op"`
	Tmux string `json:"tmux"`
	Keys string `json:"keys,omitempty"`
}

type tmuxBridgeResponse struct {
	OK     bool   `json:"ok"`
	Exists bool   `json:"exists,omitempty"`
	Error  string `json:"error,omitempty"`
}

// startContainerTmuxBridge — воркер listener'а.
func startContainerTmuxBridge() {
	go func() {
		ticker := time.NewTicker(tmuxBridgeScanEvery)
		defer ticker.Stop()
		for range ticker.C {
			processContainerTmuxRequests(time.Now())
		}
	}()
}

// processContainerTmuxRequests — один проход по run-dir'ам container-сессий.
func processContainerTmuxRequests(now time.Time) {
	cfg := currentConfig()
	if cfg == nil {
		return
	}
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		dir := containerRunDirForSession(name)
		if dir == "" {
			continue
		}
		//: lstat-проверка run-dir (общий хелпер мостов).
		if !containerRunDirReal(dir, "tmux-bridge") {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			base := e.Name()
			// symlink-файл запроса тоже пропускаем: listener не должен
			// читать/удалять произвольные host-файлы по ссылке.
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !strings.HasPrefix(base, "tmux-bridge-") {
				continue
			}
			path := filepath.Join(dir, base)
			if strings.HasSuffix(base, ".resp") || strings.HasSuffix(base, ".tmp") {
				if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > tmuxBridgeStaleAfter {
					os.Remove(path)
				}
				continue
			}
			if !strings.HasSuffix(base, ".json") {
				continue
			}
			handleContainerTmuxRequest(name, info, path)
		}
	}
}

func handleContainerTmuxRequest(session string, info *SessionInfo, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var req tmuxBridgeRequest
	resp := tmuxBridgeResponse{}
	if err := json.Unmarshal(data, &req); err != nil {
		resp.Error = "bad request"
	} else if !allowedTmuxForSession(session, info, req.Tmux) {
		resp.Error = "forbidden tmux session"
	} else {
		switch req.Op {
		case "exists":
			resp.OK = true
			resp.Exists = bridgeSessionExists(req.Tmux)
		case "send_keys":
			if err := bridgeSendKeys(req.Tmux, req.Keys); err != nil {
				resp.Error = err.Error()
			} else {
				resp.OK = true
			}
		default:
			resp.Error = "unknown op"
		}
	}
	out, err := json.Marshal(resp)
	if err == nil {
		tmp := path + ".resp.tmp"
		if os.WriteFile(tmp, out, 0600) == nil {
			os.Rename(tmp, path+".resp")
		}
	}
	os.Remove(path)
}

// allowedTmuxForSession — запрос только к своей tmux-сессии: короткое имя
// или имя от cwd (ResolveTmuxSessionName пробует оба).
func allowedTmuxForSession(session string, info *SessionInfo, tmuxName string) bool {
	if tmuxName == "" {
		return false
	}
	if tmuxName == sessions.Name(session) {
		return true
	}
	return info != nil && info.Path != "" && tmuxName == sessions.Name(info.Path)
}
