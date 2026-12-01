package schema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestSchemaCoversAllActionFields(t *testing.T) {
	s := ActionSchema()
	if s.Version != Version || s.Name != "automation.action" {
		t.Fatalf("schema header=%+v", s)
	}
	seen := map[string]bool{}
	for _, f := range s.Fields {
		if f.Name == "" || f.Type == "unknown" {
			t.Fatalf("bad field %+v", f)
		}
		if strings.TrimSpace(f.Description) == "" {
			t.Errorf("field %q has no description", f.Name)
		}
		if seen[f.Name] {
			t.Errorf("duplicate field %q", f.Name)
		}
		seen[f.Name] = true
	}
	// Каждое экспортированное JSON-поле типа должно попасть в схему.
	rt := jsonFields(tconfig.AutomationAction{})
	for name := range rt {
		if !seen[name] {
			t.Errorf("schema missing field %q", name)
		}
	}
}

func TestSchemaInstanceContract(t *testing.T) {
	byName := map[string]Field{}
	for _, f := range ActionSchema().Fields {
		byName[f.Name] = f
	}
	if f := byName["merge"]; len(f.Enum) != 3 || f.Default != "review" {
		t.Fatalf("merge=%+v", f)
	}
	if f := byName["max_tokens"]; f.Type != "integer" || len(f.RequiredFor) != 1 || f.RequiredFor[0] != "instance" {
		t.Fatalf("max_tokens=%+v", f)
	}
	if f := byName["import"]; len(f.ItemEnum) != 3 {
		t.Fatalf("import=%+v", f)
	}
	if f := byName["workdir"]; len(f.AppliesTo) != 3 || f.AppliesTo[0] != "spawn" {
		t.Fatalf("workdir=%+v", f)
	}
	//: recipe-экшен — enum содержит recipe, поле recipe только
	// для него, prompt не обязателен для recipe (промпт = протокол рецепта).
	if f := byName["type"]; !enumHas(f.Enum, "recipe") {
		t.Fatalf("type enum без recipe: %+v", f)
	}
	if f := byName["recipe"]; len(f.AppliesTo) != 1 || f.AppliesTo[0] != "recipe" {
		t.Fatalf("recipe=%+v", f)
	}
	if f := byName["prompt"]; f.Required || len(f.RequiredFor) != 4 {
		t.Fatalf("prompt=%+v", f)
	}
	if f := byName["keep_on_failure"]; f.Default != true {
		t.Fatalf("keep_on_failure=%+v", f)
	}
	if f := byName["reuse"]; f.Default != "new" || len(f.Enum) != 4 {
		t.Fatalf("reuse=%+v", f)
	}
}

func TestSchemaJSONStable(t *testing.T) {
	data, err := json.Marshal(ActionSchema())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"schema_version":1`) ||
		!strings.Contains(string(data), `"name":"automation.action"`) {
		t.Fatalf("json=%s", data)
	}
}

func jsonFields(v any) map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeOf(v)
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		tag := f.Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if name == "" {
			name = f.Name
		}
		if name != "-" {
			out[name] = true
		}
	}
	return out
}

func enumHas(enum []string, v string) bool {
	for _, e := range enum {
		if e == v {
			return true
		}
	}
	return false
}
