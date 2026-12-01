// Package config owns the godpack configuration: types, file load/save
// with legacy migration, and path helpers. Extraction from the flat
// main package Р3.1(а).
//
// Domain validations stay in the main-package loadConfigTo wrapper and move
// with their domains: peak windows (peak.go) is still there; the interpreter
// and automation validators already live in internal/interp and
// internal/automation.
package config

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ContainerRef — значение `sessions.<name>.container`:
// JSON-форма — bool (`true`/`false`) или строка-профиль. Отсутствие поля =
// host-сессия; поведение старых сессий не меняется.
type ContainerRef struct {
	Enabled bool
	Profile string
}

func (c *ContainerRef) UnmarshalJSON(data []byte) error {
	var b bool
	if err := json.Unmarshal(data, &b); err == nil {
		c.Enabled = b
		c.Profile = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		c.Enabled = s != ""
		c.Profile = s
		return nil
	}
	return fmt.Errorf("container: ожидается bool или имя профиля, получено %s", data)
}

func (c ContainerRef) MarshalJSON() ([]byte, error) {
	if c.Profile != "" {
		return json.Marshal(c.Profile)
	}
	return json.Marshal(c.Enabled)
}

// ChannelRef — транспорт-нейтральный адрес канала (
// эпик multi-chat): где живёт сессия за пределами godpack.
// Channel/Thread — строками: у MM thread ts, у Slack channel id —
// числовая семантика TG тут не предполагается.
type ChannelRef struct {
	Transport string `json:"transport"`        // telegram|mattermost|slack
	Channel   string `json:"channel"`          // chat id / channel id (строкой)
	Thread    string `json:"thread,omitempty"` // topic / thread ts (пусто = без треда)
}

// Ref возвращает адрес сессии в заданном транспорте из сохранённых
// Refs (без синтеза: LoadTo досыпает TG-эквивалент в память, а этот
// метод честно отражает только записанное).
func (s *SessionInfo) Ref(transport string) (ChannelRef, bool) {
	if s == nil {
		return ChannelRef{}, false
	}
	for _, ref := range s.Refs {
		if strings.EqualFold(ref.Transport, transport) {
			return ref, true
		}
	}
	return ChannelRef{}, false
}

// SessionInfo stores information about a session
type SessionInfo struct {
	TopicID int64 `json:"topic_id"`
	// Refs — адреса сессии по транспортам, аддитивно к
	// TopicID: для telegram зеркалит {GroupID, TopicID}; синтез — в
	// LoadTo в памяти, конфиг на диск не пишется.
	Refs            []ChannelRef `json:"refs,omitempty"`
	Path            string       `json:"path"`
	ClaudeSessionID string       `json:"claude_session_id,omitempty"`
	Backend         string       `json:"backend,omitempty"` // backend name (key in Config.Backends); empty = use DefaultBackend
	// Harness — агент-CLI сессии (порция 8б): "" / "claudecode"
	// = Claude Code в tmux; "opencode" = opencode server-режим.
	Harness string `json:"harness,omitempty"`
	// AgentSessionID / AgentPort — состояние opencode-сессии: id сессии
	// (ses_…, переживает рестарты — SQLite) и порт её сервера (для adopt
	// после рестарта listener'а, без повторного spawn).
	AgentSessionID string `json:"agent_session_id,omitempty"`
	AgentPort      int    `json:"agent_port,omitempty"`
	// InboxMode — долгосрочная политика реакции на inbox:
	// off | lazy | force | queue. Пусто = lazy (обратная совместимость).
	InboxMode string `json:"inbox_mode,omitempty"`
	// MMChannel — канал Mattermost сессии: имя канала
	// в team из transports.mattermost.team. Пусто = default_channel
	// транспорта, если задан. Ref {transport:"mattermost"} синтезируется
	// в LoadTo в памяти (на диск — только явные refs).
	MMChannel string `json:"mm_channel,omitempty"`
	// Recipe — сессия-прогон рецепта (С1): имя рецепта, чей
	// спавн создал сессию. Законный сожитель пути проекта (pane-резолвер
	// различает их); владелец interproj-адресации — сессия БЕЗ
	// маркера.
	Recipe string `json:"recipe,omitempty"`
	// Container — контейнерный режим сессии:
	// true/false или имя профиля. nil = host-сессия (прежнее поведение).
	Container *ContainerRef `json:"container,omitempty"`
	// EgressLevel — уровень исходящего доступа контейнера:
	// none|locked|open; пусто = container.egress_level (дефолт open).
	// Имеет смысл только в режиме container.egress=proxy.
	EgressLevel string `json:"egress_level,omitempty"`
	// EgressAllow — дополнительные домены locked-allowlist для этой
	// сессии (поверх curated-дефолта и container.egress_allow).
	EgressAllow []string `json:"egress_allow,omitempty"`
}

