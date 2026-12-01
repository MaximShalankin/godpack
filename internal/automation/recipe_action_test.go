package automation

import (
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func recipeAutomation(actionType, recipe, prompt string) *tconfig.Automation {
	return &tconfig.Automation{
		Name:    "bw",
		Enabled: true,
		Scope:   tconfig.AutomationScopePersonal,
		Trigger: tconfig.AutomationTrigger{Type: "time", At: "09:00"},
		Action: tconfig.AutomationAction{
			Type: actionType, Recipe: recipe, Session: "bookworm",
			Prompt: prompt, Workdir: "/tmp",
		},
	}
}

func TestProblemsRecipeAction(t *testing.T) {
	cfg := &tconfig.Config{}

	// recipe без имени рецепта — проблема; prompt не обязателен
	probs := Problems(cfg, recipeAutomation("recipe", "", ""))
	joined := strings.Join(probs, "; ")
	if !strings.Contains(joined, "action.recipe обязателен") {
		t.Fatalf("ожидалась проблема про пустой recipe, got: %v", probs)
	}
	if strings.Contains(joined, "action.prompt пустой") {
		t.Fatal("prompt не обязателен для type=recipe")
	}

	// валидный recipe-экшен — без проблем по своей части
	probs = Problems(cfg, recipeAutomation("recipe", "bookworm", ""))
	// backend у нас не задан, session задан — проблем быть не должно
	if len(probs) != 0 {
		t.Fatalf("валидный recipe-экшен: %v", probs)
	}

	// неизвестный тип перечисляет recipe в подсказке
	probs = Problems(cfg, recipeAutomation("teleport", "", "p"))
	if !strings.Contains(strings.Join(probs, "; "), "recipe") {
		t.Fatalf("подсказка неизвестного типа без recipe: %v", probs)
	}
}
