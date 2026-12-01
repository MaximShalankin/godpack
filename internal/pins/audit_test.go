package pins

// audit_test.go — аудит покрывает вызовы, включая отказы, и не содержит
// payload: в pins.jsonl попадают только метаданные.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditCoversCallsWithoutSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pins.jsonl")
	audit, err := NewAudit(path)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	reg := NewRegistry()
	reg.Register(Descriptor{
		ID: "out.demo.echo", Kind: KindOut, Mode: ModeCall,
		Title:   "Demo echo",
		Schemas: Schemas{Input: &Schema{Type: "object"}},
	})
	bus := NewBus(reg, DenyDangerous{Dangerous: map[string]bool{"out.demo.echo": true}}, audit)
	if err := bus.RegisterProvider("out.demo.echo", "demo", func(context.Context, Call) (ProviderResult, error) {
		return ProviderResult{OK: true}, nil
	}); err != nil {
		t.Fatalf("provider: %v", err)
	}

	const secret = "sk-SECRET-0xDEADBEEF"
	if _, err := bus.Call(context.Background(), Call{
		Pin:     "out.demo.echo",
		Caller:  Principal{Kind: PrincipalOwner, ID: "core"},
		Payload: map[string]any{"text": secret},
	}); err != nil {
		t.Fatalf("owner call: %v", err)
	}
	// Отказ по правам тоже должен остаться в журнале.
	if _, err := bus.Call(context.Background(), Call{
		Pin:     "out.demo.echo",
		Caller:  Principal{Kind: PrincipalExternal, ID: "ext"},
		Payload: map[string]any{"text": secret},
	}); err == nil {
		t.Fatal("ожидался отказ внешнему")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("payload попал в аудит:\n%s", data)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("строк аудита = %d, want 2:\n%s", len(lines), data)
	}
	var ok, denied AuditRecord
	if err := json.Unmarshal([]byte(lines[0]), &ok); err != nil {
		t.Fatalf("decode #1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &denied); err != nil {
		t.Fatalf("decode #2: %v", err)
	}
	if ok.Pin != "out.demo.echo" || ok.Caller != "owner:core" || !ok.OK || ok.Kind != "call" {
		t.Fatalf("executed record = %+v", ok)
	}
	if denied.Caller != "external:ext" || denied.OK || denied.ErrorCode != "forbidden" {
		t.Fatalf("denied record = %+v", denied)
	}
}