// ContainerEnabled — включён ли контейнерный режим у сессии.
func (s *SessionInfo) ContainerEnabled() bool {
	return s != nil && s.Container != nil && s.Container.Enabled
}

// Config stores bot configuration and session mappings
type Config struct {
	ConfigVersion int    `json:"config_version,omitempty"` // схема конфига; 0/отсутствие = до версионирования (мигрируется в 1 при первой загрузке)
	BotToken      string `json:"bot_token,omitempty"`      // пустой не сериализуем: filtered config контейнера не должен содержать даже ключ
	ChatID        int64  `json:"chat_id"`                  // Private chat for simple commands
	GroupID       int64  `json:"group_id,omitempty"`       // Group with topics for sessions
	// ObserverChatID — чат/группа наблюдателя: получает
	// зеркало уведомлений без кнопок; входящие оттуда игнорируются
	// с аудитом. 0 — выключено.
	ObserverChatID int64                        `json:"observer_chat_id,omitempty"`
	Sessions       map[string]*SessionInfo      `json:"sessions,omitempty"`     // session name -> session info
	ProjectsDir    string                       `json:"projects_dir,omitempty"` // Base directory for new projects (default: ~)
	Away           bool                         `json:"away"`
	Enabled        bool                         `json:"enabled"` // Bot enabled/disabled toggle
	OAuthToken     string                       `json:"oauth_token,omitempty"`
	DefaultBackend string                       `json:"default_backend,omitempty"` // backend name used when session has no Backend tag
	Backends       map[string]map[string]string `json:"backends,omitempty"`        // backend name -> env vars (e.g. ANTHROPIC_BASE_URL, ANTHROPIC_AUTH_TOKEN)
	// BackendModels — градация «провайдер → модель»:
	// backend -> alias -> env-оверрайды (ANTHROPIC_MODEL, лимиты
	// CLAUDE_CODE_*). Сериализуется вложенно в backends.<id>.models
	// (см. (Un)MarshalJSON в backends.go). Токен/base_url наследуются.
	BackendModels map[string]map[string]map[string]string `json:"-"`
	PeakWindows   map[string][]PeakWindow                 `json:"peak_windows,omitempty"` // backend name -> peak-load windows
	Interpreter   InterpreterConfig                       `json:"interpreter,omitempty"`  // LLM hook-interpretation
	Automations   []Automation                            `json:"automations,omitempty"`  // scheduled/event-driven agent runs
	Feed          FeedConfig                              `json:"feed,omitempty"`         // status feed recording (F8)
	UI            UIConfig                                `json:"ui,omitempty"`           // local web console
	Pins          PinsConfig                              `json:"pins,omitempty"`         // локальный API пинов
	Permissions   PermissionsConfig                       `json:"permissions,omitempty"`  // права/доступы
	Addons        map[string]AddonConfig                  `json:"addons,omitempty"`       // переключатели аддонов; отсутствие ключа = дефолт аддона
	Features      FeaturesConfig                          `json:"features,omitempty"`     // per-project фичи: глобальные дефолты (v2)
	Instance      InstanceConfig                          `json:"instance,omitempty"`     // sub-harness mode: open|guarded
	Harness       HarnessConfig                           `json:"harness,omitempty"`      // generic CLI-адаптер
	Container     ContainerConfig                         `json:"container,omitempty"`    // Docker-сессии: дефолты
	TTS           TTSConfig                               `json:"tts,omitempty"`          // TTS для /audio*
	Proxies       map[string]ProxyConfig                  `json:"proxies,omitempty"`      // локальные API-шлюзы,
	// ProxyDirect — явный direct-маркер backend'ов (R8): даже если URL
	// совпадает с origin прокси, backend остаётся прямым (omlx и т.п.).
	ProxyDirect []string `json:"proxy_direct_backends,omitempty"`
	// Budgets — мягкие дневные капы токенов (A): warn/degrade
	// post-hoc по записям usage. Выключено по умолчанию; block — 196B.
	Budgets BudgetsConfig `json:"budgets,omitempty"`
	// Policy — принципалы доступа входящих: явные записи
	// {transport, channel, user, role}; дефолт deny, owner синтезируется
	// из ChatID в памяти.
	Policy PolicyConfig `json:"policy,omitempty"`
	// Transports — входящие транспорты помимо Telegram.
	// Аддитивно; отсутствие ключа = только Telegram, как раньше.
	Transports TransportsConfig `json:"transports,omitempty"`
	// McpRequires — явные декларации requires MCP-серверов проекта
	//: ""|host-exec|network. Дефолты (vault → host-exec) —
	// в harness/claudecode/mcpcaps.go; эта карта их перекрывает.
	McpRequires map[string]string `json:"mcp_requires,omitempty"`
}

