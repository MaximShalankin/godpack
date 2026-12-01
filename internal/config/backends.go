// backends.go — градация бэкендов «провайдер → модель».
//
// Backend — именованный набор env (провайдер+точка входа+токен). У
// провайдера бывает несколько моделей: qwen → flash/max/qwen4. Внутри
// JSON-объекта бэкенда ключ "models" держит пер-модельные оверрайды
// (map<alias, map<envKey,value>>) поверх env бэкенда; токен/base_url
// наследуются, не дублируются. В Go-структуре это отдельное поле
// BackendModels (тип значения Backends не меняется — map[string]string),
// а (Un)MarshalJSON Config'а склеивает/расшивает вложенный формат.
package config

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// backendModelsKey — имя ключа внутри JSON-объекта бэкенда.
const backendModelsKey = "models"

// UnmarshalJSON расшивает backends.<id>: плоские строковые ключи → env,
// "models" → BackendModels[<id>]. Для конфигов без models — бит-в-бит
// прежнее поведение (инвариант 1).
func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	aux := struct {
		Backends map[string]json.RawMessage `json:"backends,omitempty"`
		*plain
	}{plain: (*plain)(c)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.Backends == nil {
		c.Backends = nil
		c.BackendModels = nil
		return nil
	}
	envs := make(map[string]map[string]string, len(aux.Backends))
	var models map[string]map[string]map[string]string
	for name, raw := range aux.Backends {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return fmt.Errorf("backends.%s: %w", name, err)
		}
		env := make(map[string]string, len(fields))
		for k, v := range fields {
			if k == backendModelsKey {
				var mm map[string]map[string]string
				if err := json.Unmarshal(v, &mm); err != nil {
					return fmt.Errorf("backends.%s.models: %w", name, err)
				}
				if len(mm) > 0 {
					if models == nil {
						models = map[string]map[string]map[string]string{}
					}
					models[name] = mm
				}
				continue
			}
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Errorf("backends.%s.%s: %w", name, k, err)
			}
			env[k] = s
		}
		envs[name] = env
	}
	c.Backends = envs
	c.BackendModels = models
	return nil
}

// MarshalJSON сериализует BackendModels вложенно в объект бэкенда
// (обратная операция UnmarshalJSON). Без моделей формат неотличим от
// прежнего.
func (c Config) MarshalJSON() ([]byte, error) {
	type plain Config
	if len(c.BackendModels) == 0 {
		return json.Marshal(plain(c))
	}
	aux := struct {
		Backends map[string]any `json:"backends,omitempty"`
		plain
	}{plain: plain(c)}
	merged := make(map[string]any, len(c.Backends))
	for name, env := range c.Backends {
		m := make(map[string]any, len(env)+1)
		for k, v := range env {
			m[k] = v
		}
		merged[name] = m
	}
	for name, mm := range c.BackendModels {
		if len(mm) == 0 {
			continue
		}
		m, ok := merged[name].(map[string]any)
		if !ok {
			m = make(map[string]any, len(mm)+1)
			merged[name] = m
		}
		m[backendModelsKey] = mm
	}
	aux.Backends = merged
	return json.Marshal(aux)
}

// SplitBackendModel делит адрес бэкенда: "qwen/flash" → ("qwen", "flash"),
// "qwen" → ("qwen", ""). Слэш в начале/конце или пустой alias — не адрес
// модели, возвращаем как есть.
func SplitBackendModel(name string) (backend, alias string) {
	name = strings.TrimSpace(name)
	if i := strings.Index(name, "/"); i > 0 && i < len(name)-1 {
		return name[:i], name[i+1:]
	}
	return name, ""
}

// BackendKnown reports whether name addresses a configured backend:
// точное имя бэкенда или "backend/alias" с существующим alias.
func BackendKnown(cfg *Config, name string) bool {
	if cfg == nil || name == "" {
		return false
	}
	if _, ok := cfg.Backends[name]; ok {
		return true
	}
	b, alias := SplitBackendModel(name)
	if alias == "" {
		return false
	}
	if _, ok := cfg.Backends[b]; !ok {
		return false
	}
	_, ok := cfg.BackendModels[b][alias]
	return ok
}

// ResolveBackendEnvByName возвращает env для адреса "qwen" / "qwen/flash":
// мерж env бэкенда + оверрайды alias (alias-ключи перезаписывают базовые).
// Точное имя (в т.ч. «flattened» конфиг контейнера, где полный путь уже
// ключ Backends) пробуется первым. Неизвестный адрес → nil. Возврат —
// свежая map, безопасно мутировать.
func ResolveBackendEnvByName(cfg *Config, name string) map[string]string {
	if cfg == nil || name == "" {
		return nil
	}
	if env, ok := cfg.Backends[name]; ok {
		return copyStringMap(env)
	}
	b, alias := SplitBackendModel(name)
	base, ok := cfg.Backends[b]
	if !ok {
		return nil
	}
	out := copyStringMap(base)
	if alias != "" {
		overrides, ok := cfg.BackendModels[b][alias]
		if !ok {
			return nil // неизвестный alias — как неизвестный бэкенд (warn-only)
		}
		for k, v := range overrides {
			out[k] = v
		}
	}
	return out
}

// BackendModelFlatten — плоский отсортированный список адресов для
// UI-селектов: имена бэкендов + "backend/alias" для каждой модели.
func BackendModelFlatten(cfg *Config) []string {
	if cfg == nil {
		return nil
	}
	out := make([]string, 0, len(cfg.Backends)+8)
	for name := range cfg.Backends {
		out = append(out, name)
		for alias := range cfg.BackendModels[name] {
			out = append(out, name+"/"+alias)
		}
	}
	sort.Strings(out)
	return out
}

// BackendModelAliases — отсортированные alias'ы моделей бэкенда (nil,
// если models не заданы). Для дерева провайдер→модели в /backend и web UI.
func BackendModelAliases(cfg *Config, backend string) []string {
	if cfg == nil {
		return nil
	}
	mm := cfg.BackendModels[backend]
	if len(mm) == 0 {
		return nil
	}
	out := make([]string, 0, len(mm))
	for alias := range mm {
		out = append(out, alias)
	}
	sort.Strings(out)
	return out
}

func copyStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// DisplayBackend — человекочитаемый адрес «до уровня модели»: резолвит
// env по адресу (бэкенд или бэкенд/alias) и возвращает
// "<backend>/<ANTHROPIC_MODEL>" (напр. "qwen/qwen3.8-max"). Адрес без
// резолва/без модели возвращается как есть. Для UI-подписей: подпись
// должна показывать модель, а не только имя провайдера (решение владельца
// 2026-11-30).
func DisplayBackend(cfg *Config, addr string) string {
	if cfg == nil || addr == "" {
		return addr
	}
	env := ResolveBackendEnvByName(cfg, addr)
	if env == nil {
		return addr
	}
	m := env["ANTHROPIC_MODEL"]
	if m == "" {
		return addr
	}
	b, _ := SplitBackendModel(addr)
	return b + "/" + m
}
