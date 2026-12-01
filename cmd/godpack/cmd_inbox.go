package main

// cmd_inbox.go — `godpack inbox send` (порция 2).
// Протокольные файлы interproj генерируются командой, а не руками:
// каноническое имя (slug from), фронтматтер, атомарная запись, валидация
// через internal/inbox до появления файла на диске.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/inbox"
)

type inboxSendOptions struct {
	To       string
	From     string
	Kind     string
	Title    string
	Body     string
	BodyFile string
	Status   string
	Due      string
	Parent   string
	Reply    string
	Slug     string
	Refs     []string
	Cwd      string
	DryRun   bool
	JSON     bool
}

func cmdInbox(args []string) {
	if len(args) == 0 || args[0] != "send" {
		inboxCLIUsage()
		os.Exit(1)
	}
	if err := cmdInboxSend(args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func inboxCLIUsage() {
	fmt.Fprintln(os.Stderr, `Usage: godpack inbox send --to PROJECT --title TEXT [flags]

  --to PROJECT       получатель (ключ реестра или уникальный алиас)
  --title TEXT       заголовок (H1)
  --kind KIND        request | info | receipt (default request)
  --body TEXT        тело сообщения
  --body-file PATH   тело из файла ("-" = stdin)
  --from PROJECT     отправитель (default: проект cwd по реестру)
  --status S         статус request/info (default actual; receipt не имеет)
  --due YYYY-MM-DD   дедлайн request
  --parent REF       проект:путь (для receipt — исходный файл)
  --reply REF        проект:путь (результат)
  --ref REF          проект:путь (repeatable)
  --slug SLUG        слаг темы (латиница; нужен для кириллических заголовков)
  --cwd DIR          каталог проекта-отправителя
  --dry-run          показать файл, не писать
  --json             JSON-результат

Исходящее остаётся в inbox получателя; в своём inbox/archive/ копия не
создаётся (архивируется только входящее).`)
}

func cmdInboxSend(args []string) error {
	fs := flag.NewFlagSet("inbox send", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var opts inboxSendOptions
	var refs stringList
	fs.StringVar(&opts.To, "to", "", "recipient project")
	fs.StringVar(&opts.From, "from", "", "sender project")
	fs.StringVar(&opts.Kind, "kind", inbox.KindRequest, "request|info|receipt")
	fs.StringVar(&opts.Title, "title", "", "title")
	fs.StringVar(&opts.Body, "body", "", "body")
	fs.StringVar(&opts.BodyFile, "body-file", "", "body file or -")
	fs.StringVar(&opts.Status, "status", "", "status")
	fs.StringVar(&opts.Due, "due", "", "due date")
	fs.StringVar(&opts.Parent, "parent", "", "parent ref")
	fs.StringVar(&opts.Reply, "reply", "", "reply ref")
	fs.StringVar(&opts.Slug, "slug", "", "topic slug")
	fs.StringVar(&opts.Cwd, "cwd", "", "cwd")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "dry run")
	fs.BoolVar(&opts.JSON, "json", false, "json output")
	fs.Var(&refs, "ref", "reference project:path (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	opts.Refs = refs
	cfg := currentConfig()
	if cfg == nil {
		return fmt.Errorf("конфиг не загружен")
	}
	cwd := opts.Cwd
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	path, content, warnings, err := sendInboxMessage(cfg, cwd, opts)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	if opts.JSON {
		data, _ := json.MarshalIndent(map[string]any{
			"path":     path,
			"filename": filepath.Base(path),
			"warnings": warnings,
			"dry_run":  opts.DryRun,
		}, "", "  ")
		fmt.Println(string(data))
		return nil
	}
	if opts.DryRun {
		fmt.Printf("# dry-run: %s\n%s", path, content)
		return nil
	}
	fmt.Println(path)
	return nil
}

// sendInboxMessage — тестируемая часть: резолв проекта, рендер, валидация,
// атомарная запись. В dry-run файл не пишется, path — целевой путь.
func sendInboxMessage(cfg *Config, cwd string, opts inboxSendOptions) (string, string, []string, error) {
	if opts.To == "" {
		return "", "", nil, fmt.Errorf("--to обязателен")
	}
	if opts.Title == "" {
		return "", "", nil, fmt.Errorf("--title обязателен")
	}
	if opts.Kind == "" {
		opts.Kind = inbox.KindRequest
	}
	switch opts.Kind {
	case inbox.KindRequest, inbox.KindInfo, inbox.KindReceipt:
	default:
		return "", "", nil, fmt.Errorf("kind %q: допустимо request | info | receipt", opts.Kind)
	}
	known := inbox.KnownProjects(cfg)
	to := inbox.ResolveKnownProject(known, opts.To)
	if to == "" {
		return "", "", nil, fmt.Errorf("получатель %q не найден в реестре (ключ или уникальный алиас)", opts.To)
	}
	recipient := cfg.Sessions[to]
	if recipient == nil || recipient.Path == "" {
		return "", "", nil, fmt.Errorf("у получателя %q нет path в реестре", to)
	}
	writer := inbox.WriterProject(cfg, cwd)
	from := strings.TrimSpace(opts.From)
	if from == "" {
		from = writer
	}
	if from == "" {
		return "", "", nil, fmt.Errorf("cwd %q вне реестра; передай --from", cwd)
	}
	if canon := inbox.ResolveKnownProject(known, from); canon != "" {
		from = canon
	} else {
		return "", "", nil, fmt.Errorf("отправитель %q не найден в реестре", from)
	}
	if writer != "" && from != writer {
		return "", "", nil, fmt.Errorf("from=%q не совпадает с проектом cwd (%q) — писать от имени другого проекта нельзя", from, writer)
	}
	if opts.Kind == inbox.KindReceipt && opts.Parent == "" {
		return "", "", nil, fmt.Errorf("для receipt обязателен --parent (проект:путь исходного файла)")
	}
	if opts.Kind == inbox.KindReceipt && opts.Status != "" {
		return "", "", nil, fmt.Errorf("receipt не имеет status")
	}
	status := opts.Status
	if opts.Kind != inbox.KindReceipt && status == "" {
		status = "actual"
	}

	slug := strings.TrimSpace(opts.Slug)
	if slug == "" {
		slug = inbox.ProjectSlug(opts.Title)
	}
	if slug == "" {
		return "", "", nil, fmt.Errorf("не удалось получить slug из заголовка (нужна латиница); передай --slug")
	}
	if opts.Kind == inbox.KindReceipt && !strings.HasPrefix(slug, "re-") {
		slug = "re-" + slug
	}
	if len(slug) > 80 {
		slug = strings.Trim(slug[:80], "-")
	}

	body, err := readInboxSendBody(opts)
	if err != nil {
		return "", "", nil, err
	}
	date := time.Now().Format("2006-01-02")
	filename := fmt.Sprintf("%s_from-%s_%s.md", date, inbox.ProjectSlug(from), slug)
	content := renderInboxMessage(inboxMessage{
		Kind: opts.Kind, From: from, To: to, Date: date, Status: status,
		Due: opts.Due, Parent: opts.Parent, Reply: opts.Reply,
		Refs: opts.Refs, Title: opts.Title, Body: body,
	})

	_, checks := inbox.Validate(inbox.ValidationInput{
		Filename:      filename,
		Content:       content,
		ExpectedFrom:  from,
		TargetProject: to,
		KnownProjects: known,
	})
	var warnings []string
	for _, c := range checks {
		if c.Severity == inbox.Deny {
			return "", "", nil, fmt.Errorf("%s: %s", c.Code, c.Message)
		}
		warnings = append(warnings, c.Message)
	}

	dir := filepath.Join(recipient.Path, "inbox")
	path := filepath.Join(dir, filename)
	if opts.DryRun {
		return path, content, warnings, nil
	}
	if _, err := os.Stat(path); err == nil {
		return "", "", nil, fmt.Errorf("файл уже существует: %s", path)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", nil, err
	}
	tmp, err := os.CreateTemp(dir, ".inbox-send-*")
	if err != nil {
		return "", "", nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return "", "", nil, err
	}
	if err := tmp.Close(); err != nil {
		return "", "", nil, err
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, path); err != nil {
		return "", "", nil, err
	}
	return path, content, warnings, nil
}

func readInboxSendBody(opts inboxSendOptions) (string, error) {
	body := opts.Body
	if opts.BodyFile != "" {
		if opts.Body != "" {
			return "", fmt.Errorf("--body и --body-file взаимоисключающие")
		}
		var data []byte
		var err error
		if opts.BodyFile == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(opts.BodyFile)
		}
		if err != nil {
			return "", err
		}
		body = string(data)
	}
	return strings.TrimSpace(body), nil
}

type inboxMessage struct {
	Kind, From, To, Date, Status, Due, Parent, Reply, Title, Body string
	Refs                                                          []string
}

func renderInboxMessage(m inboxMessage) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("proto: 1\n")
	b.WriteString("kind: " + m.Kind + "\n")
	b.WriteString("from: " + m.From + "\n")
	b.WriteString("to: " + m.To + "\n")
	b.WriteString("date: " + m.Date + "\n")
	if m.Kind != inbox.KindReceipt {
		b.WriteString("status: " + m.Status + "\n")
	}
	if m.Due != "" {
		b.WriteString("due: " + m.Due + "\n")
	}
	if m.Parent != "" {
		b.WriteString("parent: " + m.Parent + "\n")
	}
	if len(m.Refs) > 0 {
		b.WriteString("refs:\n")
		for _, r := range m.Refs {
			b.WriteString("  - " + r + "\n")
		}
	}
	if m.Reply != "" {
		b.WriteString("reply: " + m.Reply + "\n")
	}
	b.WriteString("---\n\n# " + m.Title + "\n")
	if m.Body != "" {
		b.WriteString("\n" + m.Body + "\n")
	}
	return b.String()
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}
