// Package addons — скелет аддонов godpack.
//
// Аддон = опциональная фича поверх ядра: манифест + регистрация из init()
// пакета-аддона (та же конвенция расширяемости, что у actions, Р4.1) +
// переключатель `addons.<id>.enabled` в конфиге. Ядро не зависит от
// аддонов: отключённый аддон — 404 на его HTTP-ручках и скрытый UI,
// ничего больше не ломается.
//
// Встроенные аддоны: tickets, waves, instances.
package addons

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/semver"
)

// Panel — объявление UI-панели аддона (порция 4.1).
// Панель = ES-модуль в ассетах аддона, загружаемый web UI в слот-зону;
// конвенция модуля: `export function mount(el, api)` → опциональный
// cleanup-функция (вызывается при выключении аддона).
type Panel struct {
	Slot  string `json:"slot"`  // overview | inspector | page
	Title string `json:"title"` // заголовок карточки панели
	Entry string `json:"entry"` // путь модуля в ассетах аддона (напр. "panel.js")
}

// panelSlots — допустимые зоны web UI. «page» — отдельная вкладка;
// «hero»/«brand» — raw-слоты: панель монтируется прямо в контейнер,
// без card-chrome.
var panelSlots = map[string]bool{
	"overview": true, "inspector": true, "page": true,
	"hero": true, "brand": true,
}

// PinsDecl — объявление пинов в манифесте аддона.
// Uses — пины, на которые аддон подписан (in.*) или которые вызывает
// (out.*); Provides — пины, которые аддон поставляет: out.* (вызовы,
// провайдер) и, для дисковых аддонов с внешним воркером, in.* —
// advisory-пины состояния. Формат id проверяется,
// наличие в каталоге — при вайринге.
type PinsDecl struct {
	Uses     []string `json:"uses,omitempty"`
	Provides []string `json:"provides,omitempty"`
}

// WorkerDecl — объявление внешнего воркер-процесса.
// Воркер — отдельный бинарник вне listener'а (LaunchAgent
// com.godpack.addon.<id>), общается с ядром по HTTP/SSE пинов с UI-токеном.
// Binary — путь к бинарнику: абсолютный, с ~ или относительно каталога
// аддона; `godpack addons services install` может переопределить его
// флагом --bin.
type WorkerDecl struct {
	Binary string            `json:"binary"`
	Args   []string          `json:"args,omitempty"`
	Env    map[string]string `json:"env,omitempty"`
}

// Manifest — карточка аддона (для /api/addons и страницы «Аддоны»).
type Manifest struct {
	ID          string `json:"id"` // kebab-case, ключ конфига
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	// MinCoreVersion — минимальная версия ядра, с которой аддон
	// совместим. Пустая строка = проверки нет. При
	// install сравнивается с версией бинаря (semver: major.minor.patch +
	// опц. prerelease); несовместимо → отказ с понятным сообщением.
	MinCoreVersion string `json:"min_core_version,omitempty"`
	// HasUI — у аддона есть видимая часть в web UI (панель/ассеты).
	HasUI bool `json:"has_ui"`
	// Panels — объявленные панели (порция 4.1).
	Panels []Panel `json:"panels,omitempty"`
	// Pins — контракт аддона с шиной (v2): что слушает/вызывает и что
	// поставляет. Гранты при включении — advisory.
	Pins PinsDecl `json:"pins,omitempty"`
	// Capabilities — объявленные возможности (например "panels", "http").
	Capabilities []string `json:"capabilities,omitempty"`
	// Settings — JSON-схема настроек аддона (формы UI);
	// значения хранятся в конфиге аддона.
	Settings *pins.Schema `json:"settings,omitempty"`
	// Worker — внешний воркер-процесс: объявляется
	// аддонами с capabilities:["worker"]; используется CLI
	// `godpack addons services install|remove`.
	Worker *WorkerDecl `json:"worker,omitempty"`
}

// HasCapability — объявлена ли у аддона возможность name.
func (m Manifest) HasCapability(name string) bool {
	for _, c := range m.Capabilities {
		if c == name {
			return true
		}
	}
	return false
}

var (
	mu         sync.RWMutex
	reg        = map[string]Manifest{}
	external   = map[string]Manifest{} // дисковые аддоны (.godpack-addons), 5.1
	handlers   = map[string]http.Handler{}
	authorizer func(http.ResponseWriter, *http.Request) bool
)

// SetAuthorizer — подключить проверку токена webui.
// Вызывается webui при создании сервера. Статика аддонов отдаётся без
// токена (<script type=module> не ставит заголовки), но API-ручки
// аддонов (данные/мутации) обязаны звать Authorized.
func SetAuthorizer(f func(http.ResponseWriter, *http.Request) bool) {
	mu.Lock()
	defer mu.Unlock()
	authorizer = f
}

