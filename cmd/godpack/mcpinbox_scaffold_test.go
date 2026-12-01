package main

// mcpinbox_scaffold_test.go —: upsert godpack-inbox в
// .mcp.json идемпотентен, чужие серверы и битый JSON не трогаем.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureMCPInboxConfigUpsert(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".mcp.json")

	// чистый проект: файл создаётся с одним сервером
	ensureMCPInboxConfig(dir)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	servers := root["mcpServers"].(map[string]any)
	entry := servers["godpack-inbox"].(map[string]any)
	if entry["command"] != "godpack" {
		t.Fatalf("entry: %+v", entry)
	}

	// чужой сервер сохраняется, повторный upsert ничего не меняет
	var vault map[string]any = map[string]any{"command": "vault-mcp", "args": []any{}}
	servers["vault"] = vault
	root["mcpServers"] = servers
	raw, _ := json.MarshalIndent(root, "", "  ")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(p)
	ensureMCPInboxConfig(dir)
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatalf("идемпотентность нарушена:\n%s\n---\n%s", before, after)
	}
	var check map[string]any
	_ = json.Unmarshal(after, &check)
	if _, ok := check["mcpServers"].(map[string]any)["vault"]; !ok {
		t.Fatal("чужой сервер потерян")
	}

	// битый JSON не трогаем
	if err := os.WriteFile(p, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureMCPInboxConfig(dir)
	data, _ = os.ReadFile(p)
	if string(data) != "{oops" {
		t.Fatalf("битый файл перезаписан: %s", data)
	}
}