// BudgetsConfig — политика дневных бюджетов токенов (A).
// Скоупы: projects (проект), backends (backend), defaults (флот —
// сумма всех записей дня). Приоритет разрешения политики для записи
// (project, backend): projects[project] → backends[backend] → defaults.
// Присутствие ключа решает политику целиком: явный day_tokens<=0 в
// projects/backends — осознанное «без капа» (освобождение от defaults).
type BudgetsConfig struct {
	Enabled  bool                   `json:"enabled,omitempty"`
	Defaults BudgetScope            `json:"defaults,omitempty"`
	Backends map[string]BudgetScope `json:"backends,omitempty"`
	Projects map[string]BudgetScope `json:"projects,omitempty"`
}

// BudgetScope — кап одного скоупа. DayTokens — сумма in+cache+out за
// календарный день (локальное время); <=0 = капа нет. Action: ""/warn —
// уведомление + аудит; degrade — переключить backend сессий скоупа на
// DegradeTo (вступает при рестарте сессии) + уведомление + аудит.
// block — только 196B (нужны счётчики gateway), здесь не поддержан.
type BudgetScope struct {
	DayTokens int64  `json:"day_tokens,omitempty"`
	Action    string `json:"action,omitempty"`
	DegradeTo string `json:"degrade_to,omitempty"`
}

// FeaturesConfig — глобальные дефолты per-project фич (v2).
// Project override — <project>/godpack.features.json; приоритет:
// project > defaults > Feature.Default в реестре.
type FeaturesConfig struct {
	Defaults map[string]bool `json:"defaults,omitempty"`
}

// TTSConfig — пути к TTS-инструментарию (/audio*).
// Пустые поля вычисляются от Dir; пустой Dir = <godpack-home>/.godpack-tts
// (установка описана в docs/tts.md).
type TTSConfig struct {
	Dir    string `json:"dir,omitempty"`    // каталог с venv/скриптом/ref-голосом
	Python string `json:"python,omitempty"` // пусто = Dir/.venv/bin/python3
	Script string `json:"script,omitempty"` // пусто = Dir/tts_generate.py
	Ref    string `json:"ref,omitempty"`    // пусто = Dir/ref_voice.m4a
}

// ContainerConfig — дефолты контейнерного режима.
type ContainerConfig struct {
	// Image — тег образа агента; пусто = container.DefaultImage.
	Image string `json:"image,omitempty"`
	// Limits — ресурсные лимиты контейнеров; пустые
	// поля = дефолты internal/container (DefaultMemory/DefaultCPUs/
	// DefaultPidsLimit). Capabilities/no-new-privileges не настраиваются:
	// всегда drop ALL + no-new-privileges.
	Limits ContainerLimits `json:"limits,omitempty"`
	// Egress — политика исходящего трафика контейнеров:
	// ""/"off" — прежнее поведение (дефолтный bridge, egress открыт);
	// "proxy" — внутренняя сеть godpack-agents + squid-прокси (fail-closed:
	// прокси нездоров → спавн отказан).
	Egress string `json:"egress,omitempty"`
	// EgressImage — тег образа прокси; пусто = container.DefaultEgressImage.
	EgressImage string `json:"egress_image,omitempty"`
	// EgressPort — порт прокси; 0 = container.DefaultEgressPort (3128).
	EgressPort int `json:"egress_port,omitempty"`
	// EgressLevel — уровень исходящего доступа по умолчанию:
	// none|locked|open; пусто = open (поведение не меняется).
	// Переопределяется per-session через sessions.<name>.egress_level.
	EgressLevel string `json:"egress_level,omitempty"`
	// EgressAllow — расширение curated locked-allowlist (домены, в т.ч.
	// с ведущей точкой для поддоменов) для всех locked-сессий.
	EgressAllow []string `json:"egress_allow,omitempty"`
	// StatsIntervalSec — интервал сэмплинга потребления контейнеров в
	// eventlog (фаза 0): 0/пусто = дефолт 10с, <0 = выкл.
	StatsIntervalSec int `json:"stats_interval_sec,omitempty"`
}

