package addons

// theme_assets_test.go — контракт тем для аддонов: CSS-хром
// панелей использует только core-токены var(--…); литеральные цвета
// допустимы лишь в canvas-арте (вне CSS-шаблона). Тест статический:
// читает ассеты встроенных аддонов из дерева исходников.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var cssTemplateRe = regexp.MustCompile("(?s)const CSS = `(.*?)`;")
var colorLiteralRe = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`)

// stripVarCalls убирает var(--token, fallback) вместе с вложенными
// скобками (в fallback бывает rgba(…)).
func stripVarCalls(s string) string {
	for {
		i := strings.Index(s, "var(")
		if i < 0 {
			return s
		}
		depth := 0
		j := i + 3
		for ; j < len(s); j++ {
			if s[j] == '(' {
				depth++
			} else if s[j] == ')' {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		if j >= len(s) {
			return s
		}
		s = s[:i] + "V" + s[j+1:]
	}
}

func TestAddonCSSUsesThemeTokens(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("*", "assets", "*.js"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("не найдены ассеты аддонов")
	}
	checked := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		m := cssTemplateRe.FindStringSubmatch(string(data))
		if m == nil {
			continue // у аддона нет CSS-шаблона (только canvas/инлайн var)
		}
		checked++
		css := stripVarCalls(m[1])
		if loc := colorLiteralRe.FindAllStringIndex(css, -1); len(loc) > 0 {
			for _, l := range loc {
				line := strings.Count(css[:l[0]], "\n") + 1
				t.Errorf("%s: литеральный цвет в CSS-хроме, строка %d: %s", f, line,
					strings.TrimSpace(strings.Split(css, "\n")[line-1]))
			}
		}
	}
	if checked == 0 {
		t.Fatal("не найден ни один CSS-шаблон аддона — тест потерял цель")
	}
}
