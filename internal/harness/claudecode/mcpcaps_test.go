package claudecode

// mcpcaps_test.go — capability-контракт MCP:
// host-регресс (ничего не фильтруется), контейнер (host-exec скрыт,
// network/"" остаются), override из конфига, честная SessionStart-строка.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeMcpJSON(t *testing.T, servers map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHostProfileFiltersNothing(t *testing.T) {
	dir := writeMcpJSON(t, map[string]any{
		"vault":         map[string]any{"command": "/Users/x/bin/vault-mcp"},
		"godpack-inbox": map[string]any{"command": "godpack"},
	})
	filtered, hidden, err := FilterProjectMcp(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if filtered != nil || len(hidden) != 0 {
		t.Fatalf("host: ничего не должно фильтроваться, got filtered=%v hidden=%v", filtered != nil, hidden)
	}
	if line := HiddenMcpLine(dir, nil); line != "" {
		t.Fatalf("host: строка должна быть пустой, got %q", line)
	}
}

func TestContainerHidesHostExec(t *testing.T) {
	t.Setenv("GODPACK_CONTAINER", "1")
	dir := writeMcpJSON(t, map[string]any{
		"vault":         map[string]any{"command": "/Users/x/bin/vault-mcp"},
		"godpack-inbox": map[string]any{"command": "godpack", "args": []any{"mcp-inbox"}},
		"remote":        map[string]any{"url": "http://host.docker.internal:7433/mcp"},
	})
	filtered, hidden, err := FilterProjectMcp(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden) != 1 || hidden[0] != "vault" {
		t.Fatalf("hidden=%v, хочу [vault]", hidden)
	}
	var root map[string]any
	if err := json.Unmarshal(filtered, &root); err != nil {
		t.Fatal(err)
	}
	servers := root["mcpServers"].(map[string]any)
	for _, want := range []string{"godpack-inbox", "remote"} {
		if _, ok := servers[want]; !ok {
			t.Fatalf("сервер %s должен остаться", want)
		}
	}
	if _, ok := servers["vault"]; ok {
		t.Fatal("vault должен быть скрыт")
	}
	if line := HiddenMcpLine(dir, nil); line == "" {
		t.Fatal("контейнер: нужна честная строка о скрытых серверах")
	}
}

func TestRequiresOverride(t *testing.T) {
	t.Setenv("GODPACK_CONTAINER", "1")
	dir := writeMcpJSON(t, map[string]any{
		"vault": map[string]any{"command": "x"},
	})
	// roadmap: vault переехал на network — контейнер видит его.
	filtered, hidden, err := FilterProjectMcp(dir, map[string]string{"vault": McpRequiresNetwork})
	if err != nil {
		t.Fatal(err)
	}
	if filtered != nil || len(hidden) != 0 {
		t.Fatalf("network-декларация не должна фильтроваться: hidden=%v", hidden)
	}
}

func TestNoMcpJSONIsNoop(t *testing.T) {
	t.Setenv("GODPACK_CONTAINER", "1")
	dir := t.TempDir()
	filtered, hidden, err := FilterProjectMcp(dir, nil)
	if err != nil || filtered != nil || hidden != nil {
		t.Fatalf("нет .mcp.json → no-op, got %v %v %v", filtered, hidden, err)
	}
}

func TestUnknownRequiresUnsupported(t *testing.T) {
	p := DetectMcpProfile()
	t.Setenv("GODPACK_CONTAINER", "1")
	cp := DetectMcpProfile()
	if cp.HostExec || !cp.Network {
		t.Fatalf("container profile = %+v", cp)
	}
	if p.HostExec != true {
		t.Fatal("host profile должен иметь host-exec")
	}
	if cp.Supports(McpRequiresHostExec) {
		t.Fatal("контейнер не поддерживает host-exec")
	}
	if !cp.Supports(McpRequiresNetwork) || !cp.Supports(McpRequiresNone) {
		t.Fatal("контейнер поддерживает network и \"\"")
	}
	if cp.Supports("bogus") {
		t.Fatal("неизвестное требование — не поддерживается")
	}
	if RequiresForServer("vault", nil) != McpRequiresHostExec {
		t.Fatal("дефолт vault → host-exec")
	}
	if RequiresForServer("x", map[string]string{"x": "network"}) != McpRequiresNetwork {
		t.Fatal("override должен перекрывать дефолт")
	}
}