// ContainerLimits — переопределяемые ресурсные лимиты контейнера.
type ContainerLimits struct {
	Memory string `json:"memory,omitempty"` // docker --memory, напр. "768m"
	CPUs   string `json:"cpus,omitempty"`   // docker --cpus, напр. "2"
	Pids   int64  `json:"pids,omitempty"`   // docker --pids-limit
}

// ContainerEgressMode — режим egress контейнерных сессий:
// "proxy" только при явном "proxy"; пустое/неизвестное значение — "off"
// (поведение без конфига не меняется).
func (c *Config) ContainerEgressMode() string {
	if c != nil && c.Container.Egress == "proxy" {
		return "proxy"
	}
	return "off"
}

// Уровни egress контейнерных сессий: градация исходящего
// доступа в режиме container.egress=proxy. Лестница: none (только
// gateway) → locked (gateway + curated allowlist) → open (полный
// интернет через прокси, поведение). Режим "off" — legacy
// вне лестницы (container.egress, не уровень).
const (
	EgressLevelNone   = "none"
	EgressLevelLocked = "locked"
	EgressLevelOpen   = "open"
)

// ValidateEgressLevel — строгая проверка уровня:
// пустое значение = дефолт (open), неизвестное — ОШИБКА загрузки
// конфига, а не молчаливый off (находка bookworm: тихий fail в более
// закрытый/открытый режим недопустим — владелец должен увидеть опечатку).
func ValidateEgressLevel(v string) error {
	switch v {
	case "", EgressLevelNone, EgressLevelLocked, EgressLevelOpen:
		return nil
	}
	return fmt.Errorf("egress_level %q: ожидается none|locked|open", v)
}

// ContainerEgressLevel — уровень egress по умолчанию для контейнерных
// сессий; пустое значение конфига = open (поведение).
func (c *Config) ContainerEgressLevel() string {
	if c != nil && c.Container.EgressLevel != "" {
		return c.Container.EgressLevel
	}
	return EgressLevelOpen
}

// SessionEgressLevel — эффективный уровень сессии: per-session override
// (sessions.<name>.egress_level) → глобальный container.egress_level →
// open. Валидность гарантируется строгой проверкой при загрузке.
func (c *Config) SessionEgressLevel(name string) string {
	if c != nil {
		if info := c.Sessions[name]; info != nil && info.EgressLevel != "" {
			return info.EgressLevel
		}
	}
	return c.ContainerEgressLevel()
}

// ProxyConfig — локальный API-шлюз: процесс, которым
// управляет godpack (LiteLLM и т.п.). Backend'ы привязываются к шлюзу
// по origin ANTHROPIC_BASE_URL или явно через Backends.
type ProxyConfig struct {
	Command               string            `json:"command"`
	Args                  []string          `json:"args,omitempty"`
	Env                   map[string]string `json:"env,omitempty"`
	Dir                   string            `json:"dir,omitempty"`
	HealthURL             string            `json:"health_url,omitempty"`
	Start                 string            `json:"start,omitempty"`   // lazy|eager|manual
	Restart               string            `json:"restart,omitempty"` // on-failure|never
	Log                   string            `json:"log,omitempty"`
	StartTimeoutS         int               `json:"start_timeout_s,omitempty"`
	StopTimeoutS          int               `json:"stop_timeout_s,omitempty"`
	RestartOnConfigChange bool              `json:"restart_on_config_change,omitempty"`
	Backends              []string          `json:"backends,omitempty"` // явная привязка (override URL)
}

