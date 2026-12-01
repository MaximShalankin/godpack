package platform

// ensure.go — единый владелец launchd-хирургии: EnsureJob /
// StopJob / JobInfo. Раньше 8 shell-скриптов делали bootout/bootstrap/
// kickstart inline независимо (deploy.sh, litellm-*.sh, …), что дало
///093/094: гонка bootout→bootstrap, выгруженный шлюз после
// set -e и stale-джобы после kickstart. Теперь скрипты зовут CLI-шов
// `godpack platform ensure-job`, а вся хирургия и ожидания живут здесь.
//
// инвариант сохранён: чужой job (plist другого контура) не
// трогаем — EnsureJob отказывается, если загруженный job бэкедится другим
// plist'ом. Изолированный прогон (GODPACK_HOME/TGTMUX_HOME) с боевым
// launchctl тоже отказывается; тесты подменяют бинарарь launchctl через
// GODPACK_LAUNCHCTL.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// EnsureOptions — параметры launchd-хирургии. Нулевое значение: gui-домен
// текущего пользователя (с фолбэком user/<uid> на headless-хостах,
// ), без sudo, без принудительного рестарта.
type EnsureOptions struct {
	// Domain — "gui" (по умолчанию; headless-фолбэк user/<uid> —)
	// или "system" (mac mini).
	Domain string
	// Sudo — звать launchctl через `sudo -n` (system-домен).
	Sudo bool
	// Restart — job загружен, но его нужно перезапустить (bootout →
	// bootstrap → kickstart). Без флага живой job — no-op.
	Restart bool
}

// JobInfo — снимок состояния job'а в домене (launchctl print).
type JobInfo struct {
	Loaded       bool   `json:"loaded"`
	PID          int    `json:"pid,omitempty"`
	LastExitCode int    `json:"last_exit_code,omitempty"`
	PlistPath    string `json:"plist_path,omitempty"`
	// Domain — домен, в котором job найден (: gui/<uid> или
	// user/<uid>). Пуст, если job не загружен.
	Domain string `json:"domain,omitempty"`
}

// sleepFn и launchctlBinFn — швы для тестов (гонки мокаются без
// реальных ожиданий). Бинарарь launchctl переопределяется GODPACK_LAUNCHCTL
// или LAUNCHCTL (та же переменная, что у litellm-*-скриптов) — так
// scratch-прогоны деплоя не трогают живой launchd.
var (
	sleepFn        = time.Sleep
	launchctlBinFn = func() string {
		for _, k := range []string{"GODPACK_LAUNCHCTL", "LAUNCHCTL"} {
			if v := os.Getenv(k); v != "" {
				return v
			}
		}
		return "launchctl"
	}
	launchctlEnvSet = func() bool {
		return os.Getenv("GODPACK_LAUNCHCTL") != "" || os.Getenv("LAUNCHCTL") != ""
	}
)

const (
	ensureBootoutWait = 15 * time.Second // ждать исчезновения job'а из домена
	ensureBootoutTick = 250 * time.Millisecond
	ensureBootRetries = 5 // bootstrap с ретраями (гонка bootout→bootstrap)
	ensureBootBackoff = 1 * time.Second
)

// EnsureJob гарантирует, что job label загружен в домен и запущен.
// Идемпотентно: живой job → no-op (без Restart). Ошибка возвращается
// вызывающему; хелс-фразы печатает здесь же.
func EnsureJob(label, plistPath string) error {
	return EnsureJobOpts(label, plistPath, EnsureOptions{})
}

// EnsureJobOpts — EnsureJob с параметрами (домен/sudo/рестарт).
func EnsureJobOpts(label, plistPath string, o EnsureOptions) error {
	if err := surgeryAllowed(); err != nil {
		return err
	}
	if Detect() != Launchd {
		return fmt.Errorf("platform.EnsureJob: systemd не поддерживается (EnsureUnit-заглушка)")
	}
	domains, err := ensureDomains(o)
	if err != nil {
		return err
	}

	info := JobInfoOf(label, o)
	if info.Loaded {
		//: чужой job не трогаем — только если он бэкедится нашим
		// plist'ом (или путь не виден, как у Install — тогда отказ).
		if info.PlistPath == "" || !samePath(info.PlistPath, plistPath) {
			return foreignJobError(label, plistPath, info.PlistPath)
		}
		if !o.Restart {
			fmt.Printf("✅ job %s: уже загружен (pid %d)\n", label, info.PID)
			return nil
		}
		// Домен «запоминается»: job живёт там, где найден, — рестарт не
		// пытается снова в gui/<uid> на headless-хосте.
		domains = domainOrder(domains, info.Domain)
		if err := bootOut(o, domains, plistPath, label); err != nil {
			return err
		}
	}
	domain, err := bootStrap(o, domains, plistPath, label)
	if err != nil {
		return err
	}
	target := domain + "/" + label
	info = JobInfoOf(label, o)
	if !info.Loaded {
		return fmt.Errorf("job %s: bootstrap прошёл, но job не появился в домене %s", label, domain)
	}
	if _, err := runLaunchd(o, "kickstart", target); err != nil {
		return fmt.Errorf("job %s: kickstart %s: %w", label, target, err)
	}
	fmt.Printf("✅ job %s: загружен и запущен (%s)\n", label, domain)
	return nil
}

