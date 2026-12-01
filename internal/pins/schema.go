package pins

import (
	"fmt"
	"math"
	"reflect"
)

// Schema — подмножество JSON Schema, достаточное для валидации,
// документации и будущих форм настроек:
// type/properties/required/enum/items/description. Неизвестные поля
// разрешены (аддитивность, §2.5).
type Schema struct {
	Type        string             `json:"type,omitempty"`
	Description string             `json:"description,omitempty"`
	Properties  map[string]*Schema `json:"properties,omitempty"`
	Required    []string           `json:"required,omitempty"`
	Items       *Schema            `json:"items,omitempty"`
	Enum        []any              `json:"enum,omitempty"`
}

const maxSchemaDepth = 32

// Validate проверяет значение против схемы. nil-схема пропускает всё.
func (s *Schema) Validate(v any) error {
	return validateValue(v, s, 0)
}

func validateValue(v any, s *Schema, depth int) error {
	if s == nil {
		return nil
	}
	if depth > maxSchemaDepth {
		return fmt.Errorf("pins/schema: слишком глубокая схема")
	}
	if len(s.Enum) > 0 && !enumContains(s.Enum, v) {
		return fmt.Errorf("pins/schema: значение %v вне enum", v)
	}
	switch s.Type {
	case "", "any":
		// только enum/вложенность
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("pins/schema: ожидался object, получен %T", v)
		}
		for _, key := range s.Required {
			if _, ok := m[key]; !ok {
				return fmt.Errorf("pins/schema: отсутствует обязательное поле %q", key)
			}
		}
		for key, sub := range s.Properties {
			if val, ok := m[key]; ok {
				if err := validateValue(val, sub, depth+1); err != nil {
					return fmt.Errorf("pins/schema: поле %q: %w", key, err)
				}
			}
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("pins/schema: ожидался array, получен %T", v)
		}
		if s.Items != nil {
			for i, item := range arr {
				if err := validateValue(item, s.Items, depth+1); err != nil {
					return fmt.Errorf("pins/schema: элемент %d: %w", i, err)
				}
			}
		}
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("pins/schema: ожидалась string, получен %T", v)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("pins/schema: ожидался boolean, получен %T", v)
		}
	case "number":
		if !isNumber(v) {
			return fmt.Errorf("pins/schema: ожидалось число, получен %T", v)
		}
	case "integer":
		if !isInteger(v) {
			return fmt.Errorf("pins/schema: ожидался integer, получен %T", v)
		}
	case "null":
		if v != nil {
			return fmt.Errorf("pins/schema: ожидался null, получен %T", v)
		}
	default:
		return fmt.Errorf("pins/schema: неизвестный type %q", s.Type)
	}
	return nil
}

func isNumber(v any) bool {
	switch v.(type) {
	case float64, float32, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64:
		return true
	}
	return false
}

func isInteger(v any) bool {
	switch n := v.(type) {
	case float64:
		return math.Trunc(n) == n
	case float32:
		return float64(n) == math.Trunc(float64(n))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	}
	return false
}

func enumContains(enum []any, v any) bool {
	for _, e := range enum {
		if kindsEqual(e, v) || reflect.DeepEqual(e, v) {
			return true
		}
	}
	return false
}

// kindsEqual сравнивает числа по значению (JSON даёт float64, код — int).
func kindsEqual(a, b any) bool {
	if isNumber(a) && isNumber(b) {
		return toFloat(a) == toFloat(b)
	}
	return false
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int8:
		return float64(n)
	case int16:
		return float64(n)
	case int32:
		return float64(n)
	case int64:
		return float64(n)
	case uint:
		return float64(n)
	case uint8:
		return float64(n)
	case uint16:
		return float64(n)
	case uint32:
		return float64(n)
	case uint64:
		return float64(n)
	}
	return 0
}