// HarnessConfig — настройки harness-адаптеров. Сейчас
// реализован только generic; first-class (claudecode/opencode) живут
// кодом и сюда не переезжают.
type HarnessConfig struct {
	Generic GenericHarnessConfig `json:"generic,omitempty"`
}

// GenericHarnessConfig — профиль «любой TUI-CLI в tmux»:
// bin/args задают команду, ready_regex — готовность, startup_regex/
// startup_keys — стартовый диалог (например, trust каталога у Codex).
type GenericHarnessConfig struct {
	Bin           string   `json:"bin,omitempty"`
	Args          []string `json:"args,omitempty"`
	ReadyRegex    string   `json:"ready_regex,omitempty"`
	StartupRegex  string   `json:"startup_regex,omitempty"`
	StartupKeys   []string `json:"startup_keys,omitempty"`
	TranscriptDir string   `json:"transcript_dir,omitempty"`
}

// InstanceConfig — режим sub-harness-экземпляров:
// open (default) — full-write + advisory claims; guarded — v1 zones/gates.
type InstanceConfig struct {
	Mode string `json:"mode,omitempty"` // ""/"open" | "guarded"
	// HeavyExclude — дополнительные repo-relative пути/glob'ы, которые
	// light-sparse не чекаутит (в дополнение к дефолтному списку).
	HeavyExclude []string `json:"heavy_exclude,omitempty"`
	// HeavyMaxMB — порог «тяжёлого» tracked-файла для точечного exclude;
	// 0 — дефолт 10 MB, <0 — отключить size-based exclude.
	HeavyMaxMB int `json:"heavy_max_mb,omitempty"`
	// QACommand — команда интеграционного gate (sh -c). Пусто — автоопределение
	// (go test / make test / npm test / pytest / cargo test).
	QACommand string `json:"qa_command,omitempty"`
	// QATimeoutSec — таймаут QA-команды; 0 — 600 секунд.
	QATimeoutSec int `json:"qa_timeout_sec,omitempty"`
	// CrossSession — политика Claude Code cross-session messaging для
	// sub-harness: off (дефолт) | inbound | on. Parent не ограничивается.
	CrossSession string `json:"cross_session,omitempty"`
	// MergeMode — как /instance merge завершает ребёнка: parent (дефолт) —
	// триггер review в parent-сессию, решение принимает родитель; auto —
	// автоматический whole-branch merge (старое поведение).
	MergeMode string `json:"merge_mode,omitempty"`
	// MaxActive — сколько активных детей (requested|creating|active) можно
	// держать в проекте одновременно. Указатель, чтобы
	// отличать «не задано» (nil → дефолт 8) от явного 0 (детей нельзя);
	// -1 — без лимита.
	MaxActive *int `json:"max_active,omitempty"`
}

// DefaultInstanceMaxActive — дефолт лимита активных детей (MaxActive nil).
const DefaultInstanceMaxActive = 8

// InstanceMaxActive возвращает эффективный лимит: nil → 8; -1 → без
// лимита; 0 → детям нельзя; N>0 → максимум N.
func (c *Config) InstanceMaxActive() int {
	if c == nil || c.Instance.MaxActive == nil {
		return DefaultInstanceMaxActive
	}
	return *c.Instance.MaxActive
}

// InstanceCrossSession возвращает политику дочерних экземпляров
// (дефолт off: child не общается с parent через SendMessage).
func (c *Config) InstanceCrossSession() string {
	if c == nil || c.Instance.CrossSession == "" {
		return "off"
	}
	switch c.Instance.CrossSession {
	case "off", "inbound", "on":
		return c.Instance.CrossSession
	default:
		return "off"
	}
}

// ObserverChatConflict §5: observer-контур не должен
// пересекаться с владельцем (chat_id/group_id): observer-гейт входящих
// стоит раньше owner-гейта, пересечение глушит владельца. 0 — выключено,
// конфликта нет.
func (c *Config) ObserverChatConflict(id int64) bool {
	return id != 0 && (id == c.ChatID || id == c.GroupID)
}

// InstanceMode returns the effective mode ("open" when unset).
func (c *Config) InstanceMode() string {
	if c == nil || c.Instance.Mode == "" {
		return "open"
	}
	return c.Instance.Mode
}

