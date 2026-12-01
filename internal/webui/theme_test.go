package webui

// theme_test.go — контракт тем: полный набор семантических
// токенов в обеих темах, отсутствие литеральных цветов в компонентном CSS,
// контраст ключевых пар ≥ 4.5:1 (WCAG AA) и реестр тем в theme.js.
// Тест статический: читает go:embed-ассеты, сервер не поднимает.

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// themeTokens — токены, которые обязаны быть определены в каждой теме
// (root = тёмная по умолчанию, :root[data-theme="light"] = светлая).
var themeTokens = []string{
	"field-bg",
	"code-inline-bg", "code-inline-fg", "metric-fg", "line-strong",
	"overlay-scrim", "shadow-modal", "shadow-pop", "shadow-soft",
	"mascot-shadow", "button-active-bg", "button-active-fg",
	"danger-button-bg", "danger-button-line", "danger-button-fg",
	"state-working-bg", "state-working-line", "state-working-fg",
	"state-question-bg", "state-question-line", "state-question-fg",
	"state-error-bg", "state-error-line", "state-error-fg",
	"state-draft-bg", "state-draft-line", "state-draft-fg",
	"event-user-bg", "event-user-line", "event-user-fg",
	"event-assistant-bg", "event-assistant-line", "event-assistant-fg",
	"event-note-fg",
	"event-question-bg", "event-question-line", "event-question-fg",
	"event-answer-bg", "event-answer-line", "event-answer-fg",
	"event-tool-bg", "event-tool-line", "event-tool-fg", "event-tool-summary-fg",
	"event-command-bg", "event-command-line", "event-command-fg",
	"event-command-error-bg", "event-command-error-line", "event-command-error-fg",
	"banner-bg", "banner-line", "banner-fg",
	"banner-bad-bg", "banner-bad-line", "banner-bad-fg",
	"pending-bg", "pending-line", "pending-options-fg",
	"action-output-bg", "action-output-line",
	"action-output-bad-bg", "action-output-bad-line",
	"toast-bg", "toast-line", "toast-bad-line", "toast-bad-fg",
	"success-line", "dot-done", "dot-idle",
	"ring-working", "ring-accent", "row-hover", "hero-tint",
	"attn-error-tint", "attn-question-tint", "md-code-bg",
	"srow-question-tint", "srow-error-tint",
}

// baseTokens — базовая палитра и алиасы (определяются в :root, наследуются).
var baseTokens = []string{
	"bg", "panel", "panel-2", "line", "text", "muted", "dim",
	"accent", "green", "yellow", "red", "cyan", "magenta",
	"text-strong", "text-body", "text-muted", "text-dim",
	"surface-0", "surface-1", "surface-2", "surface-hover",
	"surface-selected", "surface-selected-line",
}

