package main

// action_diff.go — /diff: показать git-изменения сессии или
// экземпляра одним действием в Telegram и web UI. Read-only: никаких
// коммитов/push. Большой diff в Telegram уходит файлом, в web — текстом
// в панель результата (у web-лимита выше потолок).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

const (
	diffTelegramLimit = 3500
	diffWebLimit      = 200_000
)

func actionDiff(ctx *ActionContext, args string) error {
	mode, target, err := parseDiffArgs(args)
	if err != nil {
		return ctx.Errorf("❌ %v", err)
	}
	if ctx == nil || ctx.Config == nil {
		return fmt.Errorf("config не загружен")
	}
	name, path, err := resolveDiffTarget(ctx, target)
	if err != nil {
		return ctx.Errorf("❌ %v", err)
	}
	root, err := gitOutput(path, "rev-parse", "--show-toplevel")
	if err != nil {
		return ctx.Errorf("❌ %s: не git-репозиторий (%v)", name, err)
	}
	root = strings.TrimSpace(root)
	branch, _ := gitOutput(root, "rev-parse", "--abbrev-ref", "HEAD")
	head, _ := gitOutput(root, "rev-parse", "--short", "HEAD")
	branch, head = strings.TrimSpace(branch), strings.TrimSpace(head)

	status, _ := gitOutput(root, "status", "--porcelain")
	status = strings.TrimSpace(status)
	if status == "" {
		ctx.Infof("✅ %s (%s @ %s): нет изменений", name, firstNonEmpty2(branch, "?"), firstNonEmpty2(head, "?"))
		return nil
	}

	stat, _ := gitOutput(root, "diff", "HEAD", "--stat")
	stat = strings.TrimSpace(stat)
	var untracked []string
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "?? ") {
			untracked = append(untracked, strings.TrimSpace(strings.TrimPrefix(line, "?? ")))
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📝 diff: %s (%s @ %s)\n", name, firstNonEmpty2(branch, "?"), firstNonEmpty2(head, "?"))
	if stat != "" {
		b.WriteString("\n" + stat + "\n")
	} else {
		b.WriteString("\nизменений в отслеживаемых файлах нет\n")
	}
	if len(untracked) > 0 {
		fmt.Fprintf(&b, "\nнеотслеживаемые (не в diff): %s\n", strings.Join(untracked, ", "))
	}

	if mode != "stat" {
		diff, _ := gitOutput(root, "diff", "HEAD")
		diff = strings.TrimSpace(diff)
		if diff != "" {
			if strings.Contains(diff, "Binary files ") {
				b.WriteString("\n⚠️ есть бинарные файлы — показаны сводкой\n")
			}
			b.WriteString("\n```diff\n" + diff + "\n```\n")
		}
	}

	text := b.String()
	limit := diffTelegramLimit
	if ctx.Source == eventlog.SourceUI {
		limit = 50_000 // обычный режим — компактно; --full — до 200k
		if mode == "full" {
			limit = diffWebLimit
		}
	}
	if runes := []rune(text); len(runes) > limit {
		trimmed := string(runes[:limit]) + "\n… (усечено)"
		if ctx.Source == eventlog.SourceUI {
			ctx.Infof("%s", trimmed)
			return nil
		}
		// Telegram: полный diff файлом, в чат — начало.
		f, ferr := os.CreateTemp("", "godpack-diff-*.patch")
		if ferr == nil {
			_, werr := f.WriteString(text)
			cerr := f.Close()
			if werr == nil && cerr == nil && ctx.IO != nil {
				if aerr := ctx.IO.Attachment("file", f.Name(), "полный diff: "+name); aerr == nil {
					ctx.Infof("%s", trimmed+"\n\nполный diff — файлом выше")
					return nil
				}
			}
			_ = os.Remove(f.Name())
		}
		ctx.Infof("%s", trimmed)
		return nil
	}
	ctx.Infof("%s", text)
	return nil
}

// parseDiffArgs — /diff [--stat|--full] [session|path].
func parseDiffArgs(args string) (mode, target string, err error) {
	mode = "default"
	for _, a := range strings.Fields(args) {
		switch a {
		case "--stat":
			mode = "stat"
		case "--full":
			mode = "full"
		default:
			if strings.HasPrefix(a, "-") {
				return "", "", fmt.Errorf("неизвестный флаг %q; usage: /diff [--stat|--full] [session|path]", a)
			}
			if target != "" {
				return "", "", fmt.Errorf("лишний аргумент %q; usage: /diff [--stat|--full] [session|path]", a)
			}
			target = a
		}
	}
	return mode, target, nil
}

// resolveDiffTarget — имя сессии из реестра или существующий каталог.
func resolveDiffTarget(ctx *ActionContext, target string) (name, path string, err error) {
	if target != "" {
		if info := ctx.Config.Sessions[target]; info != nil && info.Path != "" {
			return target, info.Path, nil
		}
		if fi, statErr := os.Stat(target); statErr == nil && fi.IsDir() {
			return filepath.Base(target), target, nil
		}
		return "", "", fmt.Errorf("сессия/каталог %q не найден", target)
	}
	if ctx.Session == "" {
		return "", "", fmt.Errorf("нет текущей сессии: укажи /diff <session|path>")
	}
	info := ctx.Config.Sessions[ctx.Session]
	if info == nil || info.Path == "" {
		return "", "", fmt.Errorf("у сессии %q нет path", ctx.Session)
	}
	return ctx.Session, info.Path, nil
}
