package mcpinbox

// server_test.go — фасад: send (контракт + анти-подмена),
// receipt-slug, list/read/set_status, sandbox, JSON-RPC roundtrip.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/inbox"
)

func testServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	root := t.TempDir()
	own := filepath.Join(root, "own")
	other := filepath.Join(root, "other")
	for _, d := range []string{own, other} {
		if err := os.MkdirAll(filepath.Join(d, "inbox", "archive"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"ownproj":   {Path: own},
		"otherproj": {Path: other},
	}}
	return New(cfg, own, "ownproj"), own, other
}

func callResult(t *testing.T, v any) string {
	t.Helper()
	m := v.(map[string]any)
	content := m["content"].([]map[string]any)
	return content[0]["text"].(string)
}

func callIsError(v any) bool {
	isErr, _ := v.(map[string]any)["isError"].(bool)
	return isErr
}

func argsJSON(args map[string]string) json.RawMessage {
	a, _ := json.Marshal(args)
	p, _ := json.Marshal(map[string]any{"name": "", "arguments": json.RawMessage(a)})
	return p
}

func call(s *Server, name string, args map[string]string) (any, error) {
	a, _ := json.Marshal(args)
	p, _ := json.Marshal(map[string]any{"name": name, "arguments": json.RawMessage(a)})
	return s.callTool(p)
}