// StopJob выгружает job из домена и ждёт его исчезновения (KeepAlive
// больше не поднимет процесс). Отсутствующий job — no-op.
func StopJob(label, plistPath string, o EnsureOptions) error {
	if err := surgeryAllowed(); err != nil {
		return err
	}
	if Detect() != Launchd {
		return fmt.Errorf("platform.StopJob: systemd не поддерживается")
	}
	domains, err := ensureDomains(o)
	if err != nil {
		return err
	}
	info := JobInfoOf(label, o)
	if !info.Loaded {
		fmt.Printf("✅ job %s: не загружен (ничего не делаем)\n", label)
		return nil
	}
	if info.PlistPath != "" && !samePath(info.PlistPath, plistPath) {
		return foreignJobError(label, plistPath, info.PlistPath)
	}
	if err := bootOut(o, domains, plistPath, label); err != nil {
		return err
	}
	fmt.Printf("✅ job %s: выгружен из домена %s\n", label, info.Domain)
	return nil
}

// JobInfoOf — read-only снимок job'а (launchctl print). Никакой хирургии.
// Домен user-области опрашивается по кандидатам gui/<uid> → user/<uid>
// (: на headless-хосте job живёт в user/<uid>).
func JobInfoOf(label string, o EnsureOptions) JobInfo {
	domains, err := ensureDomains(o)
	if err != nil {
		return JobInfo{}
	}
	for _, domain := range domains {
		out, err := runLaunchd(o, "print", domain+"/"+label)
		if err != nil {
			continue
		}
		info := JobInfo{Loaded: true, Domain: domain}
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if v, ok := strings.CutPrefix(line, "pid = "); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					info.PID = n
				}
			}
			if v, ok := strings.CutPrefix(line, "last exit code = "); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					info.LastExitCode = n
				}
			}
			if v, ok := strings.CutPrefix(line, "path = "); ok {
				info.PlistPath = strings.TrimSpace(v)
			}
		}
		return info
	}
	return JobInfo{}
}

// JobStatusJSON — CLI-шов: снимок job'а одним JSON (гейт деплоя).
func JobStatusJSON(label string, o EnsureOptions) string {
	data, _ := json.Marshal(JobInfoOf(label, o))
	return string(data)
}

// --- внутренние помощники ---

// surgeryAllowed — изолированный прогон с боевым launchctl не имеет права
// на машинную хирургию; GODPACK_LAUNCHCTL (тестовый фейк)
// снимает запрет.
func surgeryAllowed() error {
	if paths.Isolated() && !launchctlEnvSet() {
		return fmt.Errorf("launchd-хирургия в изолированном прогоне (GODPACK_HOME/TGTMUX_HOME) запрещена; для тестов подмените бинарарь через GODPACK_LAUNCHCTL")
	}
	return nil
}

// ensureDomains — домены-кандидаты в порядке попыток. Для user-области
// это gui/<uid> (Aqua-сессия) и user/<uid> (: на headless-хосте
// gui-домена нет, launchctl отвечает 125 «Domain does not support
// specified action» — тогда job бутстрапится в user/<uid>). Поведение на
// GUI-машинах не меняется: gui первый, при успехе остальные не трогаются.
func ensureDomains(o EnsureOptions) ([]string, error) {
	switch o.Domain {
	case "", "gui":
		uid := os.Getuid()
		return []string{fmt.Sprintf("gui/%d", uid), fmt.Sprintf("user/%d", uid)}, nil
	case "system":
		return []string{"system"}, nil
	default:
		return nil, fmt.Errorf("неизвестный домен %q (gui|system)", o.Domain)
	}
}

// domainOrder — ставит известный домен job'а первым, остальные сохраняет
// (фолбэк bootout/kickstart — на оба).
func domainOrder(domains []string, known string) []string {
	out := make([]string, 0, len(domains))
	seen := false
	for _, d := range domains {
		if d == known {
			seen = true
			out = append([]string{d}, out...)
			continue
		}
		out = append(out, d)
	}
	if !seen {
		return domains
	}
	return out
}

