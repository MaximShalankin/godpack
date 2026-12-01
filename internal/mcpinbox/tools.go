package mcpinbox

// tools.go — инструменты фасада: send_request/send_info/send_receipt,
// list, read, set_status. Сервер — доверенный писатель протокола:
// from подставляется самим сервером (клиент подменить не может), файл
// перед записью проходит inbox.Validate, переходы статусов —
// inbox.TransitionChecks (: хук-гейт ловит агента, не процесс).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/inbox"
)

func toolDescriptors() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	schema := func(props map[string]any, required ...string) map[string]any {
		s := map[string]any{"type": "object", "properties": props}
		//: пустой required уходит как null, и Claude Code
		// отбрасывает ВЕСЬ tools/list ("expected array, received null").
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	return []map[string]any{
		{
			"name":        "inbox_send_request",
			"description": "Поставить задачу другому проекту (kind=request). from подставляет сервер.",
			"inputSchema": schema(map[string]any{
				"to":    str("проект-получатель из реестра"),
				"title": str("тема (из неё — slug файла)"),
				"body":  str("markdown-тело: предпосылка/суть/что требуется"),
				"due":   str("дедлайн YYYY-MM-DD (опц.)"),
			}, "to", "title", "body"),
		},
		{
			"name":        "inbox_send_info",
			"description": "Отправить информационное сообщение проекту (kind=info).",
			"inputSchema": schema(map[string]any{
				"to":    str("проект-получатель из реестра"),
				"title": str("тема"),
				"body":  str("markdown-тело"),
			}, "to", "title", "body"),
		},
		{
			"name":        "inbox_send_receipt",
			"description": "Квитанция отправителю исходного запроса (kind=receipt).",
			"inputSchema": schema(map[string]any{
				"to":      str("проект-отправитель исходного"),
				"parent":  str("ссылка проект:inbox/<файл> на исходный запрос"),
				"summary": str("итог: что сделано / почему отклонено"),
				"reply":   str("ссылка на артефакт результата (опц.)"),
			}, "to", "parent", "summary"),
		},
		{
			"name":        "inbox_list",
			"description": "Список сообщений собственного inbox (без archive).",
			"inputSchema": schema(map[string]any{
				"kind":   str("фильтр: request|info|receipt (опц.)"),
				"status": str("фильтр по статусу (опц.)"),
			}),
		},
		{
			"name":        "inbox_read",
			"description": "Прочитать сообщение из собственного inbox (имя файла из inbox_list).",
			"inputSchema": schema(map[string]any{
				"file": str("имя файла (basename) в inbox/"),
			}, "file"),
		},
		{
			"name":        "inbox_set_status",
			"description": "Перевести статус сообщения собственного inbox по контракту переходов.",
			"inputSchema": schema(map[string]any{
				"file":   str("имя файла (basename) в inbox/"),
				"status": str("новый статус (actual|accepted|in_progress|resolved|rejected|stale)"),
			}, "file", "status"),
		},
	}
}

type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *Server) callTool(raw json.RawMessage) (any, error) {
	var p callParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("неверные params tools/call: %w", err)
	}
	args := map[string]string{}
	if len(p.Arguments) > 0 {
		if err := json.Unmarshal(p.Arguments, &args); err != nil {
			return nil, fmt.Errorf("arguments должен быть объектом строк: %w", err)
		}
	}
	var text string
	var err error
	switch p.Name {
	case "inbox_send_request":
		text, err = s.send("request", args)
	case "inbox_send_info":
		text, err = s.send("info", args)
	case "inbox_send_receipt":
		text, err = s.sendReceipt(args)
	case "inbox_list":
		text, err = s.list(args)
	case "inbox_read":
		text, err = s.read(args)
	case "inbox_set_status":
		text, err = s.setStatus(args)
	default:
		return nil, fmt.Errorf("неизвестный инструмент %q", p.Name)
	}
	if err != nil {
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": "⛔ " + err.Error()}},
			"isError": true,
		}, nil
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
	}, nil
}

// --- send ---

