package opencode

// launch.go — процесс opencode-сервера на проект (порция 8а):
// один `opencode serve` на workdir, порт из строки listening, реестр по
// workdir, ожидание health. Stop = kill процесса (сессия умрёт с ним;
// история в SQLite переживает рестарт).

import (
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// FindBinary — путь к opencode ("" = не установлен).
func FindBinary() string {
	p, err := exec.LookPath("opencode")
	if err != nil {
		return ""
	}
	return p
}

// listenRe — строка "opencode server listening on http://127.0.0.1:4096".
var listenRe = regexp.MustCompile(`listening on (http://\S+)`)

// Server — живой opencode-сервер проекта.
type Server struct {
	WorkDir string
	Base    string // http://127.0.0.1:<port>
	cmd     *exec.Cmd
}

// registry — серверы по workdir (нормализованному). Ядро держит по
// серверу на проект; рестарт listener'а → реестр пуст, серверы-сироты
// подбираются заново при старте сессии (serve идемпотентен по порту? —
// нет: сирота займёт порт; очистка сирот — TODO порции 8б при вайринге).
var registry = struct {
	sync.Mutex
	byDir map[string]*Server
}{byDir: map[string]*Server{}}

// EnsureServer — поднять сервер для workdir или вернуть живой из
// реестра (health-проверка; мёртвый — перезапуск).
func EnsureServer(workDir string) (*Server, error) {
	bin := FindBinary()
	if bin == "" {
		return nil, fmt.Errorf("opencode не найден в PATH")
	}
	registry.Lock()
	defer registry.Unlock()
	if srv, ok := registry.byDir[workDir]; ok && srv.alive() {
		return srv, nil
	}
	srv, err := spawn(bin, workDir)
	if err != nil {
		return nil, err
	}
	registry.byDir[workDir] = srv
	return srv, nil
}

// alive — процесс жив (если наш) и health отвечает. Для adopt'нутых
// серверов cmd == nil — проверка только по health.
func (s *Server) alive() bool {
	if s.cmd != nil && s.cmd.ProcessState != nil { // уже завершился
		return false
	}
	return NewClient(s.Base).Health() == nil
}

// AdoptServer — подобрать чужой живой сервер по известному base
// (после рестарта listener'а реестр пуст, а сервер opencode жив):
// health-проба; мёртв → false (вызывающий переспаунит).
func AdoptServer(workDir, base string) (*Server, bool) {
	if base == "" || NewClient(base).Health() != nil {
		return nil, false
	}
	srv := &Server{WorkDir: workDir, Base: base}
	registry.Lock()
	registry.byDir[workDir] = srv
	registry.Unlock()
	return srv, true
}

// EnsureServerAdopt — сначала adopt по известному порту (0 = неизвестен),
// затем EnsureServer (реестр/спавн).
func EnsureServerAdopt(workDir string, adoptPort int) (*Server, error) {
	if adoptPort > 0 {
		base := fmt.Sprintf("http://127.0.0.1:%d", adoptPort)
		if srv, ok := AdoptServer(workDir, base); ok {
			return srv, nil
		}
	}
	return EnsureServer(workDir)
}

// spawn — запуск `opencode serve --port 0` в workdir; порт — из вывода
// ("listening on http://…"); ожидание health до 15с.
func spawn(bin, workDir string) (*Server, error) {
	cmd := exec.Command(bin, "serve", "--port", "0", "--hostname", "127.0.0.1")
	cmd.Dir = workDir
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("opencode serve: %w", err)
	}

	// Порт из строки listening (буфер ограничен — лог не раздуваем).
	baseCh := make(chan string, 1)
	go func() {
		defer pw.Close()
		buf := make([]byte, 0, 4096)
		tmp := make([]byte, 1024)
		for {
			n, err := pr.Read(tmp)
			if n > 0 {
				if len(buf) < 4096 {
					buf = append(buf, tmp[:n]...)
					if m := listenRe.FindSubmatch(buf); m != nil {
						baseCh <- string(m[1])
						// Дочитываем поток в никуда — сервер не должен
						// встать на полном pipe.
						go io.Copy(io.Discard, pr)
						return
					}
				}
			}
			if err != nil {
				close(baseCh)
				return
			}
		}
	}()

	var base string
	select {
	case b, ok := <-baseCh:
		if !ok {
			cmd.Process.Kill()
			return nil, fmt.Errorf("opencode serve завершился без строки listening")
		}
		base = b
	case <-time.After(15 * time.Second):
		cmd.Process.Kill()
		return nil, fmt.Errorf("opencode serve: нет listening за 15с")
	}

	srv := &Server{WorkDir: workDir, Base: base, cmd: cmd}
	// health: сервер печатает listening раньше, чем готов отвечать
	cl := NewClient(base)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cl.Health() == nil {
			return srv, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	cmd.Process.Kill()
	return nil, fmt.Errorf("opencode serve: health не поднялся за 15с (%s)", base)
}

// StopServer — убить сервер проекта и убрать из реестра.
func StopServer(workDir string) error {
	registry.Lock()
	defer registry.Unlock()
	srv, ok := registry.byDir[workDir]
	if !ok {
		return nil
	}
	delete(registry.byDir, workDir)
	if srv.cmd != nil && srv.cmd.Process != nil {
		return srv.cmd.Process.Kill()
	}
	return nil
}

// BaseURL — для ядра/тестов.
func (s *Server) BaseURL() string { return s.Base }

// Port — порт из Base (для реестра/диагностики).
func (s *Server) Port() string {
	if i := strings.LastIndex(s.Base, ":"); i >= 0 {
		return s.Base[i+1:]
	}
	return ""
}
