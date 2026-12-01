package container

// docker.go — lifecycle контейнера сессии: проверка
// docker, ensure running, stop, список контейнеров по label. Все вызовы
// docker идут через seam dockerCmd — тесты не трогают реальный docker.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// SessionLabel — label, которым помечается контейнер сессии.
const SessionLabel = "godpack.session"

// seam'ы для тестов.
var (
	dockerCmd = func(args ...string) ([]byte, error) {
		bin, ok := dockerExecutable()
		if !ok {
			return nil, fmt.Errorf("docker CLI не найден")
		}
		cmd := exec.Command(bin, args...)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		return out.Bytes(), err
	}
	lookPath = exec.LookPath
)

// dockerExecutable — путь к docker CLI. launchd-listener часто имеет
// PATH=/usr/bin:/bin:/usr/sbin:/sbin, поэтому после LookPath проверяем
// стандартные пути Docker Desktop (live P1.3: /new падал с «docker not
// found» из listener'а, хотя из shell всё работало).
func dockerExecutable() (string, bool) {
	if env := strings.TrimSpace(os.Getenv("GODPACK_DOCKER_BIN")); env != "" {
		if fi, err := os.Stat(env); err == nil && !fi.IsDir() {
			return env, true
		}
	}
	if p, err := lookPath("docker"); err == nil {
		return p, true
	} else if !errors.Is(err, exec.ErrNotFound) {
		return "", false
	}
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".docker", "bin", "docker"))
	}
	candidates = append(candidates,
		"/usr/local/bin/docker",
		"/opt/homebrew/bin/docker",
		"/Applications/Docker.app/Contents/Resources/bin/docker",
	)
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, true
		}
	}
	return "", false
}

// Available — docker CLI есть и демон отвечает. Ошибка — понятная, только
// для container-сессии: host-сессии докер не требуют.
func Available() error {
	if _, ok := dockerExecutable(); !ok {
		return fmt.Errorf("container: docker CLI не найден (PATH и стандартные пути Docker Desktop)")
	}
	out, err := dockerCmd("info", "--format", "{{.ServerVersion}}")
	if err != nil {
		return fmt.Errorf("container: docker daemon недоступен: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// EnsureRunning — контейнер существует и запущен; иначе создаётся
// (docker run -d + runArgs) или стартуется.
func EnsureRunning(runArgs []string) error {
	name := containerNameFromRunArgs(runArgs)
	if name == "" {
		return fmt.Errorf("container: в run-args нет --name")
	}
	out, err := dockerCmd("inspect", "-f", "{{.State.Running}}", name)
	if err != nil {
		if !strings.Contains(string(out), "No such") {
			return fmt.Errorf("container: inspect %s: %w (%s)", name, err, strings.TrimSpace(string(out)))
		}
		if out, err := dockerCmd(append([]string{"run", "-d"}, runArgs...)...); err != nil {
			return fmt.Errorf("container: run %s: %w (%s)", name, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if strings.TrimSpace(string(out)) == "true" {
		return nil
	}
	if out, err := dockerCmd("start", name); err != nil {
		return fmt.Errorf("container: start %s: %w (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Exists — контейнер с таким полным именем существует (любое состояние).
// Объектная проверка через ps, НЕ разбор текста ошибок inspect/rm: docker
// Desktop отвечает "No such object"/template error вместо канонического
// "No such container" (два дефекта приёмки). ps на отсутствующее
// имя — пустой вывод без ошибки.
func Exists(fullName string) (bool, error) {
	out, err := dockerCmd("ps", "-a", "--filter", "name=^"+fullName+"$", "--format", "{{.Names}}")
	if err != nil {
		return false, fmt.Errorf("container: ps для %s: %w (%s)", fullName, err, strings.TrimSpace(string(out)))
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == fullName {
			return true, nil
		}
	}
	return false, nil
}

// Stop — удаляет контейнер сессии (docker rm -f). Отсутствие — не ошибка:
// stop идемпотентен, процесс внутри контейнера переживает смерть
// exec-клиента, поэтому tmux kill недостаточно. После rm проверяет
// исчезновение объектной проверкой: тихий неуспех rm — это
// orphan-контейнер, поэтому ошибка возвращается явно.
func Stop(name string) error {
	full := ContainerName(name)
	exists, err := Exists(full)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if out, err := dockerCmd("rm", "-f", full); err != nil {
		return fmt.Errorf("container: rm %s: %w (%s)", full, err, strings.TrimSpace(string(out)))
	}
	still, err := Exists(full)
	if err != nil {
		return err
	}
	if still {
		return fmt.Errorf("container: %s не исчез после docker rm -f", full)
	}
	return nil
}

// ListSessions — значения label godpack.session у ЗАПУЩЕННЫХ контейнеров.
// Остановленный контейнер для doctor — «сессия без контейнера»; -a здесь
// скрывал бы это (P1.3 live-e2e).
func ListSessions() ([]string, error) {
	out, err := dockerCmd("ps", "--filter", "label="+SessionLabel,
		"--format", `{{.Label "`+SessionLabel+`"}}`)
	if err != nil {
		return nil, fmt.Errorf("container: list: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	var sessions []string
	for _, line := range strings.Split(string(out), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			sessions = append(sessions, s)
		}
	}
	sort.Strings(sessions)
	return sessions, nil
}

// ContainerNetworks — сети, к которым подключён контейнер (doctor,
// : детект network-mismatch при миграции на egress=proxy).
func ContainerNetworks(name string) ([]string, error) {
	out, err := dockerCmd("inspect", "-f",
		"{{range $k, $_ := .NetworkSettings.Networks}}{{$k}} {{end}}", name)
	if err != nil {
		return nil, fmt.Errorf("container: inspect networks %s: %w (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return strings.Fields(strings.TrimSpace(string(out))), nil
}

// Classify — сверка контейнеров с конфигом: orphans = контейнер есть, а
// сессии в конфиге нет; missing = сессия контейнерная, а контейнера нет.
// Чистая функция (тестируется без docker).
func Classify(containerSessions, configured []string) (orphans, missing []string) {
	have := make(map[string]bool, len(containerSessions))
	for _, s := range containerSessions {
		have[s] = true
	}
	want := make(map[string]bool, len(configured))
	for _, s := range configured {
		want[s] = true
		if !have[s] {
			missing = append(missing, s)
		}
	}
	for _, s := range containerSessions {
		if !want[s] {
			orphans = append(orphans, s)
		}
	}
	sort.Strings(orphans)
	sort.Strings(missing)
	return orphans, missing
}

// containerNameFromRunArgs — значение --name из docker run args.
func containerNameFromRunArgs(args []string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--name" {
			return args[i+1]
		}
	}
	return ""
}