// InstanceMergeMode returns the effective merge policy: "parent" (default)
// or "auto". Unknown values fall back to the safe parent-review mode.
func (c *Config) InstanceMergeMode() string {
	if c == nil || c.Instance.MergeMode == "" {
		return "parent"
	}
	switch c.Instance.MergeMode {
	case "auto":
		return "auto"
	default:
		return "parent"
	}
}

// AddonConfig — переключатель аддона (`addons.<id>.enabled`). Enabled=nil —
// не задано, действует дефолт аддона (у встроенных — включён).
type AddonConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
	// Settings — значения формы настроек аддона; схема
	// приходит из манифеста (addons.Manifest.Settings).
	Settings map[string]any `json:"settings,omitempty"`
}

// UIConfig configures the local-only web UI. It is bound to
// 127.0.0.1 and is NOT exposed externally; Telegram remains the only outbound
// channel. Enabled is false by default until the ticket is accepted.
type UIConfig struct {
	Enabled            bool `json:"enabled"`
	Port               int  `json:"port,omitempty"`                 // default 8787
	EventRetentionDays int  `json:"event_retention_days,omitempty"` // default 30
}

// PinsConfig — локальный API пинов. Сервер пинов
// поднимается вместе с listener'ом независимо от ui.enabled; Enabled —
// только kill-switch (nil = включён).
type PinsConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
	// Wires — провода (`in.* → out.*`), отредактированные в web UI
	//. Пользовательские хранятся целиком; встроенные —
	// только enabled-оверрайд (Builtin=true, определение живёт в коде).
	Wires []WireConfig `json:"wires,omitempty"`
}

// WireConfig — формат провода в конфиге. Совпадает с pins.Wire по полям;
// конвертация — в cmd/godpack, чтобы config не зависел от шины.
// Enabled=nil означает «включён» (дефолт провода).
type WireConfig struct {
	ID            string         `json:"id"`
	Title         string         `json:"title,omitempty"`
	Enabled       *bool          `json:"enabled,omitempty"`
	Builtin       bool           `json:"builtin,omitempty"`
	From          string         `json:"from"`
	Match         map[string]any `json:"match,omitempty"`
	To            string         `json:"to"`
	Target        string         `json:"target,omitempty"`
	Payload       map[string]any `json:"payload,omitempty"`
	AllowOnReplay bool           `json:"allow_on_replay,omitempty"`
	MaxPerMinute  int            `json:"max_per_minute,omitempty"`
}

// PinsEnabled сообщает, включён ли API пинов (default true).
func (c *Config) PinsEnabled() bool {
	if c == nil || c.Pins.Enabled == nil {
		return true
	}
	return *c.Pins.Enabled
}

// PermissionsConfig — политика доступа. Секция аддитивная:
// отсутствие = дефолты (safe-пины разрешены, опасные запрещены, агент full).
// Порядок вычисления: session override → project policy → defaults.
type PermissionsConfig struct {
	Owner    string                        `json:"owner,omitempty"`
	Projects map[string]ProjectPermissions `json:"projects,omitempty"`
}

// ProjectPermissions — политика проекта; ключ проекта = имя сессии реестра
// (sessions.<name>).
type ProjectPermissions struct {
	Agent    AgentPermissions              `json:"agent,omitempty"`
	Pins     PinPermissions                `json:"pins,omitempty"`
	Tools    ToolPermissions               `json:"tools,omitempty"`
	Sessions map[string]SessionPermissions `json:"sessions,omitempty"`
}

// SessionPermissions — override на уровне сессии; наследует проект.
type SessionPermissions struct {
	Agent AgentPermissions `json:"agent,omitempty"`
	Pins  PinPermissions   `json:"pins,omitempty"`
	Tools ToolPermissions  `json:"tools,omitempty"`
}

// AgentPermissions — автономия агента: full (текущий дефолт) | gated.
type AgentPermissions struct {
	Autonomy string `json:"autonomy,omitempty"` // "" | "full" | "gated"
	TimeoutS int    `json:"timeout_s,omitempty"`
}

// PinPermissions — гранты пинов: deny запрещает даже безопасный пин,
// dangerous разрешает опасный (по умолчанию они запрещены).
type PinPermissions struct {
	Deny      []string `json:"deny,omitempty"`
	Dangerous []string `json:"dangerous,omitempty"`
}