// domainUnavailable — launchd отказал сам домен, а не операцию: на
// headless-хосте нет gui/<uid> (exit 125 «Domain does not support
// specified action»). Ретраи в такой домен бессмысленны —
// переключаемся на следующий кандидат.
func domainUnavailable(out []byte, err error) bool {
	if err == nil {
		return false
	}
	if strings.Contains(string(out), "Domain does not support specified action") {
		return true
	}
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 125
}

// bootstrapErrText — текст ошибки вместе с ответом launchctl (первая
// строка вывода): причина («Bootstrap failed: 125: Domain does not
// support specified action») важнее голого «exit status 125».
func bootstrapErrText(err error, out []byte) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if line := firstLine(out); line != "" && !strings.Contains(msg, line) {
		msg += " — " + line
	}
	return msg
}

func firstLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// runLaunchd — запуск launchctl с учётом sudo-префикса. Когда launchctl
// подменён (GODPACK_LAUNCHCTL/LAUNCHCTL — тесты, scratch-прогоны), sudo
// не применяется: мок симулирует launchd целиком и root ему не нужен —
// scratch-прогоны system-домена работают без passwordless
// sudo. В боевом режиме (без подмены) префикс прежний.
func runLaunchd(o EnsureOptions, args ...string) ([]byte, error) {
	argv := []string{}
	if o.Sudo && !launchctlEnvSet() {
		argv = append(argv, "sudo", "-n")
	}
	argv = append(argv, launchctlBinFn())
	argv = append(argv, args...)
	return runCmd(argv[0], argv[1:]...)
}

// bootOut — выгрузить job и дождаться исчезновения из домена (stale
// LWCR после kickstart —: bootstrap в занятый домен молча
// проваливается). bootout повторяется на каждом тике: «залипший» job
// может проигнорировать первый вызов. Пытает все домены-кандидаты
// (: job может жить в user/<uid>, а не в gui/<uid>).
func bootOut(o EnsureOptions, domains []string, plistPath, label string) error {
	deadline := time.Now().Add(ensureBootoutWait)
	for time.Now().Before(deadline) {
		stillLoaded := false
		for _, domain := range domains {
			target := domain + "/" + label
			if _, err := runLaunchd(o, "bootout", target); err != nil {
				// Некоторые версии launchd принимают только domain+plist.
				runLaunchd(o, "bootout", domain, plistPath)
			}
			out, err := runLaunchd(o, "print", target)
			if err == nil && jobPrintLoaded(out) {
				stillLoaded = true
			}
		}
		if !stillLoaded {
			return nil
		}
		sleepFn(ensureBootoutTick)
	}
	return fmt.Errorf("job %s: не покинул домен %s за %s (bootout)", label, strings.Join(domains, "/"), ensureBootoutWait)
}

// jobPrintLoaded — вывод print может быть пустым при успехе bootout;
// загруженным считаем только непустый успешный вывод.
func jobPrintLoaded(out []byte) bool {
	return len(strings.TrimSpace(string(out))) > 0
}

// bootStrap — загрузить plist в домен с ретраями (гонка выгрузки старого
// job'а —: bootstrap сразу после bootout может упасть). Возвращает
// домен, принявший job. Отказ самого домена (headless: нет gui/<uid>,
// ) переключает на следующий кандидат без лишних ретраев; прочие
// ошибки ретраятся в первом домене и наружу, как раньше. Если отказали все
// кандидаты — ошибка перечисляет каждую попытку.
func bootStrap(o EnsureOptions, domains []string, plistPath, label string) (string, error) {
	var attempts []string
	for i, domain := range domains {
		var lastErr error
		var lastOut []byte
		unavailable := false
		for r := 0; r < ensureBootRetries; r++ {
			out, err := runLaunchd(o, "bootstrap", domain, plistPath)
			if err == nil {
				return domain, nil
			}
			lastErr, lastOut = err, out
			if domainUnavailable(out, err) {
				unavailable = true
				break // домен недоступен — ретраи бессмысленны
			}
			sleepFn(ensureBootBackoff)
		}
		attempts = append(attempts, fmt.Sprintf("%s %s: %v", domain, plistPath, bootstrapErrText(lastErr, lastOut)))
		if !unavailable && i < len(domains)-1 {
			// Обычный сбой (гонка и т.п.) — не распыляемся на
			// остальные домены, поведение прежнее.
			break
		}
	}
	return "", fmt.Errorf("job %s: bootstrap: %s", label, strings.Join(attempts, "; "))
}
