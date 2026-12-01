package instances

import "strings"

// BaseSession — mother-имя для child-сессии `<base>--iNNN`; пусто, если
// имя не выглядит как child экземпляра. Единый парсер для main (filtered
// config) и internal/permissions (наследование access-политики,
// /).
func BaseSession(name string) string {
	i := strings.LastIndex(name, "--")
	if i <= 0 {
		return ""
	}
	suffix := name[i+2:]
	if len(suffix) < 2 || suffix[0] != 'i' {
		return ""
	}
	for _, r := range suffix[1:] {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return name[:i]
}