// ToolPermissions — политика инструментов агента: глобусы
// по имени tool (`mcp__<server>__<tool>`, `*` — любой суффикс).
// deny побеждает allow; непустой allow — allowlist (неперечисленное
// запрещено); warn — разрешено с уведомлением владельцу. Сессия
// приоритетнее проекта. Пустая секция = текущий дефолт (всё разрешено).
type ToolPermissions struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
	Warn  []string `json:"warn,omitempty"`
}

// FeedConfig configures the status-feed recorder (F8). Recording
// is ON by default (Record == nil); set record:false to disable. Files live
// under Dir (default ~/.godpack-logs/feed) and are pruned after RetentionDays.
type FeedConfig struct {
	Record        *bool  `json:"record,omitempty"`
	Dir           string `json:"dir,omitempty"`
	RetentionDays int    `json:"retention_days,omitempty"`
	IntervalS     int    `json:"interval_s,omitempty"` // default 15s; 5 = каждый тик writer'а
}

// Automation describes one scheduled or event-driven
// agent run: "trigger → action". State (last_run etc.) lives in a separate
// file ~/.godpack-automation-state.json, NOT here — see automation.go.
type Automation struct {
	Name    string            `json:"name"`              // key for state and /schedule
	Enabled bool              `json:"enabled"`           // must be set true explicitly in config
	Scope   string            `json:"scope,omitempty"`   // "project" | "personal"
	Project string            `json:"project,omitempty"` // session name for scope=project
	Trigger AutomationTrigger `json:"trigger"`
	Action  AutomationAction  `json:"action"`
}

// Automation visibility scopes. Scope is product-facing:
// it decides WHERE /schedule shows and controls the automation. The action
// target (Action.Session) is a separate concern.
const (
	AutomationScopeProject  = "project"
	AutomationScopePersonal = "personal"
)

// AutomationTrigger describes when an automation fires. Type "time" is
// ; "file"/"http" come with (dynamic jobs — the event
// IS the job — do not need static config entries).
type AutomationTrigger struct {
	Type string   `json:"type"`           // "time"; "event" slice 5; "file","http" —
	Days []string `json:"days,omitempty"` // "mon".."sun" as in PeakWindow; empty = every day
	At   string   `json:"at,omitempty"`   // "HH:MM" in LOCAL machine time (unlike PeakWindow's UTC!)
	// Event — входной пин для trigger.type=event (default in.instance.event).
	Event string `json:"event,omitempty"`
	// Kinds — какие payload.kind запускают (пусто = все). Для instance:
	// created|failed|finished|merged.
	Kinds []string `json:"kinds,omitempty"`
}

