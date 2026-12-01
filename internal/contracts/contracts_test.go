package contracts

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeVaultCore — shell-скрипт, имитирующий vault-core check: читает
// контрольный файл из $VAULT_CORE_FAKE (json строк: "exit=N" или
// "exit=N\n<json>"). Проще: скрипт печатает payload из env-файла.
func fakeVaultCore(t *testing.T, payload string, exitCode string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "vault-core")
	body := "#!/bin/sh\ncat \"$VAULT_CORE_FAKE_PAYLOAD\"\nexit " + exitCode + "\n"
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ctl := filepath.Join(dir, "payload.json")
	if err := os.WriteFile(ctl, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VAULT_CORE_FAKE_PAYLOAD", ctl)
	return bin
}

func withExec(t *testing.T, bin string) {
	t.Helper()
	old := execCheck
	execCheck = func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, bin, args...).Output()
	}
	//: и резолвер бинаря — иначе на машине без vault-core
	// (контейнер агента) Check уходит в fallback до вызова execCheck.
	oldBin := BinResolver
	BinResolver = func() (string, error) { return bin, nil }
	t.Cleanup(func() { execCheck = old; BinResolver = oldBin })
}

func TestCheckDeny(t *testing.T) {
	withExec(t, fakeVaultCore(t,
		`[{"valid":false,"problems":["нет строки статуса","нет даты"],"warnings":["w1"]}]`, "1"))
	v := Check("ticket", "/p/tickets/ticket-001.md", []byte("# T\n"), true)
	if v.Fallback || len(v.Deny) != 2 || len(v.Warn) != 1 {
		t.Fatalf("verdict=%+v", v)
	}
}

func TestCheckPassWithWarnings(t *testing.T) {
	withExec(t, fakeVaultCore(t,
		`[{"valid":true,"problems":[],"warnings":["статус 'ЗАКРЫТ.' не распознан"]}]`, "0"))
	v := Check("ticket", "/p/tickets/ticket-001.md", []byte("# T\n"), false)
	if v.Fallback || len(v.Deny) != 0 || len(v.Warn) != 1 {
		t.Fatalf("verdict=%+v", v)
	}
}

func TestCheckFallbacks(t *testing.T) {
	// Команда не найдена.
	v := Check("ticket", "/p/tickets/ticket-001.md", []byte("# T\n"), false)
	// на машине с vault-core binPath найден — подменяем execCheck на сбой
	if !v.Fallback {
		// ок и так (валидатор жив), проверим явный сбой ниже
	}
	old := execCheck
	execCheck = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("spawn failed")
	}
	//: BinResolver тоже подменяем — на машине без vault-core
	// (контейнер агента) Check уйдёт в fallback до вызова execCheck.
	oldBin := BinResolver
	BinResolver = func() (string, error) { return "/nonexistent/vault-core", nil }
	v = Check("ticket", "/p/tickets/ticket-001.md", []byte("# T\n"), false)
	execCheck = old
	BinResolver = oldBin
	if !v.Fallback || !strings.Contains(v.Reason, "spawn failed") {
		t.Fatalf("verdict=%+v", v)
	}

	// Нештатный код (2) — фолбэк, не deny.
	withExec(t, fakeVaultCore(t, ``, "2"))
	v = Check("ticket", "/p/tickets/ticket-001.md", []byte("# T\n"), false)
	if !v.Fallback || len(v.Deny) != 0 {
		t.Fatalf("exit 2: verdict=%+v", v)
	}

	// exit 1 с битым JSON — deny с сырым выводом.
	withExec(t, fakeVaultCore(t, `не JSON`, "1"))
	v = Check("ticket", "/p/tickets/ticket-001.md", []byte("# T\n"), false)
	if v.Fallback || len(v.Deny) != 1 {
		t.Fatalf("bad json deny: verdict=%+v", v)
	}
}

func TestCheckStagesFinalName(t *testing.T) {
	// Имя участвует в валидации: стейджинг создаёт файл с финальным
	// basename — валидатору приходит .../.md
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe.sh")
	os.WriteFile(probe, []byte("#!/bin/sh\nfor last; do :; done\nprintf '%s' \"$last\" > \"$VAULT_CORE_FAKE_SEEN\"\necho '[{\"valid\":true,\"problems\":[],\"warnings\":[]}]'\nexit 0\n"), 0o755)
	seen := filepath.Join(dir, "seen")
	t.Setenv("VAULT_CORE_FAKE_SEEN", seen)
	withExec(t, probe)
	v := Check("ticket", "/anywhere/tickets/ticket-077.md", []byte("# T\n"), true)
	if v.Fallback {
		t.Fatalf("fallback: %s", v.Reason)
	}
	got, _ := os.ReadFile(seen)
	if filepath.Base(string(got)) != "ticket-077.md" {
		t.Fatalf("стейджинг потерял имя: %q", got)
	}
}

// Резолв принимает оба имени пакета: публичная поставка vault-agents
// ставит шим ~/bin/vault-agents, а не vault-core.
func TestBinPathVaultAgentsName(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "bin", "vault-agents")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	// изолируем PATH: на машине разработчика может стоять настоящий vault-core
	t.Setenv("PATH", "/usr/bin:/bin")
	p, err := binPath()
	if err != nil || p != shim {
		t.Fatalf("binPath=%q err=%v, хочу шим vault-agents", p, err)
	}
}
