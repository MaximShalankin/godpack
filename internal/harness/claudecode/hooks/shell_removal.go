package hooks

// shell_removal.go — общий разбор удаляющих команд для Bash-гейтов
//. Точный shell-парсер не нужен: цель — не блокировать
// команду, где rm бьёт по /tmp, а inbox/vault лишь упоминаются рядом
// (несколько реальных проектов, 2026-10-12…2026-11-06).

import (
	"path/filepath"
	"strings"
)

var removalCommands = map[string]bool{
	"rm": true, "unlink": true, "rmdir": true, "shred": true,
}

var commandPrefixes = map[string]bool{
	"sudo": true, "command": true, "env": true, "nohup": true,
	"time": true, "nice": true,
}

// removalTargets возвращает аргументы-пути команд удаления. Строка режется
// по ; | & и переводу строки; env-присваивания и префиксы (sudo, env, …)
// пропускаются. Переменные и globs не раскрываются — это эвристика для
// гейта, а не shell.
func removalTargets(cmd string) []string {
	var out []string
	for _, seg := range strings.FieldsFunc(cmd, func(r rune) bool {
		return r == ';' || r == '\n' || r == '|' || r == '&'
	}) {
		fields := strings.Fields(seg)
		i := 0
		for i < len(fields) {
			f := strings.Trim(fields[i], "`\"'")
			if strings.Contains(f, "=") && !strings.HasPrefix(f, "-") {
				i++
				continue
			}
			if commandPrefixes[filepath.Base(f)] {
				i++
				continue
			}
			break
		}
		if i >= len(fields) || !removalCommands[filepath.Base(strings.Trim(fields[i], "`\"'"))] {
			continue
		}
		for _, a := range fields[i+1:] {
			a = strings.Trim(a, "`\"'")
			a = strings.TrimRight(a, ";,()&|>")
			if a == "" || strings.HasPrefix(a, "-") {
				continue
			}
			out = append(out, a)
		}
	}
	return out
}