// AutomationAction describes what an automation does when fired.
type AutomationAction struct {
	Type         string   `json:"type" enum:"spawn|inject|headless|instance|recipe"` // action type
	Session      string   `json:"session"`                                           // session/topic name (instance: parent session)
	Workdir      string   `json:"workdir,omitempty"`                                 // for spawn/headless; recipe: каталог проекта с recipes/
	Prompt       string   `json:"prompt"`                                            // may be multiline; recipe: опциональная преамбула к протоколу
	Backend      string   `json:"backend,omitempty"`                                 // → SessionInfo.Backend / resolveBackendEnv
	IfMissing    string   `json:"if_missing,omitempty" enum:"spawn|skip"`            // inject: default skip
	MaxTurns     int      `json:"max_turns,omitempty"`                               // headless, default 15
	AllowedTools []string `json:"allowed_tools,omitempty"`                           // headless, e.g. ["Read","Bash(git *)"]
	AvoidPeak    bool     `json:"avoid_peak,omitempty"`
	MaxLateMin   int      `json:"max_late_min,omitempty"` // default 120

	// --- instance action (post-0.1) ---
	// Ref — git ref/base для child; пусто = HEAD.
	Ref string `json:"ref,omitempty"`
	// Harness — harness ребёнка (п4): claudecode (пусто =
	// parent.Harness) | opencode | generic. Non-claude ребёнок — T0/T1
	// (без хуков/eventlog, docs/harness.md §1.1): merge/QA-механика
	// parent'а рассчитана на Claude-панели, наблюдение — через /screen.
	Harness string `json:"harness,omitempty" enum:"claudecode|opencode|generic"`
	// Merge — review (default) | auto | discard.
	Merge string `json:"merge,omitempty" enum:"review|auto|discard"`
	// Import — что забрать из child перед удалением: vault, tickets, all.
	Import []string `json:"import,omitempty"`
	// Topic — none (default) | child | on-failure; on-failure пишет в parent.
	Topic string `json:"topic,omitempty" enum:"none|child|on-failure"`
	// Stream — off (default) | summary | live.
	Stream string `json:"stream,omitempty" enum:"off|summary|live"`
	// Notify — none (default) | parent | child | both.
	Notify string `json:"notify,omitempty" enum:"none|parent|child|both"`
	// Permissions — gated (default) | inherit | full.
	Permissions string `json:"permissions,omitempty" enum:"gated|inherit|full"`
	// MaxTokens — cost guard; nil = обязателен для instance, 0 = без лимита.
	MaxTokens *int64 `json:"max_tokens,omitempty"`
	// KeepOnFailure — nil/true = сохранить worktree/trace; false = удалить.
	KeepOnFailure *bool `json:"keep_on_failure,omitempty"`
	// RetentionDays — сколько дней хранить worktree упавшего child; nil=7, 0=сразу.
	RetentionDays *int `json:"retention_days,omitempty"`
	// Reuse — new (default) | same-task | reset | kill.
	Reuse string `json:"reuse,omitempty" enum:"new|same-task|reset|kill"`
	// MaxAgeHours — срок жизни child для reuse; nil=24, 0=без лимита.
	MaxAgeHours *int `json:"max_age_hours,omitempty"`
	// MaxReuseRuns — сколько раз можно переиспользовать child; nil=5, 0=без лимита.
	MaxReuseRuns *int `json:"max_reuse_runs,omitempty"`
	// ResetForce — разрешить reset при коммитах/грязном worktree; nil=false.
	ResetForce *bool `json:"reset_force,omitempty"`
	// IfRunning — skip (default) | queue.
	IfRunning string `json:"if_running,omitempty" enum:"skip|queue"`

	// --- recipe action ---
	// Recipe — имя сценария: recipes/<recipe>.json в каталоге проекта
	// (Action.Workdir или путь сессии). Промпт собирается из протокола
	// рецепта; if_running/busy берутся из рецепта.
	Recipe string `json:"recipe,omitempty"`
}

// PeakWindow describes one peak-load window of a backend.
// Times are "HH:MM" in UTC; evaluation is done in Moscow time (UTC+3, no DST).
type PeakWindow struct {
	Days  []string `json:"days"`  // "mon".."sun"; empty = every day
	Start string   `json:"start"` // "HH:MM" UTC
	End   string   `json:"end"`   // "HH:MM" UTC, must be after start (no overnight windows)
}

// InterpreterConfig configures the LLM hook-interpretation feature.
// All parameters come from the research in-results; defaults are
// applied in interp.EffectiveConfig (internal/interp). The "think": false
// flag is NOT configurable — for qwen3-family models without it the model
// loops in thinking (Phase 2).
type InterpreterConfig struct {
	Enabled       bool            `json:"enabled"`            // off by default — behavior unchanged
	Model         string          `json:"model,omitempty"`    // default "qwen3.5:0.8b"
	BaseURL       string          `json:"base_url,omitempty"` // ollama /api/chat endpoint; default http://127.0.0.1:11434/api/chat
	SystemPrompt  string          `json:"system_prompt,omitempty"`
	Temperature   float64         `json:"temperature,omitempty"`    // default 0.7; <0.5 risks thinking-loop
	NumPredict    int             `json:"num_predict,omitempty"`    // default 64
	NumCtx        int             `json:"num_ctx,omitempty"`        // default 4096
	KeepAlive     string          `json:"keep_alive,omitempty"`     // default "10m"
	MaxWaitMs     int             `json:"max_wait_ms,omitempty"`    // default 1000 — drop-policy
	TruncateInput int             `json:"truncate_input,omitempty"` // default 200
	Triggers      map[string]bool `json:"triggers,omitempty"`       // default: только "pretooluse" интерпретируется; "assistant_text" (💡) — напрямую без 💭; "stop" — никогда
}
