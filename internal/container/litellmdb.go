package container

// litellmdb.go — postgres для виртуальных ключей LiteLLM:
// БД — единственное состояние scoped-ключей шлюза. EnsureLitellmDB —
// fail-closed гейт спавна шлюза (шов proxy.PreSpawn): БД нездорова →
// шлюз не перезапускается в обход (иначе ключи/spend молча отвалятся).
//
// Паттерн — egress.go: те же labels/fingerprint/идемпотентность. Все
// вызовы docker идут через seam dockerCmd (docker.go) — тесты не
// трогают реальный docker. Пароль БД — PassFile (0600), генерится при
// первом ensure; в логи/ошибки не попадает.

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// LitellmDBContainerName — имя контейнера БД ключей шлюза.
	LitellmDBContainerName = "godpack-litellm-db"
	// DefaultLitellmDBImage — маленький postgres (тот же класс образов,
	// что и у egress-инфры; пин мажорной версии — schema-совместимость
	// volume при recreate).
	DefaultLitellmDBImage = "postgres:16-alpine"
	// DefaultLitellmDBPort — host-порт на loopback (5432 свободен на
	// машинах без локального postgres; конфликт = понятная ошибка ensure).
	DefaultLitellmDBPort = 5432
	// litellmDBLabel — label контейнера (идентификация/очистка).
	litellmDBLabel = "godpack.litellm-db"
	// litellmDBSpecLabel — fingerprint спеки (image|volume|port|user|db):
	// при смене спеки контейнер пересоздаётся (run-args immutable),
	// данные переживают recreate в volume.
	litellmDBSpecLabel = "godpack.litellm-db.spec"
)

// litellmDBHealthAttempts — сколько раз пробуем pg_isready после
// (пере)запуска (postgres поднимается ~1-3с); var — тесты укорачивают.
var litellmDBHealthAttempts = 20

// LitellmDBSpec — параметры контейнера БД ключей шлюза.
type LitellmDBSpec struct {
	Name     string // имя контейнера; пусто = LitellmDBContainerName
	Image    string // тег образа; пусто = DefaultLitellmDBImage
	Volume   string // host-каталог данных (0700); обязателен
	PassFile string // host-файл пароля (0600); обязателен
	Port     int    // host-порт на 127.0.0.1; 0 = DefaultLitellmDBPort
	User     string // пусто = "litellm"
	DBName   string // пусто = "litellm"
}

// WithDefaults — спека с подставленными дефолтами.
func (s LitellmDBSpec) WithDefaults() LitellmDBSpec {
	if s.Name == "" {
		s.Name = LitellmDBContainerName
	}
	if s.Image == "" {
		s.Image = DefaultLitellmDBImage
	}
	if s.Port <= 0 {
		s.Port = DefaultLitellmDBPort
	}
	if s.User == "" {
		s.User = "litellm"
	}
	if s.DBName == "" {
		s.DBName = "litellm"
	}
	return s
}

// Fingerprint — стабильный хэш спеки для label: смена любого поля =
// пересоздание контейнера (данные в volume не трогаются).
func (s LitellmDBSpec) Fingerprint() string {
	s = s.WithDefaults()
	sum := sha1.Sum([]byte(strings.Join([]string{
		s.Image, s.Volume, strconv.Itoa(s.Port), s.User, s.DBName,
	}, "|")))
	return hex.EncodeToString(sum[:8])
}

// DatabaseURL — DSN для litellm.yaml (database_url) из PassFile.
// Возвращает ошибку, если пароль ещё не сгенерирован (ensure не
// запускался): конфиг шлюза без этого URL не полная миграция.
func (s LitellmDBSpec) DatabaseURL() (string, error) {
	s = s.WithDefaults()
	pass, err := readLitellmDBPass(s.PassFile)
	if err != nil {
		return "", err
	}
	return "postgresql://" + s.User + ":" + pass +
		"@127.0.0.1:" + strconv.Itoa(s.Port) + "/" + s.DBName, nil
}