func readWebuiAsset(t *testing.T, name string) string {
	t.Helper()
	data, err := webuiAssets.ReadFile("webui/" + name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

// blockBody возвращает тело CSS-правила с заголовком header.
func blockBody(css, header string) (string, bool) {
	i := strings.Index(css, header)
	if i < 0 {
		return "", false
	}
	i += len(header)
	j := strings.IndexByte(css[i:], '{')
	if j < 0 {
		return "", false
	}
	start := i + j + 1
	end := strings.IndexByte(css[start:], '}')
	if end < 0 {
		return "", false
	}
	return css[start : start+end], true
}

func stripBlock(css, header string) string {
	i := strings.Index(css, header)
	if i < 0 {
		return css
	}
	j := strings.IndexByte(css[i:], '{')
	if j < 0 {
		return css
	}
	start := i + j
	end := strings.IndexByte(css[start:], '}')
	if end < 0 {
		return css
	}
	return css[:i] + css[start+end+1:]
}

var declRe = regexp.MustCompile(`(?m)^\s*(--[a-z0-9-]+)\s*:\s*([^;]+);`)

func parseVars(body string) map[string]string {
	out := map[string]string{}
	for _, m := range declRe.FindAllStringSubmatch(body, -1) {
		out[m[1]] = strings.TrimSpace(m[2])
	}
	return out
}

func requireTokens(t *testing.T, block string, vars map[string]string, tokens []string) {
	t.Helper()
	for _, tok := range tokens {
		if _, ok := vars["--"+tok]; !ok {
			t.Errorf("%s: нет токена --%s", block, tok)
		}
	}
}

var varRefRe = regexp.MustCompile(`^var\(\s*--([a-z0-9-]+)\s*(?:,\s*[^)]*)?\)$`)

// resolveVar разворачивает var(--x) до литерала (глубина ограничена).
func resolveVar(vars map[string]string, name string, depth int) (string, bool) {
	if depth > 8 {
		return "", false
	}
	v, ok := vars["--"+name]
	if !ok {
		return "", false
	}
	if m := varRefRe.FindStringSubmatch(strings.TrimSpace(v)); m != nil {
		return resolveVar(vars, m[1], depth+1)
	}
	if strings.HasPrefix(v, "#") {
		return v, true
	}
	return "", false
}

var hexRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func luminance(hex string) (float64, bool) {
	if !hexRe.MatchString(hex) {
		return 0, false
	}
	v, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		return 0, false
	}
	rgb := []float64{float64(v>>16&0xff) / 255, float64(v>>8&0xff) / 255, float64(v&0xff) / 255}
	lin := func(c float64) float64 {
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(rgb[0]) + 0.7152*lin(rgb[1]) + 0.0722*lin(rgb[2]), true
}

func contrast(a, b string) (float64, bool) {
	la, ok := luminance(a)
	if !ok {
		return 0, false
	}
	lb, ok := luminance(b)
	if !ok {
		return 0, false
	}
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05), true
}

// contrastPairs — текстовые пары токенов, обязанные держать AA (4.5:1).
var contrastPairs = [][2]string{
	{"text", "bg"},
	{"muted", "bg"},
	{"dim", "bg"},
	{"text", "panel"},
	{"dim", "panel"},
	{"dim", "panel-2"},
	{"code-inline-fg", "code-inline-bg"},
	{"metric-fg", "bg"},
	{"text", "surface-selected"},
	{"state-working-fg", "state-working-bg"},
	{"state-question-fg", "state-question-bg"},
	{"state-error-fg", "state-error-bg"},
	{"state-draft-fg", "state-draft-bg"},
	{"event-user-fg", "event-user-bg"},
	{"event-question-fg", "event-question-bg"},
	{"event-answer-fg", "event-answer-bg"},
	{"event-tool-fg", "event-tool-bg"},
	{"event-command-fg", "event-command-bg"},
	{"banner-fg", "banner-bg"},
	{"banner-bad-fg", "banner-bad-bg"},
	{"pending-options-fg", "pending-bg"},
	{"toast-bad-fg", "toast-bg"},
	{"button-active-fg", "button-active-bg"},
	// синтаксис кода — тоже читаемый текст (ревью design, находка 5).
	{"tok-com", "bg"},
	{"tok-str", "bg"},
	{"tok-kw", "bg"},
	{"tok-num", "bg"},
}

func TestThemeTokensAndContrast(t *testing.T) {
	css := readWebuiAsset(t, "style.css")
	rootBody, ok := blockBody(css, ":root")
	if !ok {
		t.Fatal("нет блока :root")
	}
	lightBody, ok := blockBody(css, `:root[data-theme-scheme="light"]`)
	if !ok {
		t.Fatal("нет блока :root[data-theme-scheme=\"light\"]")
	}
	if !strings.Contains(rootBody, "color-scheme: dark;") {
		t.Error(":root: нет color-scheme: dark")
	}
	if !strings.Contains(lightBody, "color-scheme: light;") {
		t.Error("light: нет color-scheme: light")
	}

	rootVars := parseVars(rootBody)
	lightVars := parseVars(lightBody)
	requireTokens(t, ":root", rootVars, baseTokens)
	requireTokens(t, ":root", rootVars, themeTokens)
	requireTokens(t, ":root[data-theme-scheme=light]", lightVars, themeTokens)

	themes := []struct {
		name string
		vars map[string]string
	}{
		{"dark", rootVars},
		{"light", func() map[string]string {
			merged := map[string]string{}
			for k, v := range rootVars {
				merged[k] = v
			}
			for k, v := range lightVars {
				merged[k] = v
			}
			return merged
		}()},
	}
	for _, th := range themes {
		for _, pair := range contrastPairs {
			// event-assistant/none: пропускаем пары, где токена нет.
			a, okA := resolveVar(th.vars, pair[0], 0)
			b, okB := resolveVar(th.vars, pair[1], 0)
			if !okA || !okB {
				continue
			}
			cr, ok := contrast(a, b)
			if !ok {
				continue
			}
			if cr < 4.5 {
				t.Errorf("%s: %s на %s = %.2f:1 (< 4.5)", th.name, pair[0], pair[1], cr)
			}
		}
	}
}

// TestComponentCSSVarsDefined — каждый var(--x) в style.css обязан быть
// определён в :root или в блоке темы (ревью design 2026-11-12, находка 3:
// --mono использовался 12 раз без определения и молча падал в sans).
func TestComponentCSSVarsDefined(t *testing.T) {
	css := readWebuiAsset(t, "style.css")
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`--[a-z0-9-]+\s*:`).FindAllStringSubmatch(css, -1) {
		defined[strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[0]), ":"))] = true
	}
	// usages с фолбэком (var(--x, ...)) не считаем: они не падают молча.
	withFallback := regexp.MustCompile(`var\([^()]*,[^()]*\)`)
	for i := 0; i < 3; i++ {
		css = withFallback.ReplaceAllString(css, "var()")
	}
	varRe := regexp.MustCompile(`var\((--[a-z0-9-]+)`)
	seen := map[string]bool{}
	for _, m := range varRe.FindAllStringSubmatch(css, -1) {
		name := m[1]
		if seen[name] || defined[name] {
			continue
		}
		seen[name] = true
		line := strings.Count(css[:m[0][1]], "\n") + 1
		t.Errorf("var(%s) используется, но нигде не определён (первая строка %d)", name, line)
	}
}

