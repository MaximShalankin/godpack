package main

// pins_actions_catalog.go — типизированный каталог действий для
// out.session.action: input/output-схемы и capabilities
// по каждому зарегистрированному действию; частые операции (compact,
// context, last) доступны ещё и отдельными пинами out.session.<op>.

import (
	"context"

	"github.com/MaximShalankin/godpack/internal/pins"
)

// ActionIODescriptor — запись каталога действий.
type ActionIODescriptor struct {
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Input        *pins.Schema `json:"input"`
	Output       *pins.Schema `json:"output"`
	Capabilities []string     `json:"capabilities"`
}

// BuildActionCatalog — каталог по живому реестру действий.
func BuildActionCatalog() []ActionIODescriptor {
	specs := RegisteredActions()
	out := make([]ActionIODescriptor, 0, len(specs))
	for _, s := range specs {
		out = append(out, ActionIODescriptor{
			Name:         s.Name,
			Description:  s.Description,
			Input:        actionInputSchema(),
			Output:       actionDetailSchema(),
			Capabilities: actionCapabilities(s.Name),
		})
	}
	return out
}

// actionInputSchema — общий вход реестра: session + строка args
// (разбор аргументов остаётся за действием).
func actionInputSchema() *pins.Schema {
	return &pins.Schema{Type: "object", Properties: map[string]*pins.Schema{
		"session": {Type: "string"},
		"args":    {Type: "string"},
	}}
}

// actionDetailSchema — detail провайдера actions (pinActionIO.detail).
func actionDetailSchema() *pins.Schema {
	return &pins.Schema{Type: "object", Properties: map[string]*pins.Schema{
		"name":        {Type: "string"},
		"messages":    {Type: "array", Items: &pins.Schema{Type: "string"}},
		"errors":      {Type: "array", Items: &pins.Schema{Type: "string"}},
		"attachments": {Type: "array", Items: &pins.Schema{Type: "object"}},
		"progress":    {Type: "object"},
		"keyboards":   {Type: "array", Items: &pins.Schema{Type: "object"}},
	}}
}

// actionCapabilities — что действие может вернуть/затронуть (advisory).
func actionCapabilities(name string) []string {
	caps := []string{"session", "messages"}
	switch name {
	case "photo", "file":
		caps = append(caps, "attachments")
	case "schedule", "auth", "help":
		caps = append(caps, "keyboards")
	}
	return caps
}

// typedSessionActions — операции, вынесенные в отдельные пины.
var typedSessionActions = []struct {
	Name  string
	Title string
	Desc  string
}{
	{"compact", "Compact session", "Типизированная операция: /compact (сжатие контекста)."},
	{"context", "Session context", "Типизированная операция: /context (использование окна)."},
	{"last", "Last reply", "Типизированная операция: /last (повтор последнего ответа)."},
}

// sessionActionFn — шов для тестов типизированных пинов.
var sessionActionFn = sessionActionProvider

// typedActionProvider — out.session.<op>: тот же провайдер реестра
// действий, но name фиксирован пином (вызов не может его подменить).
func typedActionProvider(name string) pins.ProviderFunc {
	return func(ctx context.Context, c pins.Call) (pins.ProviderResult, error) {
		payload := map[string]any{"name": name}
		for k, v := range c.PayloadMap() {
			if k != "name" {
				payload[k] = v
			}
		}
		c.Payload = payload
		return sessionActionFn(ctx, c)
	}
}
