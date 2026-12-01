package main

// cmd_recipes_install.go — `godpack run install <git-url>`.
// Клон git-репозитория → копирование *.json + README/skill в
// ~/.godpack-recipes/<name>/. Отдельный файл, чтобы не раздувать
// cmd_recipes.go.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/MaximShalankin/godpack/internal/recipes"
	"github.com/MaximShalankin/godpack/internal/semver"
)

// recipesInstallExcludes — что НЕ копируем из git-клона в global-пакет.
var recipesInstallExcludes = map[string]bool{
	".git": true, ".github": true, ".gitignore": true,
	".venv": true, "node_modules": true, "__pycache__": true,
	// recipes/ из репо уплощается в корень пака отдельным проходом выше —
	// не дублируем вложенно.
	"recipes": true,
}

// recipesInstallExts — что копируем. *.json (рецепты) обязательно; README
// и скиллы (.md, .sh) — опционально. Бинарники/скрипты не кладём.
var recipesInstallExts = map[string]bool{
	".json": true, ".md": true, ".txt": true, ".sh": true,
}

// recipePkgNameRe — kebab-case для имени пакета рецептов.
var recipePkgNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// runCtlInstall — клон git-репозитория → установка global-рецепта.
func runCtlInstall(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: godpack run install <git-url> [--name NAME]")
	}
	nameOverride := ""
	var rest []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--name" && i+1 < len(args):
			nameOverride = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--name="):
			nameOverride = strings.TrimPrefix(args[i], "--name=")
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: godpack run install <git-url> [--name NAME]")
	}
	url := rest[0]

	name := nameOverride
	if name == "" {
		name = addonIDFromURL(url) // переиспользуем resolver из cmd_addons
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if !recipePkgNameRe.MatchString(name) {
		return fmt.Errorf("name %q не kebab-case", name)
	}
	dest := filepath.Join(recipes.GlobalDir(), name)
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("рецепт %q уже установлен в %s (используйте rm -rf для переустановки)", name, dest)
	}

	// clone.
	tmp, err := os.MkdirTemp("", "godpack-recipe-clone-*")
	if err != nil {
		return fmt.Errorf("temp dir: %w", err)
	}
	defer os.RemoveAll(tmp)
	cloneURL := applyGitToken(url)
	cloneDest := filepath.Join(tmp, "repo")
	cmd := exec.Command("git", "clone", "--depth=1", cloneURL, cloneDest)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone: %v (проверьте URL; env GODPACK_GIT_TOKEN подставляется для HTTPS)", err)
	}

	// поиск рецептов: в корне ИЛИ в подкаталоге recipes/.
	recipeFiles, err := discoverRecipeFiles(cloneDest)
	if err != nil {
		return err
	}
	if len(recipeFiles) == 0 {
		return fmt.Errorf("в репозитории не найдено ни одного *.json (ожидался рецепт или recipes/<name>.json)")
	}

	// валидация и min_core_version всех рецептов пакета.
	for _, rf := range recipeFiles {
		rname := strings.TrimSuffix(filepath.Base(rf), ".json")
		data, err := os.ReadFile(rf)
		if err != nil {
			return fmt.Errorf("чтение %s: %v", rf, err)
		}
		r, perr := recipes.Parse(rname, data)
		if perr != nil {
			return fmt.Errorf("битый рецепт %s: %v", rf, perr)
		}
		if r.MinCoreVersion != "" {
			if err := semver.CheckMin(version, r.MinCoreVersion); err != nil {
				return fmt.Errorf("рецепт %s: %v", rname, err)
			}
		}
	}

	// копирование в dest. Рецепты кладём в КОРЕНЬ пакета (flat):
	// резолвер global.go сканирует ~/.godpack-recipes/<pkg>/*.json в один
	// уровень, поэтому recipes/<name>.json из репо уплощается в <name>.json
	// (bug на parent-приёмке: пак с recipes/-подкаталогом был
	// невидим для run list/validate).
	if err := os.MkdirAll(dest, 0700); err != nil {
		return fmt.Errorf("mkdir %s: %v", dest, err)
	}
	for _, rf := range recipeFiles {
		data, err := os.ReadFile(rf)
		if err != nil {
			_ = os.RemoveAll(dest)
			return fmt.Errorf("чтение %s: %v", rf, err)
		}
		if err := os.WriteFile(filepath.Join(dest, filepath.Base(rf)), data, 0600); err != nil {
			_ = os.RemoveAll(dest)
			return fmt.Errorf("запись: %v", err)
		}
	}
	if err := copyRecipeTree(cloneDest, dest); err != nil {
		_ = os.RemoveAll(dest)
		return fmt.Errorf("копирование: %v", err)
	}
	fmt.Printf("✅ рецепт-пакет %q установлен в %s (%d файлов)\n", name, dest, len(recipeFiles))
	return nil
}

// discoverRecipeFiles — ищет *.json в корне и recipes/ репозитория.
func discoverRecipeFiles(root string) ([]string, error) {
	var out []string
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, filepath.Join(root, e.Name()))
		}
	}
	subEntries, _ := os.ReadDir(filepath.Join(root, "recipes"))
	for _, e := range subEntries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, filepath.Join(root, "recipes", e.Name()))
		}
	}
	return out, nil
}

// copyRecipeTree — перенос разрешённых файлов из src в dst.
func copyRecipeTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		parts := strings.Split(rel, string(os.PathSeparator))
		if recipesInstallExcludes[parts[0]] {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		ext := strings.ToLower(filepath.Ext(info.Name()))
		if !recipesInstallExts[ext] {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	})
}

// checkMinCoreVersion — проверка версии ядра против min_core_version.
// Использует version из main.go (ldflags-substituted).
func checkMinCoreVersion(min string) error {
	return semver.CheckMin(version, min)
}