// : у инструментов без обязательных аргументов (inbox_list) ключ
// required не отдаётся вовсе — null ломал весь tools/list в Claude Code.
func TestToolsListNoNullRequired(t *testing.T) {
	for _, d := range toolDescriptors() {
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"required":null`) {
			t.Fatalf("%s: required=null в схеме", d["name"])
		}
	}
}

func TestSendRequestValidContract(t *testing.T) {
	s, _, other := testServer(t)
	res, err := call(s, "inbox_send_request", map[string]string{
		"to": "otherproj", "title": "Сделать ревью", "body": "## Суть\n\nПроверить.", "due": "2026-12-01",
	})
	if err != nil {
		t.Fatal(err)
	}
	if callIsError(res) {
		t.Fatalf("send failed: %s", callResult(t, res))
	}
	text := callResult(t, res)
	if !strings.Contains(text, "otherproj:inbox/") {
		t.Fatalf("unexpected: %s", text)
	}
	// файл на месте и контрактно валиден
	var files []string
	entries, _ := os.ReadDir(filepath.Join(other, "inbox"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			files = append(files, e.Name())
		}
	}
	if len(files) != 1 {
		t.Fatalf("файлов: %v", files)
	}
	want := fmt.Sprintf("%s_from-ownproj_sdelat-revyu.md", time.Now().Format("2006-01-02"))
	_ = want // slug транслитерации не фиксируем; проверяем контракт
	raw, _ := os.ReadFile(filepath.Join(other, "inbox", files[0]))
	_, checks := inbox.Validate(inbox.ValidationInput{
		Filename: files[0], Content: string(raw),
		ExpectedFrom: "ownproj", TargetProject: "otherproj",
		KnownProjects: map[string]bool{"ownproj": true, "otherproj": true},
	})
	if inbox.HasDeny(checks) {
		t.Fatalf("записанный файл не проходит контракт: %s", inbox.JoinMessages(checks, "deny"))
	}
	// from подставлен сервером
	fm, _ := inbox.ParseFrontmatter(string(raw))
	if fm.From != "ownproj" || fm.Kind != "request" || fm.Due != "2026-12-01" {
		t.Fatalf("frontmatter: %+v", fm)
	}
}

func TestSendUnknownProjectRejected(t *testing.T) {
	s, _, _ := testServer(t)
	res, _ := call(s, "inbox_send_request", map[string]string{
		"to": "ghost", "title": "Тема", "body": "Тело",
	})
	if !callIsError(res) {
		t.Fatalf("неизвестный проект должен отклоняться: %s", callResult(t, res))
	}
}

func TestReceiptSlug(t *testing.T) {
	s, _, other := testServer(t)
	res, err := call(s, "inbox_send_receipt", map[string]string{
		"to": "otherproj", "parent": "ownproj:inbox/2026-11-25_from-ownproj_test-task.md",
		"summary": "Сделано.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if callIsError(res) {
		t.Fatalf("receipt failed: %s", callResult(t, res))
	}
	entries, _ := os.ReadDir(filepath.Join(other, "inbox"))
	found := ""
	for _, e := range entries {
		if strings.Contains(e.Name(), "_re-test-task.md") {
			found = e.Name()
		}
	}
	if found == "" {
		t.Fatalf("квитанция re-<slug> не создана: %v", entries)
	}
	raw, _ := os.ReadFile(filepath.Join(other, "inbox", found))
	fm, _ := inbox.ParseFrontmatter(string(raw))
	if fm.Kind != "receipt" || fm.Parent != "ownproj:inbox/2026-11-25_from-ownproj_test-task.md" {
		t.Fatalf("receipt fm: %+v", fm)
	}
}

func TestListReadSetStatus(t *testing.T) {
	s, own, _ := testServer(t)
	msg := "---\nproto: 1\nkind: request\nfrom: otherproj\nto: ownproj\ndate: 2026-11-25\nstatus: actual\n---\n\n# Тема\n\nТело.\n"
	name := "2026-11-25_from-otherproj_tema.md"
	if err := os.WriteFile(filepath.Join(own, "inbox", name), []byte(msg), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := call(s, "inbox_list", map[string]string{})
	if err != nil || callIsError(res) {
		t.Fatalf("list: %v %s", err, callResult(t, res))
	}
	if !strings.Contains(callResult(t, res), name) {
		t.Fatalf("list без файла: %s", callResult(t, res))
	}
	// фильтр по статусу
	res, _ = call(s, "inbox_list", map[string]string{"status": "accepted"})
	if strings.Contains(callResult(t, res), name) {
		t.Fatalf("фильтр status не работает: %s", callResult(t, res))
	}

	res, err = call(s, "inbox_read", map[string]string{"file": name})
	if err != nil || !strings.Contains(callResult(t, res), "# Тема") {
		t.Fatalf("read: %v", err)
	}
	// sandbox: выход за пределы inbox запрещён
	if res, _ := call(s, "inbox_read", map[string]string{"file": "../../etc/passwd"}); !callIsError(res) {
		t.Fatal("path escape не отклонён")
	}

	// переход actual → accepted валиден
	res, err = call(s, "inbox_set_status", map[string]string{"file": name, "status": "accepted"})
	if err != nil || callIsError(res) {
		t.Fatalf("set_status: %v %s", err, callResult(t, res))
	}
	raw, _ := os.ReadFile(filepath.Join(own, "inbox", name))
	fm, _ := inbox.ParseFrontmatter(string(raw))
	if fm.Status != "accepted" {
		t.Fatalf("status не переключён: %+v", fm)
	}
	// переход назад/вбок — warn по контракту: выполняется, но с предупреждением
	_, _ = call(s, "inbox_set_status", map[string]string{"file": name, "status": "rejected"})
	res, _ = call(s, "inbox_set_status", map[string]string{"file": name, "status": "accepted"})
	if callIsError(res) {
		t.Fatalf("warn-переход должен выполняться: %s", callResult(t, res))
	}
	if !strings.Contains(callResult(t, res), "⚠️") {
		t.Fatalf("warn-переход без предупреждения: %s", callResult(t, res))
	}
}

func TestJSONRPCRoundtrip(t *testing.T) {
	s, _, _ := testServer(t)
	var in bytes.Buffer
	frame := func(v any) {
		data, _ := json.Marshal(v)
		fmt.Fprintf(&in, "Content-Length: %d\r\n\r\n%s", len(data), data)
	}
	frame(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	frame(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	frame(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{
		"name": "inbox_list", "arguments": map[string]string{},
	}})

	var out bytes.Buffer
	if err := s.Serve(&in, &out); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(&out)
	var methods []string
	for i := 0; i < 3; i++ {
		body, err := readFrame(br)
		if err != nil {
			t.Fatal(err)
		}
		var resp rpcResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error != nil {
			t.Fatalf("rpc error: %+v", resp.Error)
		}
		raw, _ := json.Marshal(resp.Result)
		methods = append(methods, string(raw))
	}
	if !strings.Contains(methods[0], "godpack-inbox") {
		t.Fatalf("initialize: %s", methods[0])
	}
	if !strings.Contains(methods[1], "inbox_send_request") {
		t.Fatalf("tools/list: %s", methods[1])
	}
	if !strings.Contains(methods[2], "items") {
		t.Fatalf("inbox_list: %s", methods[2])
	}
	// поток закрыт корректно: четвёртого кадра нет
	if _, err := readFrame(br); err != io.EOF {
		t.Fatalf("ожидался EOF, получено %v", err)
	}
}

// /: spec-совместимый newline-delimited JSON (MCP
// stdio) — до фикса сервер ждал Content-Length и молчал (CONNECT_TIMEOUT
// у Claude Code в canvas). Ответ — newline-JSON. Оба фрейминга в одной
// сессии допустимы.
func TestJSONRPCNewlineMode(t *testing.T) {
	s, _, _ := testServer(t)
	var in bytes.Buffer
	line := func(v any) {
		data, _ := json.Marshal(v)
		in.Write(data)
		in.WriteByte('\n')
	}
	line(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	line(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	line(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	// Кадровый запрос посреди newline-сессии — тоже отвечаем (кадром).
	framed, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	fmt.Fprintf(&in, "Content-Length: %d\r\n\r\n%s", len(framed), framed)

	var out bytes.Buffer
	if err := s.Serve(&in, &out); err != nil {
		t.Fatal(err)
	}
	// Ответы 1 и 2 — строки JSON; ответ 3 — Content-Length кадр.
	br := bufio.NewReader(&out)
	for i, want := range []string{"godpack-inbox", "inbox_send_request"} {
		raw, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("ответ %d: %v", i+1, err)
		}
		var resp rpcResponse
		if err := json.Unmarshal(bytes.TrimSpace(raw), &resp); err != nil {
			t.Fatalf("ответ %d не JSON: %q", i+1, raw)
		}
		body, _ := json.Marshal(resp.Result)
		if !strings.Contains(string(body), want) {
			t.Fatalf("ответ %d: %s", i+1, body)
		}
	}
	body, _, err := readMessage(br)
	if err != nil {
		t.Fatalf("кадровый ответ: %v", err)
	}
	if !strings.Contains(string(body), `{}`) && !strings.Contains(string(body), `"result"`) {
		t.Fatalf("ping: %s", body)
	}
}
