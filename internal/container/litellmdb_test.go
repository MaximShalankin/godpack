package container

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dbSpec — спека на tmp-каталогах теста (volume/passfile трогают FS).
func dbSpec(t *testing.T) LitellmDBSpec {
	t.Helper()
	dir := t.TempDir()
	return LitellmDBSpec{
		Volume:   filepath.Join(dir, "data"),
		PassFile: filepath.Join(dir, "db.pass"),
	}
}

func TestLitellmDBSpecDefaults(t *testing.T) {
	s := LitellmDBSpec{}.WithDefaults()
	if s.Name != LitellmDBContainerName || s.Image != DefaultLitellmDBImage ||
		s.Port != DefaultLitellmDBPort || s.User != "litellm" || s.DBName != "litellm" {
		t.Fatalf("defaults = %+v", s)
	}
	custom := LitellmDBSpec{Name: "n", Image: "i", Port: 15432, User: "u", DBName: "d"}
	if got := custom.WithDefaults(); got != custom {
		t.Fatalf("explicit fields must survive: %+v", got)
	}
}

func TestLitellmDBFingerprint(t *testing.T) {
	base := LitellmDBSpec{}
	if (LitellmDBSpec{Image: "postgres:17-alpine"}).Fingerprint() == base.Fingerprint() {
		t.Fatal("image change must change fingerprint")
	}
	if (LitellmDBSpec{Port: 15432}).Fingerprint() == base.Fingerprint() {
		t.Fatal("port change must change fingerprint")
	}
	explicit := LitellmDBSpec{Name: LitellmDBContainerName, Image: DefaultLitellmDBImage,
		Port: DefaultLitellmDBPort, User: "litellm", DBName: "litellm"}
	if explicit.Fingerprint() != base.Fingerprint() {
		t.Fatal("explicit defaults must match empty-spec fingerprint")
	}
}

func TestEnsureLitellmDBCreates(t *testing.T) {
	spec := dbSpec(t)
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		return nil, nil // ps: нет контейнера; run/exec — ок
	}, okLook)
	if err := EnsureLitellmDB(spec); err != nil {
		t.Fatalf("EnsureLitellmDB: %v", err)
	}
	var ran, healthy bool
	for _, c := range *calls {
		if strings.HasPrefix(c, "run -d ") {
			ran = true
			for _, want := range []string{
				"--name " + LitellmDBContainerName,
				"--restart=unless-stopped",
				"POSTGRES_USER=litellm",
				"-v " + spec.Volume + ":/var/lib/postgresql/data",
				"-p 127.0.0.1:5432:5432",
				DefaultLitellmDBImage,
			} {
				if !strings.Contains(c, want) {
					t.Errorf("run args missing %q: %s", want, c)
				}
			}
			// Порт — только loopback: из сети агентов (--internal) БД
			// недостижима, публикации на 0.0.0.0 быть не должно.
			if strings.Contains(c, "-p 5432") || strings.Contains(c, "-p 0.0.0.0") {
				t.Errorf("port must bind to 127.0.0.1 only: %s", c)
			}
		}
		if strings.HasPrefix(c, "exec ") && strings.Contains(c, "pg_isready") {
			healthy = true
		}
	}
	if !ran || !healthy {
		t.Fatalf("run=%v pg_isready=%v, calls: %v", ran, healthy, *calls)
	}
	// Passfile создан 0600, volume 0700.
	fi, err := os.Stat(spec.PassFile)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("passfile mode = %v, %v", fi, err)
	}
	fi, err = os.Stat(spec.Volume)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("volume mode = %v, %v", fi, err)
	}
}

func TestEnsureLitellmDBIdempotentPass(t *testing.T) {
	spec := dbSpec(t)
	var firstPass string
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		for i, a := range args {
			if a == "-e" && i+1 < len(args) && strings.HasPrefix(args[i+1], "POSTGRES_PASSWORD=") {
				got := strings.TrimPrefix(args[i+1], "POSTGRES_PASSWORD=")
				if firstPass == "" {
					firstPass = got
				} else if got != firstPass {
					t.Errorf("pass changed between ensures")
				}
			}
		}
		return nil, nil
	}, okLook)
	if err := EnsureLitellmDB(spec); err != nil {
		t.Fatal(err)
	}
	if err := EnsureLitellmDB(spec); err != nil {
		t.Fatal(err)
	}
	if firstPass == "" {
		t.Fatal("pass never passed to docker run")
	}
}

