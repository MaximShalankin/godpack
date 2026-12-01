// Package schema генерирует контракт automation.action из Go-типов
// (slice 1). Типы/enum/default/required — из полей и тегов,
// человеческие описания — из metadata-карты. Тест полноты не даёт
// схеме разъехаться с config.AutomationAction.
package schema

import (
	"reflect"
	"strings"

	"github.com/MaximShalankin/godpack/internal/automation"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

const Version = 1

type Field struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	RequiredFor []string `json:"required_for,omitempty"`
	AppliesTo   []string `json:"applies_to,omitempty"`
	Default     any      `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	ItemEnum    []string `json:"item_enum,omitempty"`
	Description string   `json:"description"`
}

type Schema struct {
	Version int     `json:"schema_version"`
	Name    string  `json:"name"`
	Fields  []Field `json:"fields"`
}

var descriptions = map[string]string{
	"type":            "Действие: spawn, inject, headless, instance или recipe (прогон сценария).",
	"session":         "Сессия/топик; для instance — родительская сессия, из которой создаётся child.",
	"workdir":         "Рабочий каталог для spawn/headless; для recipe — каталог проекта с recipes/ (опционально: по умолчанию путь сессии).",
	"prompt":          "Текст задачи, отправляемый агенту; для recipe — опциональная преамбула к протоколу сценария.",
	"backend":         "Backend для запуска; пусто — default_backend.",
	"if_missing":      "inject: spawn или skip, если сессии нет.",
	"max_turns":       "headless: лимит ходов агента.",
	"allowed_tools":   "headless: список разрешённых инструментов.",
	"avoid_peak":      "Не запускать в пиковое окно backend'а.",
	"max_late_min":    "Насколько опоздание окна ещё допустимо (минуты).",
	"ref":             "instance: git ref/base для child; пусто — HEAD.",
	"harness":         "instance: harness ребёнка — claudecode (пусто = parent), generic (T0/T1, наблюдение через /screen); opencode для детей пока не поддерживается.",
	"merge":           "instance: review (parent review), auto (merge с QA) или discard (без merge).",
	"import":          "instance: что забрать из child до удаления — vault, tickets или all.",
	"topic":           "instance: none, child или on-failure; on-failure пишет в parent-топик.",
	"stream":          "instance: off, summary или live — стриминг событий в топик.",
	"notify":          "instance: none, parent, child или both — куда финальный summary.",
	"permissions":     "instance: gated, inherit или full.",
	"max_tokens":      "instance: cost guard; обязателен, 0 — явно без лимита.",
	"keep_on_failure": "instance: сохранить worktree/trace при ошибке (дефолт true).",
	"retention_days":  "instance: сколько дней хранить worktree упавшего child (0 — сразу).",
	"reuse":           "instance: new, same-task, reset или kill.",
	"max_age_hours":   "instance: срок жизни child для reuse; 0 — без лимита.",
	"max_reuse_runs":  "instance: сколько раз переиспользовать child; 0 — без лимита.",
	"reset_force":     "instance: разрешить reset при коммитах/грязном worktree.",
	"if_running":      "instance: skip или queue, если child уже работает.",
	"recipe":          "recipe: имя сценария recipes/<name>.json в каталоге проекта; промпт собирается из протокола рецепта.",
}

var appliesTo = map[string][]string{
	"workdir":         {"spawn", "headless", "recipe"},
	"recipe":          {"recipe"},
	"if_missing":      {"inject"},
	"max_turns":       {"headless"},
	"allowed_tools":   {"headless"},
	"ref":             {"instance"},
	"harness":         {"instance"},
	"merge":           {"instance"},
	"import":          {"instance"},
	"topic":           {"instance"},
	"stream":          {"instance"},
	"notify":          {"instance"},
	"permissions":     {"instance"},
	"max_tokens":      {"instance"},
	"keep_on_failure": {"instance"},
	"retention_days":  {"instance"},
	"reuse":           {"instance"},
	"max_age_hours":   {"instance"},
	"max_reuse_runs":  {"instance"},
	"reset_force":     {"instance"},
	"if_running":      {"instance"},
}

var required = map[string]bool{
	"type": true, "session": true,
}

var requiredFor = map[string][]string{
	"workdir":    {"spawn", "headless"},
	"max_tokens": {"instance"},
	"prompt":     {"spawn", "inject", "headless", "instance"}, // recipe собирает промпт из протокола
}

var defaults = map[string]any{
	"merge":           automation.InstanceMergeReview,
	"topic":           automation.InstanceTopicNone,
	"stream":          automation.InstanceStreamOff,
	"notify":          automation.InstanceNotifyNone,
	"permissions":     automation.InstancePermissionsGated,
	"reuse":           automation.InstanceReuseNew,
	"if_running":      automation.InstanceIfRunningSkip,
	"keep_on_failure": true,
	"retention_days":  automation.DefaultInstanceRetentionDays,
	"max_age_hours":   automation.DefaultInstanceMaxAgeHours,
	"max_reuse_runs":  automation.DefaultInstanceMaxReuseRuns,
	"reset_force":     false,
	"ref":             "HEAD",
	"max_turns":       automation.DefaultHeadlessMaxTurns,
	"max_late_min":    automation.DefaultMaxLateMin,
}

var itemEnums = map[string][]string{
	"import": {"vault", "tickets", "all"},
}

// ActionSchema — контракт полей automation.action.
func ActionSchema() Schema {
	t := reflect.TypeOf(tconfig.AutomationAction{})
	out := Schema{Version: Version, Name: "automation.action"}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		name := jsonName(f)
		if name == "" || name == "-" {
			continue
		}
		ft := f.Type
		for ft.Kind() == reflect.Ptr {
			ft = ft.Elem()
		}
		field := Field{
			Name:        name,
			Type:        typeName(ft),
			Required:    required[name],
			RequiredFor: copyStrings(requiredFor[name]),
			AppliesTo:   copyStrings(appliesTo[name]),
			Default:     defaults[name],
			Enum:        enumValues(f.Tag.Get("enum")),
			ItemEnum:    copyStrings(itemEnums[name]),
			Description: descriptions[name],
		}
		out.Fields = append(out.Fields, field)
	}
	return out
}

func jsonName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if tag == "" {
		return f.Name
	}
	return strings.Split(tag, ",")[0]
}

func typeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int64:
		return "integer"
	case reflect.Slice:
		return "array"
	default:
		return "unknown"
	}
}

func enumValues(tag string) []string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return nil
	}
	return strings.Split(tag, "|")
}

func copyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}