// TestComponentCSSHasNoLiteralColors — компонентный CSS ссылается только
// на токены; литеральные цвета допустимы лишь в блоках тем.
func TestComponentCSSHasNoLiteralColors(t *testing.T) {
	css := readWebuiAsset(t, "style.css")
	rest := stripBlock(css, ":root")
	rest = stripBlock(rest, `:root[data-theme-scheme="light"]`)
	// Фолбэки var(--x, #fff) — не нарушение: убираем var(...) целиком.
	varRe := regexp.MustCompile(`var\([^()]*\)`)
	for i := 0; i < 3; i++ {
		rest = varRe.ReplaceAllString(rest, "var()")
	}
	if loc := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).FindAllStringIndex(rest, -1); len(loc) > 0 {
		for _, l := range loc {
			line := strings.Count(rest[:l[0]], "\n") + 1
			t.Errorf("литеральный hex в компонентном CSS, строка %d: %s", line,
				strings.TrimSpace(strings.Split(rest, "\n")[line-1]))
		}
	}
	if loc := regexp.MustCompile(`rgba?\(`).FindAllStringIndex(rest, -1); len(loc) > 0 {
		for _, l := range loc {
			line := strings.Count(rest[:l[0]], "\n") + 1
			t.Errorf("литеральный rgb(a) в компонентном CSS, строка %d: %s", line,
				strings.TrimSpace(strings.Split(rest, "\n")[line-1]))
		}
	}
}

// TestThemeRegistry — реестр тем и дефолт (светлая) на месте.
func TestThemeRegistry(t *testing.T) {
	js := readWebuiAsset(t, "theme.js")
	for _, want := range []string{
		"window.godpackTheme", "godpack:themechange", "godpack.theme",
		"prefers-color-scheme", "auto", "light", "dark",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("theme.js: нет %q", want)
		}
	}
	if !strings.Contains(js, "DEFAULT_MODE = 'light'") {
		t.Error("theme.js: дефолт должен быть light (решение владельца 2026-11-12)")
	}
	// Контракт id ≠ схема (ревью design 2026-11-12, находка 1/P0):
	// data-theme несёт id темы (auto → схема), схема — отдельно.
	for _, want := range []string{
		`root.setAttribute('data-theme', resolvedId)`,
		`root.setAttribute('data-theme-scheme', scheme)`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("theme.js: нет %q — контракт id/схемы сломан", want)
		}
	}
	html := readWebuiAsset(t, "index.html")
	for _, want := range []string{`id="set-themes"`, `id="theme-toggle"`, `data-theme="light"`} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html: нет %q", want)
		}
	}
	app := readWebuiAsset(t, "app.js")
	for _, want := range []string{"window.godpackTheme", "onThemeChange", "theme: themeManager()"} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js: нет %q", want)
		}
	}
}