// EnsureLitellmDB — БД запущена и отвечает pg_isready (идемпотентно).
// Существующий контейнер с той же спекой стартуется, со сменившейся —
// пересоздаётся (volume с данными сохраняется).
func EnsureLitellmDB(spec LitellmDBSpec) error {
	spec = spec.WithDefaults()
	if spec.Volume == "" || spec.PassFile == "" {
		return fmt.Errorf("container: litellm-db: Volume и PassFile обязательны")
	}
	// Каталог данных заранее и 0700: иначе docker создаст root-owned,
	// а backup/очистка с хоста его не прочитают (урок egress LogDir).
	if err := os.MkdirAll(spec.Volume, 0o700); err != nil {
		return fmt.Errorf("container: litellm-db: mkdir %s: %w", spec.Volume, err)
	}
	pass, err := ensureLitellmDBPass(spec.PassFile)
	if err != nil {
		return err
	}

	exists, err := Exists(spec.Name)
	if err != nil {
		return err
	}
	if !exists {
		if err := runLitellmDB(spec, pass); err != nil {
			return err
		}
	} else {
		out, err := dockerCmd("inspect", "-f",
			`{{.State.Running}} {{index .Config.Labels "`+litellmDBSpecLabel+`"}}`, spec.Name)
		if err != nil {
			return fmt.Errorf("container: litellm-db: inspect %s: %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
		}
		fields := strings.Fields(strings.TrimSpace(string(out)))
		running := len(fields) > 0 && fields[0] == "true"
		fp := ""
		if len(fields) > 1 {
			fp = fields[1]
		}
		switch {
		case fp != spec.Fingerprint():
			// Спека сменилась или контейнер создан вне ensure —
			// run-args immutable, конвергируем пересозданием.
			if out, err := dockerCmd("rm", "-f", spec.Name); err != nil {
				return fmt.Errorf("container: litellm-db: rm %s (spec changed): %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
			}
			if err := runLitellmDB(spec, pass); err != nil {
				return err
			}
		case !running:
			if out, err := dockerCmd("start", spec.Name); err != nil {
				return fmt.Errorf("container: litellm-db: start %s: %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
			}
		}
	}
	return waitLitellmDBHealthy(spec)
}

// runLitellmDB — docker run БД на дефолтном bridge с публикацией
// только на loopback (шлюз — host-процесс, сеть агентов ей не нужна;
// из godpack-agents (--internal) она недостижима by design).
func runLitellmDB(spec LitellmDBSpec, pass string) error {
	args := []string{
		"run", "-d",
		"--name", spec.Name,
		"--label", litellmDBLabel + "=1",
		"--label", litellmDBSpecLabel + "=" + spec.Fingerprint(),
		"--restart=unless-stopped",
		"-e", "POSTGRES_USER=" + spec.User,
		"-e", "POSTGRES_PASSWORD=" + pass,
		"-e", "POSTGRES_DB=" + spec.DBName,
		"-v", mount(spec.Volume, "/var/lib/postgresql/data"),
		"-p", "127.0.0.1:" + strconv.Itoa(spec.Port) + ":5432",
		spec.Image,
	}
	if out, err := dockerCmd(args...); err != nil {
		return fmt.Errorf("container: litellm-db: run %s: %w (%s)", spec.Name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// waitLitellmDBHealthy — postgres принимает соединения (pg_isready).
func waitLitellmDBHealthy(spec LitellmDBSpec) error {
	var last error
	for i := 0; i < litellmDBHealthAttempts; i++ {
		out, err := dockerCmd("exec", spec.Name, "pg_isready", "-U", spec.User, "-d", spec.DBName)
		if err == nil {
			return nil
		}
		last = fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(out)))
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("container: litellm-db %s нездоров: %v", spec.Name, last)
}

// LitellmDBStatus — read-only снимок состояния БД для doctor.
type LitellmDBStatus struct {
	Running bool   // контейнер запущен
	Healthy bool   // pg_isready ок
	Detail  string // пояснение при проблеме
}

// LitellmDBStatusOf — статус БД без побочных эффектов (doctor).
func LitellmDBStatusOf(spec LitellmDBSpec) LitellmDBStatus {
	spec = spec.WithDefaults()
	st := LitellmDBStatus{}
	exists, err := Exists(spec.Name)
	if err != nil || !exists {
		st.Detail = "контейнер " + spec.Name + " отсутствует"
		return st
	}
	out, err := dockerCmd("inspect", "-f", "{{.State.Running}}", spec.Name)
	if err != nil {
		st.Detail = "контейнер " + spec.Name + " не читается"
		return st
	}
	st.Running = strings.TrimSpace(string(out)) == "true"
	if !st.Running {
		st.Detail = "контейнер " + spec.Name + " остановлен"
		return st
	}
	if _, err := dockerCmd("exec", spec.Name, "pg_isready", "-U", spec.User, "-d", spec.DBName); err != nil {
		st.Detail = "postgres в " + spec.Name + " не отвечает (pg_isready)"
		return st
	}
	st.Healthy = true
	return st
}

// ensureLitellmDBPass — пароль БД из PassFile; при отсутствии генерит
// (0600, криптослучайный). Смена пароля существующей БД не поддерживается:
// пересоздание volume = новый пароль (документированный recreate).
func ensureLitellmDBPass(path string) (string, error) {
	if pass, err := readLitellmDBPass(path); err == nil {
		return pass, nil
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("container: litellm-db: rand: %w", err)
	}
	pass := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("container: litellm-db: mkdir %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(pass+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("container: litellm-db: write passfile: %w", err)
	}
	return pass, nil
}

func readLitellmDBPass(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("container: litellm-db: нет passfile %s (ensure ещё не запускался): %w", path, err)
	}
	pass := strings.TrimSpace(string(b))
	if pass == "" {
		return "", fmt.Errorf("container: litellm-db: passfile %s пуст", path)
	}
	return pass, nil
}