// slugify — kebab-slug темы для имени файла; если ASCII-латиницы не
// остаётся (кириллическая тема), стабильный хвост-хеш: имя остаётся
// читаемым по дате и детерминированным.
func slugify(title string) string {
	if s := inbox.ProjectSlug(title); s != "" {
		return s
	}
	sum := sha256.Sum256([]byte(title))
	return fmt.Sprintf("msg-%s", hex.EncodeToString(sum[:4]))
}

func (s *Server) send(kind string, args map[string]string) (string, error) {
	to := strings.TrimSpace(args["to"])
	title := strings.TrimSpace(args["title"])
	body := args["body"]
	if to == "" || title == "" || strings.TrimSpace(body) == "" {
		return "", fmt.Errorf("нужны to, title и body")
	}
	slug := slugify(title)
	header := map[string]string{
		"proto": "1", "kind": kind, "to": to,
		"date": time.Now().Format("2006-01-02"), "status": "actual",
	}
	if d := strings.TrimSpace(args["due"]); d != "" {
		header["due"] = d
	}
	return s.writeMessage(to, slug, title, body, header)
}

func (s *Server) sendReceipt(args map[string]string) (string, error) {
	to := strings.TrimSpace(args["to"])
	parent := strings.TrimSpace(args["parent"])
	summary := strings.TrimSpace(args["summary"])
	if to == "" || parent == "" || summary == "" {
		return "", fmt.Errorf("нужны to, parent и summary")
	}
	// slug квитанции — re-<msg-slug исходного файла> (контракт протокола)
	base := filepath.Base(parent)
	slug := ""
	if fn, err := inbox.ParseFilename(base); err == nil {
		slug = "re-" + fn.MsgSlug
	} else {
		slug = "re-" + inbox.ProjectSlug(strings.TrimSuffix(base, ".md"))
	}
	if slug == "re-" {
		return "", fmt.Errorf("из parent %q не выводится slug квитанции", parent)
	}
	header := map[string]string{
		"proto": "1", "kind": "receipt", "to": to,
		"date": time.Now().Format("2006-01-02"), "parent": parent,
	}
	if r := strings.TrimSpace(args["reply"]); r != "" {
		header["reply"] = r
	}
	body := "## Итог\n\n" + summary + "\n"
	return s.writeMessage(to, slug, "Квитанция: "+slug, body, header)
}

// writeMessage собирает файл, валидирует контракт и пишет в inbox
// проекта-получателя. from — всегда собственный проект (анти-подмена).
func (s *Server) writeMessage(to, slug, title, body string, header map[string]string) (string, error) {
	if s.ownName == "" {
		return "", fmt.Errorf("cwd вне реестра godpack: send недоступен (нечем подставить from)")
	}
	header["from"] = s.ownName
	target, err := s.resolveProject(to)
	if err != nil {
		return "", err
	}
	filename := fmt.Sprintf("%s_from-%s_%s.md", header["date"], inbox.ProjectSlug(s.ownName), slug)

	var b strings.Builder
	b.WriteString("---\n")
	for _, k := range []string{"proto", "kind", "from", "to", "date", "status", "due", "origin", "parent", "reply"} {
		if v := header[k]; v != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	b.WriteString("---\n\n# ")
	b.WriteString(title)
	b.WriteString("\n\n")
	b.WriteString(strings.TrimSpace(body))
	b.WriteString("\n")
	content := b.String()

	fm, checks := inbox.Validate(inbox.ValidationInput{
		Filename:      filename,
		Content:       content,
		ExpectedFrom:  s.ownName,
		TargetProject: target,
		KnownProjects: s.knownProjects(),
	})
	if inbox.HasDeny(checks) {
		return "", fmt.Errorf("контракт не пройден: %s", inbox.JoinMessages(checks, "deny"))
	}

	dir := filepath.Join(s.projectPath(target), "inbox")
	if err := os.MkdirAll(filepath.Join(dir, "archive"), 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, filename)
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("файл уже существует: %s (дубликат темы за сегодня)", filename)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	out := fmt.Sprintf("✅ %s → %s:inbox/%s", fm.From, target, filename)
	if warns := inbox.JoinMessages(checks, "warn"); warns != "" {
		out += "\n⚠️ " + warns
	}
	return out, nil
}

// --- read side ---

type listItem struct {
	File   string `json:"file"`
	Kind   string `json:"kind"`
	From   string `json:"from"`
	Date   string `json:"date"`
	Status string `json:"status,omitempty"`
	Due    string `json:"due,omitempty"`
	Title  string `json:"title"`
}

func (s *Server) list(args map[string]string) (string, error) {
	dir := filepath.Join(s.ownDir, "inbox")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("inbox недоступен: %w", err)
	}
	kindF, statusF := args["kind"], args["status"]
	items := []listItem{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		fm, err := inbox.ParseFrontmatter(string(raw))
		if err != nil {
			continue
		}
		if kindF != "" && fm.Kind != kindF || statusF != "" && fm.Status != statusF {
			continue
		}
		items = append(items, listItem{
			File: e.Name(), Kind: fm.Kind, From: fm.From, Date: fm.Date,
			Status: fm.Status, Due: fm.Due,
			Title: inbox.MessageTitle(string(raw), e.Name()),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].File > items[j].File })
	data, _ := json.MarshalIndent(map[string]any{
		"inbox": s.ownName, "count": len(items), "items": items,
	}, "", "  ")
	return string(data), nil
}

