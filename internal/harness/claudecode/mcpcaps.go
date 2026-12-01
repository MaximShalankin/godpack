package claudecode

// mcpcaps.go — capability-контракт MCP-серверов (фикс
//): сервер декларирует `requires` (""|host-exec|network),
// окружение сессии — профиль возможностей; инъекция фильтрует
// несовместимое. Механизм общий, не частный случай vault: когда
// vault-core переедет на сетевой транспорт, декларация меняется с
// host-exec на network — контейнер увидит vault без переделки.
//
// Точки применения:
// - binaries.go (runClaudeRaw): в контейнере claude запускается с
// --strict-mcp-config --mcp-config <отфильтрованный файл> —
// хостовые бинарники не спавнятся (нет ENOENT);
// - hooks SessionStart: честная строка о скрытых серверах.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Требования MCP-сервера (requires).
const (
	// McpRequiresNone — ничего не нужно, работает везде.
	McpRequiresNone = ""
	// McpRequiresHostExec — spawn бинарника на хосте сессии
	// (vault-mcp сегодня: ~/bin, данные на хосте).
	McpRequiresHostExec = "host-exec"
	// McpRequiresNetwork — удалённый MCP-транспорт (HTTP/SSE).
	McpRequiresNetwork = "network"
)

// defaultMcpRequires — декларации-данные: vault → host-exec,
// пока vault-core не переехал на network (roadmap). godpack-inbox
// не декларирован: его бинарь смонтирован в контейнер (/195) —
// работает везде.
var defaultMcpRequires = map[string]string{
	"vault": McpRequiresHostExec,
}

// McpProfile — возможности окружения сессии.
type McpProfile struct {
	HostExec bool // spawn хостовых бинарников (host-сессии)
	Network  bool // сеть до удалённых сервисов
}

// InContainerProcess — процесс godpack/claude запущен в контейнере
// (Spec ставит GODPACK_CONTAINER=1; /.dockerenv — fallback ручных
// запусков). Дублировать обнаружение в cmd — не нужно, граница тут.
func InContainerProcess() bool {
	if os.Getenv("GODPACK_CONTAINER") == "1" {
		return true
	}
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// DetectMcpProfile — профиль текущего окружения: контейнер контракта
// не имеет host-exec (образ несёт только agent CLI и
// linux-бинарь godpack), сеть есть (egress по — отдельная
// политика); хост — всё есть.
func DetectMcpProfile() McpProfile {
	if InContainerProcess() {
		return McpProfile{HostExec: false, Network: true}
	}
	return McpProfile{HostExec: true, Network: true}
}

// Supports — профиль покрывает требование сервера.
func (p McpProfile) Supports(requires string) bool {
	switch requires {
	case McpRequiresNone:
		return true
	case McpRequiresHostExec:
		return p.HostExec
	case McpRequiresNetwork:
		return p.Network
	}
	return false // неизвестное требование — честное «не поддерживаем»
}

// RequiresForServer — требование сервера: явная декларация проекта
// (override, конфиг godpack) → дефолт → "" (работает везде).
func RequiresForServer(name string, override map[string]string) string {
	if v, ok := override[name]; ok {
		return v
	}
	return defaultMcpRequires[name]
}

// FilterProjectMcp — прочитать <cwd>/.mcp.json и вырезать серверы,
// чьи requires не поддерживаются профилем profile. Возвращает JSON без
// скрытых серверов (прочие ключи сохранены) и имена скрытых (sorted).
// Нет файла или битый JSON → (nil, nil, err-для-битого/nil-для-нет-файла);
// скрытых нет → (исходный JSON нормализованный НЕ возвращаем: nil, nil,
// nil) — вызывающий не меняет запуск claude.
func FilterProjectMcp(cwd string, override map[string]string) (filtered []byte, hidden []string, err error) {
	raw, err := os.ReadFile(filepath.Join(cwd, ".mcp.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, nil, err
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || len(servers) == 0 {
		return nil, nil, nil
	}
	profile := DetectMcpProfile()
	for name := range servers {
		if !profile.Supports(RequiresForServer(name, override)) {
			hidden = append(hidden, name)
		}
	}
	if len(hidden) == 0 {
		return nil, nil, nil
	}
	sort.Strings(hidden)
	for _, name := range hidden {
		delete(servers, name)
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, hidden, err
	}
	return out, hidden, nil
}

// HiddenMcpLine — честная строка для SessionStart-контекста: какие
// MCP-серверы скрыты в этом окружении и почему. Пусто — ничего не скрыто
// (строку не печатаем, «не имитируй»).
func HiddenMcpLine(cwd string, override map[string]string) string {
	_, hidden, err := FilterProjectMcp(cwd, override)
	if err != nil || len(hidden) == 0 {
		return ""
	}
	where := "в контейнере"
	if !InContainerProcess() {
		where = "в этом окружении"
	}
	return "⚠️ MCP " + strings.Join(hidden, ", ") +
		": недоступен " + where + " (requires host-exec) — инструменты этих серверов не вызывать, они отфильтрованы из .mcp.json сессии."
}