func TestEnsureLitellmDBStartsStopped(t *testing.T) {
	spec := dbSpec(t)
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte(LitellmDBContainerName + "\n"), nil
		case "inspect":
			// running=false, fingerprint совпадает → start, не recreate.
			return []byte("false " + spec.Fingerprint() + "\n"), nil
		}
		return nil, nil
	}, okLook)
	if err := EnsureLitellmDB(spec); err != nil {
		t.Fatalf("EnsureLitellmDB: %v", err)
	}
	var started bool
	for _, c := range *calls {
		if c == "start "+LitellmDBContainerName {
			started = true
		}
		if strings.HasPrefix(c, "run -d ") || strings.HasPrefix(c, "rm ") {
			t.Fatalf("same-spec stopped container must be started, not recreated: %v", *calls)
		}
	}
	if !started {
		t.Fatalf("docker start not called: %v", *calls)
	}
}

func TestEnsureLitellmDBRecreatesOnSpecChange(t *testing.T) {
	spec := dbSpec(t)
	calls := withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte(LitellmDBContainerName + "\n"), nil
		case "inspect":
			return []byte("true deadbeef\n"), nil // чужой fingerprint
		}
		return nil, nil
	}, okLook)
	if err := EnsureLitellmDB(spec); err != nil {
		t.Fatalf("EnsureLitellmDB: %v", err)
	}
	var rm, run bool
	for _, c := range *calls {
		if strings.HasPrefix(c, "rm -f ") {
			rm = true
		}
		if strings.HasPrefix(c, "run -d ") {
			run = true
		}
	}
	if !rm || !run {
		t.Fatalf("spec change must rm+run: rm=%v run=%v (%v)", rm, run, *calls)
	}
}

func TestEnsureLitellmDBUnhealthy(t *testing.T) {
	spec := dbSpec(t)
	old := litellmDBHealthAttempts
	litellmDBHealthAttempts = 2
	t.Cleanup(func() { litellmDBHealthAttempts = old })
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		if args[0] == "exec" {
			return []byte("no response"), errors.New("exit 1")
		}
		return nil, nil
	}, okLook)
	err := EnsureLitellmDB(spec)
	if err == nil || !strings.Contains(err.Error(), "нездоров") {
		t.Fatalf("want unhealthy error, got %v", err)
	}
}

func TestEnsureLitellmDBRequiresPaths(t *testing.T) {
	if err := EnsureLitellmDB(LitellmDBSpec{}); err == nil {
		t.Fatal("want error: Volume/PassFile обязательны")
	}
}

func TestLitellmDBDatabaseURL(t *testing.T) {
	spec := dbSpec(t)
	if _, err := spec.DatabaseURL(); err == nil {
		t.Fatal("want error: passfile ещё не создан")
	}
	if err := os.WriteFile(spec.PassFile, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := spec.DatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	want := "postgresql://litellm:s3cret@127.0.0.1:5432/litellm"
	if got != want {
		t.Fatalf("DatabaseURL = %q, want %q", got, want)
	}
}

func TestLitellmDBStatusOf(t *testing.T) {
	spec := dbSpec(t)
	// Нет контейнера (изоляция от реального docker на машине).
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		return nil, nil
	}, okLook)
	st := LitellmDBStatusOf(spec)
	if st.Healthy || st.Detail == "" {
		t.Fatalf("absent: %+v", st)
	}
	// Запущен, pg_isready ок.
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte(LitellmDBContainerName + "\n"), nil
		case "inspect":
			return []byte("true\n"), nil
		}
		return nil, nil
	}, okLook)
	st = LitellmDBStatusOf(spec)
	if !st.Running || !st.Healthy {
		t.Fatalf("healthy: %+v", st)
	}
	// pg_isready падает.
	withDockerSeams(t, func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte(LitellmDBContainerName + "\n"), nil
		case "inspect":
			return []byte("true\n"), nil
		case "exec":
			return nil, errors.New("exit 1")
		}
		return nil, nil
	}, okLook)
	st = LitellmDBStatusOf(spec)
	if st.Healthy || !strings.Contains(st.Detail, "pg_isready") {
		t.Fatalf("unhealthy: %+v", st)
	}
}