func (s *Server) read(args map[string]string) (string, error) {
	name := filepath.Base(strings.TrimSpace(args["file"]))
	if name == "" || name == "." || !strings.HasSuffix(name, ".md") {
		return "", fmt.Errorf("нужен basename *.md из inbox_list (получено %q)", args["file"])
	}
	data, err := os.ReadFile(filepath.Join(s.ownDir, "inbox", name))
	if err != nil {
		return "", fmt.Errorf("не читается %s: %w", name, err)
	}
	return string(data), nil
}

func (s *Server) setStatus(args map[string]string) (string, error) {
	name := filepath.Base(strings.TrimSpace(args["file"]))
	next := strings.TrimSpace(args["status"])
	if next == "" {
		return "", fmt.Errorf("нужен status")
	}
	path := filepath.Join(s.ownDir, "inbox", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("не читается %s: %w", name, err)
	}
	content := string(raw)
	fm, err := inbox.ParseFrontmatter(content)
	if err != nil {
		return "", err
	}
	checks := inbox.TransitionChecks(fm.Kind, fm.Status, next)
	if inbox.HasDeny(checks) {
		return "", fmt.Errorf("переход %s → %s запрещён: %s",
			fm.Status, next, inbox.JoinMessages(checks, "deny"))
	}
	updated, ok := rewriteStatus(content, next)
	if !ok {
		return "", fmt.Errorf("строка status: не найдена во фронтматтере %s", name)
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		return "", err
	}
	out := fmt.Sprintf("✅ %s: status %s → %s", name, fm.Status, next)
	if warns := inbox.JoinMessages(checks, "warn"); warns != "" {
		out += "\n⚠️ " + warns
	}
	return out, nil
}

// rewriteStatus заменяет строку status: в фронтматтере, тело не трогает.
func rewriteStatus(content, next string) (string, bool) {
	if !strings.HasPrefix(content, "---\n") {
		return "", false
	}
	end := strings.Index(content[4:], "\n---")
	if end < 0 {
		return "", false
	}
	fm := content[:4+end]
	lines := strings.Split(fm, "\n")
	done := false
	for i, ln := range lines {
		if strings.HasPrefix(ln, "status:") {
			lines[i] = "status: " + next
			done = true
		}
	}
	if !done {
		return "", false
	}
	return strings.Join(lines, "\n") + content[4+end:], true
}

// --- registry helpers ---

func (s *Server) knownProjects() map[string]bool {
	known := map[string]bool{}
	if s.cfg != nil {
		for name := range s.cfg.Sessions {
			known[name] = true
		}
	}
	return known
}

func (s *Server) resolveProject(name string) (string, error) {
	resolved := inbox.ResolveKnownProject(s.knownProjects(), name)
	if resolved == "" {
		return "", fmt.Errorf("проект %q не найден в реестре", name)
	}
	if s.projectPath(resolved) == "" {
		return "", fmt.Errorf("у проекта %q нет пути в реестре", resolved)
	}
	return resolved, nil
}

func (s *Server) projectPath(name string) string {
	if s.cfg == nil {
		return ""
	}
	if info := s.cfg.Sessions[name]; info != nil {
		return info.Path
	}
	return ""
}