// Authorized — гейт для API-ручек аддонов: false = ответ уже записан
// (401 от webui; 503, если авторизатор не подключён — ошибка вайринга).
func Authorized(w http.ResponseWriter, r *http.Request) bool {
	mu.RLock()
	f := authorizer
	mu.RUnlock()
	if f == nil {
		http.Error(w, "authorizer not wired", http.StatusServiceUnavailable)
		return false
	}
	return f(w, r)
}

// externalID — допустимый id дискового аддона (= имя каталога).
var externalID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// capabilityRe — формат объявленной возможности аддона.
var capabilityRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// validateManifest — общая валидация манифеста. Register паникует на её
// ошибке (встроенный аддон — ошибка вайринга), дисковые аддоны получают
// error (битый аддон пользователя не должен ронять listener).
func validateManifest(m Manifest) error {
	if m.ID == "" {
		return fmt.Errorf("empty id")
	}
	for _, p := range m.Panels {
		if !panelSlots[p.Slot] {
			return fmt.Errorf("unknown panel slot %q", p.Slot)
		}
		if p.Entry == "" || strings.HasPrefix(p.Entry, "/") ||
			strings.Contains(p.Entry, "..") {
			return fmt.Errorf("bad panel entry %q", p.Entry)
		}
	}
	// v2: контракт с шиной и объявленные возможности.
	for _, id := range m.Pins.Uses {
		if !pins.ValidID(id) {
			return fmt.Errorf("pins.uses: неверный id %q", id)
		}
	}
	for _, id := range m.Pins.Provides {
		if !pins.ValidID(id) {
			return fmt.Errorf("pins.provides: неверный id %q", id)
		}
		//: provides — out.* (вызовы) и in.* (состояние от
		// внешнего воркера дискового аддона, advisory). Домен пина в любом
		// случае совпадает с id аддона и не может быть ядровым (§2.1).
		if pins.Domain(id) != m.ID {
			return fmt.Errorf("pins.provides: домен %q != id аддона %q", id, m.ID)
		}
		if pins.IsReservedDomain(id) {
			return fmt.Errorf("pins.provides: %q в зарезервированном домене ядра", id)
		}
	}
	if err := uniqueStrings(m.Pins.Uses, "pins.uses"); err != nil {
		return err
	}
	if err := uniqueStrings(m.Pins.Provides, "pins.provides"); err != nil {
		return err
	}
	for _, c := range m.Capabilities {
		if !capabilityRe.MatchString(c) {
			return fmt.Errorf("bad capability %q", c)
		}
	}
	if err := uniqueStrings(m.Capabilities, "capabilities"); err != nil {
		return err
	}
	//: внешний воркер — только с заявленной capability
	// "worker" и непустым путём к бинарнику.
	if m.Worker != nil {
		if strings.TrimSpace(m.Worker.Binary) == "" {
			return fmt.Errorf("worker.binary: пустой путь к бинарнику")
		}
		if !m.HasCapability("worker") {
			return fmt.Errorf("worker: capabilities не объявляют \"worker\"")
		}
	}
	if m.Settings != nil && m.Settings.Type != "" && m.Settings.Type != "object" {
		return fmt.Errorf("settings: ожидалась object-схема, получен type %q", m.Settings.Type)
	}
	//: min_core_version — опциональный семвер.
	if m.MinCoreVersion != "" && !semver.IsValid(m.MinCoreVersion) {
		return fmt.Errorf("min_core_version %q не является семвером", m.MinCoreVersion)
	}
	return nil
}

// uniqueStrings — дубли в объявленных списках ловим как ошибку манифеста.
func uniqueStrings(vals []string, field string) error {
	seen := make(map[string]bool, len(vals))
	for _, v := range vals {
		if seen[v] {
			return fmt.Errorf("%s: дубль %q", field, v)
		}
		seen[v] = true
	}
	return nil
}

// Register регистрирует встроенный аддон. Дубль ID или невалидный
// манифест — паника на старте (ошибка вайринга, как в actions.Register).
func Register(m Manifest) {
	m.ID = strings.ToLower(strings.TrimSpace(m.ID))
	if err := validateManifest(m); err != nil {
		panic(fmt.Sprintf("addons: %s: %v", m.ID, err))
	}
	mu.Lock()
	defer mu.Unlock()
	if _, dup := reg[m.ID]; dup {
		panic(fmt.Sprintf("addons: duplicate addon %q", m.ID))
	}
	reg[m.ID] = m
}

