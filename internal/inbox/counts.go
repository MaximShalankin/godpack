// counts.go — счётчики входящих по frontmatter-статусам (п.5:
// `instance list` показывает N unread / M in_progress). Чистое чтение,
// без валидатора: битый фронтматтер молча пропускается.

package inbox

import (
	"os"
	"path/filepath"
	"strings"
)

// Counts возвращает (unread, inProgress) по статусам сообщений в каталоге
// inbox: unread — actual/без статуса, inProgress — accepted/in_progress.
// Терминальные (resolved/rejected/cancelled/…) и archive не считаются.
// Отсутствие каталога — не ошибка: 0/0.
func Counts(inboxDir string) (unread, inProgress int, err error) {
	entries, err := os.ReadDir(inboxDir)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(inboxDir, e.Name()))
		if rerr != nil {
			continue
		}
		fm, perr := ParseFrontmatter(string(raw))
		if perr != nil {
			continue
		}
		switch fm.Status {
		case "", "actual":
			unread++
		case "accepted", "in_progress":
			inProgress++
		}
	}
	return unread, inProgress, nil
}
