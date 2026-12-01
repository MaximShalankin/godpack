package recipes

// global.go — глобальные рецепто-паки.
//
// Источники рецептов:
// - project — <project>/recipes/<name>.json (как сейчас);
// - global — ~/.godpack-recipes/<name>/[<name>.json|*.json].
//
// Каталог global-пака — <name>/, а не один файл: пакет может содержать
// несколько рецептов (основной + вспомогательные), README, скиллы и т.п.
// Резолв имени: сначала project, потом global (project выигрывает
// коллизию). При старте прогона проверяется min_core_version.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// Source — источник рецепта (для list).
type Source string

const (
	SourceProject Source = "project"
	SourceGlobal  Source = "global"
)

// ListEntry — строка `run list`-резолвинга: имя + источник + путь.
type ListEntry struct {
	Name   string `json:"name"`
	Source Source `json:"source"`
	Path   string `json:"path"`
}

// GlobalDir — корень global-рецептов: ~/.godpack-recipes.
func GlobalDir() string { return paths.RecipesD() }

// IsGlobalInstalled — пакет с таким именем уже установлен в global.
func IsGlobalInstalled(name string) bool {
	if !nameRe.MatchString(name) {
		return false
	}
	info, err := os.Stat(filepath.Join(GlobalDir(), name))
	return err == nil && info.IsDir()
}

// LoadGlobal читает рецепт из global-пакета: ищет <name>.json во всех
// пакетах ~/.godpack-recipes/<pkg>/. Пакет = директория с рецептами;
// имя рецепта = имя файла без .json.
func LoadGlobal(name string) (Recipe, error) {
	if !nameRe.MatchString(name) {
		return Recipe{}, fmt.Errorf("recipes: %q: name должен быть kebab-case", name)
	}
	// 1) Прямой путь: ~/.godpack-recipes/<name>/<name>.json (pkg = recipe).
	p := filepath.Join(GlobalDir(), name, name+".json")
	if data, err := os.ReadFile(p); err == nil {
		return Parse(name, data)
	}
	// 2) Поиск по всем пакетам: ~/.godpack-recipes/<pkg>/<name>.json.
	entries, _ := os.ReadDir(GlobalDir())
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		candidate := filepath.Join(GlobalDir(), e.Name(), name+".json")
		if data, err := os.ReadFile(candidate); err == nil {
			return Parse(name, data)
		}
	}
	return Recipe{}, fmt.Errorf("recipes: global %s: не найден в ~/.godpack-recipes", name)
}

// Resolve резолвит имя рецепта по проекту: сначала <project>/recipes/<name>.json
// (SourceProject), потом global — поиск по всем ~/.godpack-recipes/<pkg>/<name>.json
// (SourceGlobal). Возвращает рецепт, источник и путь; ошибка — если нигде
// не найден.
func Resolve(project, name string) (Recipe, Source, string, error) {
	if project != "" {
		p := Path(project, name)
		if data, err := os.ReadFile(p); err == nil {
			r, perr := Parse(name, data)
			if perr != nil {
				return Recipe{}, "", "", perr
			}
			return r, SourceProject, p, nil
		}
	}
	// global: ищем <name>.json во всех пакетах.
	entries, _ := os.ReadDir(GlobalDir())
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		candidate := filepath.Join(GlobalDir(), e.Name(), name+".json")
		if data, err := os.ReadFile(candidate); err == nil {
			r, perr := Parse(name, data)
			if perr != nil {
				return Recipe{}, "", "", perr
			}
			return r, SourceGlobal, candidate, nil
		}
	}
	if project != "" {
		return Recipe{}, "", "", fmt.Errorf("recipes: %s: не найден ни в project (%s/recipes), ни в global (~/.godpack-recipes)",
			name, project)
	}
	return Recipe{}, "", "", fmt.Errorf("recipes: %s: не найден в global (~/.godpack-recipes)", name)
}

// ListAll — union имён рецептов из project и global; для каждого —
// источник и путь. При коллизии project выигрывает.
func ListAll(project string) []ListEntry {
	seen := map[string]bool{}
	var out []ListEntry
	// project — сначала (приоритет выше).
	if project != "" {
		entries, _ := os.ReadDir(filepath.Join(project, "recipes"))
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".json")
			if !nameRe.MatchString(name) {
				continue
			}
			out = append(out, ListEntry{Name: name, Source: SourceProject, Path: Path(project, name)})
			seen[name] = true
		}
	}
	// global — обходим все пакеты и собираем *.json, пропуская перекрытые.
	pkgEntries, _ := os.ReadDir(GlobalDir())
	for _, pe := range pkgEntries {
		if !pe.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(GlobalDir(), pe.Name()))
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			name := strings.TrimSuffix(f.Name(), ".json")
			if !nameRe.MatchString(name) || seen[name] {
				continue
			}
			out = append(out, ListEntry{Name: name, Source: SourceGlobal,
				Path: filepath.Join(GlobalDir(), pe.Name(), f.Name())})
			seen[name] = true
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