// SyncExternal — reconcile набора дисковых аддонов (порция
// 5.1): manifests — текущее содержимое .godpack-addons; исчезнувшие снимаются,
// обновлённые заменяются. Возвращает отброшенные с причинами
// (id → ошибка) для лога; listener не роняется. Внешний аддон не может
// перекрыть встроенный (такой id отбрасывается).
func SyncExternal(manifests []Manifest) map[string]error {
	mu.Lock()
	defer mu.Unlock()
	rejected := map[string]error{}
	seen := map[string]bool{}
	for _, m := range manifests {
		m.ID = strings.ToLower(strings.TrimSpace(m.ID))
		if !externalID.MatchString(m.ID) {
			rejected[m.ID] = fmt.Errorf("bad id (want %s)", externalID)
			continue
		}
		if err := validateManifest(m); err != nil {
			rejected[m.ID] = err
			continue
		}
		if _, builtin := reg[m.ID]; builtin {
			rejected[m.ID] = fmt.Errorf("id занят встроенным аддоном")
			continue
		}
		external[m.ID] = m
		seen[m.ID] = true
	}
	for id := range external {
		if !seen[id] {
			delete(external, id)
		}
	}
	return rejected
}

// RegisterHandler — HTTP-обработчик статики аддона (панели, ассеты);
// отдаётся webui по /addons/<id>/* с гейтом Enabled (выключен → 404).
// Вызывается из init() пакета-аддона; дубль — паника. Обработчик получает
// путь относительно корня аддона ("/panel.js").
func RegisterHandler(id string, h http.Handler) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" || h == nil {
		panic("addons: RegisterHandler: empty id or nil handler")
	}
	mu.Lock()
	defer mu.Unlock()
	if _, dup := handlers[id]; dup {
		panic(fmt.Sprintf("addons: duplicate handler %q", id))
	}
	handlers[id] = h
}

// Handler — обработчик статики аддона, если зарегистрирован.
func Handler(id string) (http.Handler, bool) {
	mu.RLock()
	defer mu.RUnlock()
	h, ok := handlers[strings.ToLower(strings.TrimSpace(id))]
	return h, ok
}

// List — все зарегистрированные аддоны (встроенные + дисковые), по ID.
func List() []Manifest {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Manifest, 0, len(reg)+len(external))
	for _, m := range reg {
		out = append(out, m)
	}
	for _, m := range external {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Externals — снимок дисковых аддонов по ID (: вход для
// синхронизации advisory-пинов с шиной).
func Externals() []Manifest {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Manifest, 0, len(external))
	for _, m := range external {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// IsExternal — аддон загружен из ~/.godpack-addons (не встроен в бинарь).
// Встроенные — доверенный код; у дисковых гранты пинов advisory (§6).
func IsExternal(id string) bool {
	mu.RLock()
	defer mu.RUnlock()
	_, ok := external[strings.ToLower(strings.TrimSpace(id))]
	return ok
}

// Known — аддон с таким ID зарегистрирован (встроенный или дисковый).
func Known(id string) bool {
	mu.RLock()
	defer mu.RUnlock()
	id = strings.ToLower(strings.TrimSpace(id))
	if _, ok := reg[id]; ok {
		return true
	}
	_, ok := external[id]
	return ok
}

// Enabled — включён ли аддон. Ключа нет → def (дефолт аддона).
// Обратная совместимость: у конфигов до Р4.5 ключа addons нет — все
// аддоны в их дефолте (у встроенных — включены).
func Enabled(cfg *tconfig.Config, id string, def bool) bool {
	if cfg == nil || cfg.Addons == nil {
		return def
	}
	a, ok := cfg.Addons[strings.ToLower(strings.TrimSpace(id))]
	if !ok || a.Enabled == nil {
		return def
	}
	return *a.Enabled
}

// SetEnabled — выставить переключатель (мутация конфига; сохранение —
// забота вызывающего). Незарегистрированный ID — ошибка.
func SetEnabled(cfg *tconfig.Config, id string, enabled bool) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if !Known(id) {
		return fmt.Errorf("addons: unknown addon %q", id)
	}
	if cfg.Addons == nil {
		cfg.Addons = map[string]tconfig.AddonConfig{}
	}
	// Сохраняем значения настроек: переключатель не должен их стирать.
	a := cfg.Addons[id]
	a.Enabled = &enabled
	cfg.Addons[id] = a
	return nil
}

// Get — манифест аддона по ID (встроенный или дисковый).
func Get(id string) (Manifest, bool) {
	mu.RLock()
	defer mu.RUnlock()
	id = strings.ToLower(strings.TrimSpace(id))
	if m, ok := reg[id]; ok {
		return m, true
	}
	m, ok := external[id]
	return m, ok
}

// SettingsSchema — схема настроек аддона (nil — аддон без настроек).
func SettingsSchema(id string) *pins.Schema {
	m, ok := Get(id)
	if !ok {
		return nil
	}
	return m.Settings
}
