package webui

// Локальный web UI: HTTP-сервер внутри listener'а.
//
// Только 127.0.0.1. Owner-токен (0600) НЕ встраивается в HTML: UI
// берёт его из `#token=`/localStorage; на всех /api/* — заголовок
// X-Godpack-Token; Origin/Host проверяются всегда. Без CORS и внешнего
// доступа — Telegram остаётся единственным внешним каналом. Пакет вынесен
// из main (волна webui); склейка — через швы seams.go.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessionview"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

const defaultUIPort = 8787

//go:embed webui/index.html webui/app.js webui/style.css webui/theme.js webui/markdown.js webui/icons
var webuiAssets embed.FS

const (
	mutationLimit  = 120
	mutationWindow = 10 * time.Second
)

type webUIServer struct {
	port      int
	token     string
	startedAt time.Time
	// uiEnabled — отдавать ли статику web UI. API пинов и /api/health
	// работают и при ui.enabled=false (headless Linux).
	uiEnabled bool

	mu sync.Mutex

	stateMu     sync.Mutex
	lastMissing string

	// views — кэш preview/activity (общий билдер с пином снапшота,
	//).
	views *sessionview.Cache

	limMu    sync.Mutex
	limStart time.Time
	limCount int

	jobs *webJobStore
}

func UIPort(cfg *tconfig.Config) int {
	if cfg != nil && cfg.UI.Port > 0 && cfg.UI.Port < 65536 {
		return cfg.UI.Port
	}
	if paths.Isolated() {
		//: клиенты изолированного контура (CLI, hook-процессы)
		// узнают порт из discovery-файла, который listener записал при
		// bind; 0 = listener неизвестен (не стучимся в чужой 8787).
		return readDiscoveredPort()
	}
	return defaultUIPort
}

// bindPort — порт, который слушает сервер: изолированный контур без явного
// ui.port получает эфемерный (0) — параллельные изолированные listener'ы
// не дерутся за 8787; фактический порт пишется в
// discovery-файл после успешного Listen.
func bindPort(cfg *tconfig.Config) int {
	if cfg != nil && cfg.UI.Port > 0 && cfg.UI.Port < 65536 {
		return cfg.UI.Port
	}
	if paths.Isolated() {
		return 0
	}
	return defaultUIPort
}

// portDiscoveryFile — $GODPACK_HOME/.godpack/ui-port (рядом с api-token).
func portDiscoveryFile() string {
	return filepath.Join(paths.Home(), ".godpack", "ui-port")
}

func writeDiscoveredPort(port int) error {
	dir := filepath.Dir(portDiscoveryFile())
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(portDiscoveryFile(), []byte(strconv.Itoa(port)+"\n"), 0600)
}

func readDiscoveredPort() int {
	data, err := os.ReadFile(portDiscoveryFile())
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || port <= 0 || port >= 65536 {
		return 0
	}
	return port
}

func newWebUIServer(cfg *tconfig.Config) (*webUIServer, error) {
	// Токен переживает рестарт: открытые вкладки не ловят 401 после
	// деплоя. Новый генерируется только если файла нет/он битый.
	token := readAPIToken()
	if token == "" {
		var err error
		token, err = randomToken()
		if err != nil {
			return nil, err
		}
		// Громко: смена токена роняет все открытые вкладки и внешних
		// клиентов (воркеры аддонов) — это событие, а не рутина.
		fmt.Println("[webui] api token: сгенерирован новый (прежнего не было/битый)")
	}
	s := &webUIServer{
		port:      bindPort(cfg),
		token:     token,
		startedAt: time.Now(),
		uiEnabled: cfg != nil && cfg.UI.Enabled,
		// Не держим указатель listener'а: команды Telegram мутируют его без
		// блокировки. Первый запрос загрузит независимую копию с диска.
		views: sessionview.NewCache(),
		jobs:  newPersistentWebJobStore(webJobsDir()),
	}
	// API-ручки аддонов проверяют токен через этот шов;
	// статика аддонов остаётся без токена (см. addons.SetAuthorizer).
	addons.SetAuthorizer(s.authorize)
	if err := writeAPIToken(token); err != nil {
		fmt.Printf("[webui] api token: %v\n", err)
	}
	return s, nil
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Start запускает сервер в фоне, если включён UI или API пинов
// (: пины живут всегда, ui.enabled управляет только
// статикой). Ошибка не роняет listener.
func Start(cfg *tconfig.Config) {
	if cfg == nil || (!cfg.UI.Enabled && !cfg.PinsEnabled()) {
		return
	}
	s, err := newWebUIServer(cfg)
	if err != nil {
		fmt.Printf("[webui] init: %v\n", err)
		return
	}
	//: дисковые аддоны и их advisory-пины регистрируются до
	// первого запроса — внешний воркер стартует вместе с listener'ом и
	// может сделать emit раньше, чем UI откроют.
	ScanExternalAddons()
	go cleanupAudioJobs(7 * 24 * time.Hour)
	go s.serve()
}

func (s *webUIServer) serve() {
	defer func() { recover() }()
	addr := fmt.Sprintf("127.0.0.1:%d", s.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Printf("[webui] listen %s: %v (listener продолжает без UI)\n", addr, err)
		return
	}
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		//: при эфемерном bind (0) фиксируем фактический порт и
		// публикуем его для клиентов контура (ui.port в конфиге важнее).
		s.port = tcpAddr.Port
	}
	if err := writeDiscoveredPort(s.port); err != nil {
		fmt.Printf("[webui] ui-port discovery: %v\n", err)
	}
	srv := &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	fmt.Printf("[webui] listening on http://%s/\n", ln.Addr().String())
	if err := srv.Serve(ln); err != nil {
		fmt.Printf("[webui] stopped: %v\n", err)
	}
}

func (s *webUIServer) routes() http.Handler {
	mux := http.NewServeMux()
	r := webuiRouter{mux}
	// Р4.1: ядро — только каркас UI и health; API и ассеты регистрируют
	// свои ручки сами (webui_api.go / webui_files.go).
	if s.uiEnabled {
		r.Route("/", s.handleIndex)
		r.Route("/app.js", s.handleAsset("webui/app.js", "application/javascript; charset=utf-8"))
		r.Route("/style.css", s.handleAsset("webui/style.css", "text/css; charset=utf-8"))
		r.Route("/icons/", s.handleIcon)
	}
	r.Route("/api/health", s.handleHealth)
	s.registerAPIRoutes(r)
	if s.uiEnabled {
		s.registerAssetRoutes(r)
	}
	s.registerPinsRoutes(r)
	s.registerPermissionsRoutes(r)
	s.registerAccessRoutes(r)
	return securityHeaders(mux)
}

// webuiRouter — webui.Route-шов (Р4.1): тонкая обёртка над mux, через
// которую фичи регистрируют свои HTTP-ручки.
type webuiRouter struct{ mux *http.ServeMux }

func (r webuiRouter) Route(pattern string, h http.HandlerFunc) {
	r.mux.HandleFunc(pattern, h)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// uiAssetVersion — версия статики ядра для cache-busting.
// Продакшен: BuildHash бинаря (меняется каждый деплой). Dev-сборки без
// -ldflags: дайджест встроенного контента — любая пересборка даёт новый
// URL/ETag.
//
// Зачем: до bac79a9e (12.11) статика отдавалась с Cache-Control:
// public, max-age=86400 и без валидаторов. Профиль браузера, закешировав-
// ший app.js в ту эпоху, продолжает выполнять СТАРЫЙ JS после деплоя:
// основная вкладка «залипает» на протухшем UI, инкогнито (чистый кэш)
// свежее, закрытие/открытие не помогает — воспроизведение и детали в
// tickets/.md. Один no-cache от этого не лечит (движки трактуют
// его по-разному, а записи той эпохи валидаторов не имеют). Свежий
// (no-store) HTML со ссылками ?v=<версия> делает залипание невозможным
// для любого движка: URL ассета меняется вместе с бинарём.
var assetDigestOnce sync.Once
var assetDigestValue string

func assetContentDigest() string {
	assetDigestOnce.Do(func() {
		h := sha256.New()
		_ = fs.WalkDir(webuiAssets, "webui", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			data, rerr := webuiAssets.ReadFile(p)
			if rerr != nil {
				return nil
			}
			sum := sha256.Sum256(data)
			fmt.Fprintf(h, "%s:%d:%x\n", p, len(data), sum)
			return nil
		})
		assetDigestValue = hex.EncodeToString(h.Sum(nil))[:12]
	})
	return assetDigestValue
}

func uiAssetVersion() string {
	if BuildHash != "" && BuildHash != "dev" {
		return BuildHash
	}
	return assetContentDigest()
}

// etagMatch — сравнение If-None-Match с ETag (список через запятую,
// опциональный слабый префикс W/, «*»).
func etagMatch(header, etag string) bool {
	if header == "" {
		return false
	}
	if strings.TrimSpace(header) == "*" {
		return true
	}
	for _, cand := range strings.Split(header, ",") {
		cand = strings.TrimSpace(cand)
		cand = strings.TrimPrefix(cand, "W/")
		if cand == etag {
			return true
		}
	}
	return false
}

func (s *webUIServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := fs.ReadFile(webuiAssets, "webui/index.html")
	if err != nil {
		http.Error(w, "ui asset missing", http.StatusInternalServerError)
		return
	}
	//: owner-токен НЕ встраивается в HTML — неаутентифицированный
	// GET / не должен выдавать секрет (иначе любой локальный читатель,
	// включая observer, эскалирует до owner). Токен попадает в UI через
	// #token= (godpack ui) → localStorage → форма логина (app.js).
	//: сборка и версия статики внедряются в каждый ответ —
	// HTML всегда no-store, поэтому ?v=<версия> bust'ит кэш ассетов
	// между деплоями, а JS знает собственную сборку (OWN_BUILD в app.js).
	html := strings.ReplaceAll(string(data), "__GODPACK_TOKEN__", "")
	html = strings.ReplaceAll(html, "__GODPACK_BUILD__", BuildHash)
	html = strings.ReplaceAll(html, "__GODPACK_ASSET_V__", uiAssetVersion())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(html))
}

func (s *webUIServer) handleAsset(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		data, err := fs.ReadFile(webuiAssets, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		body := data
		//: JS знает собственную сборку — watchdog в app.js
		// сравнивает её с /api/health.build и перезагружает вкладку,
		// которая выполняет кэшированный JS старше сервера.
		if strings.Contains(contentType, "javascript") {
			body = []byte(strings.ReplaceAll(string(body), "__GODPACK_BUILD__", BuildHash))
		}
		//: ETag делает no-cache-ревалидацию дешёвой (304) и
		// даёт движкам, трактующим no-cache мягко, валидатор для проверки.
		etag := `"` + uiAssetVersion() + "-" + path.Base(name) + `"`
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "no-cache")
		if etagMatch(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(body)
	}
}

// handleIcon отдаёт пиксельные иконки backend/harness из
// встроенного каталога webui/icons/. Только PNG; пути санитизируются.
func (s *webUIServer) handleIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/icons/")
	if rel == "" || strings.Contains(rel, "..") ||
		(!strings.HasSuffix(rel, ".png") && !strings.HasSuffix(rel, ".webp")) {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(webuiAssets, "webui/icons/"+rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	contentType := "image/png"
	if strings.HasSuffix(rel, ".webp") {
		contentType = "image/webp"
	}
	//: иконки — часть бинаря, max-age=3600 оставлял спрайты
	// старого деплоя в кэше на час. no-cache + ETag: спрайт меняется
	// только со сборкой, повторные запросы — дешёвый 304.
	etag := `"` + uiAssetVersion() + "-icons-" + rel + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(data)
}

func (s *webUIServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	now := time.Now()
	feed := statusfeed.ReadSnapshot(statusFeedPath(), now)
	eventDir := ""
	if l, err := eventlog.Default(); err == nil {
		eventDir = l.Dir
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"version":    Version,
		"build":      BuildHash,
		"now":        now,
		"started_at": s.startedAt,
		"uptime_s":   int(now.Sub(s.startedAt).Seconds()),
		"feed": map[string]any{
			"status": feed.Status.String(),
			"age_s":  int(feed.Age.Seconds()),
			"reason": feed.Reason,
		},
		"eventlog": eventLogStats(eventDir),
		"jobs":     s.jobs.stats(),
	})
}

// requestToken reads the new auth header, falling back to the pre-rename
// header for compatibility with an already open web UI.
func requestToken(r *http.Request) string {
	if t := r.Header.Get("X-Godpack-Token"); t != "" {
		return t
	}
	return r.Header.Get("X-Tgtmux-Token")
}

// authorize проверяет токен, Host и (для браузерных запросов) Origin.
// Content-Type проверяется в конкретных POST-обработчиках.
// : observer-токен проходит только с GET/HEAD (хендлеры HEAD
// не обслуживают — 405, как у owner); мутации — 403 + аудит отказа
// в event log (throttle: 1 событие на токен+путь в минуту, иначе спам
// POST'ами раздувает _system.jsonl — находка приёмки i022).
func (s *webUIServer) authorize(w http.ResponseWriter, r *http.Request) bool {
	if !allowedHost(r.Host) {
		writeAPIError(w, http.StatusForbidden, "forbidden_host", "host is not local")
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !allowedOrigin(origin, s.port) {
		writeAPIError(w, http.StatusForbidden, "forbidden_origin", "origin is not allowed")
		return false
	}
	got := requestToken(r)
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1 {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.allowMutation() {
			writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "too many mutations; retry in a few seconds")
			return false
		}
		return true
	}
	if tokenID, ok := s.resolveObserver(r); ok {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return true
		}
		s.auditObserverDeny(r, tokenID)
		writeAPIError(w, http.StatusForbidden, "read_only", "observer token: read-only access")
		return false
	}
	writeAPIError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
	return false
}

// allowMutation — простой token bucket для POST/DELETE: защищает от
// случайных циклов и багованного клиента, не мешая обычной работе.
func (s *webUIServer) allowMutation() bool {
	s.limMu.Lock()
	defer s.limMu.Unlock()
	now := time.Now()
	if s.limStart.IsZero() || now.Sub(s.limStart) >= mutationWindow {
		s.limStart = now
		s.limCount = 0
	}
	if s.limCount >= mutationLimit {
		return false
	}
	s.limCount++
	return true
}

func allowedHost(host string) bool {
	if host == "" {
		return true // httptest; real requests always carry Host
	}
	h := host
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		h = parsed
	}
	h = strings.Trim(h, "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func allowedOrigin(origin string, port int) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	if u.Port() != fmt.Sprintf("%d", port) {
		return false
	}
	h := u.Hostname()
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (s *webUIServer) methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}

func readJSONBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeAPIError(w, http.StatusUnsupportedMediaType, "bad_content_type", "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error())
		return false
	}
	return true
}

// config возвращает конфиг с кэшем 2 минуты (loadConfig печатает в лог).
// fresh=true — для мутаций, чтобы видеть актуальные сессии/бэкенды.
func (s *webUIServer) config(fresh bool) (*tconfig.Config, error) {
	// Р3.1б: собственный 2-мин кэш webUI упразднён — единый store.
	// fresh honoured тривиально: currentConfig сам делает stat/refresh;
	// деградация «последний валидный» — семантика store (сломанный файл
	// не затирает последний хороший снапшот).
	if c := currentConfig(); c != nil {
		return c, nil
	}
	return nil, fmt.Errorf("config unavailable")
}

func findSessionBySID(cfg *tconfig.Config, sid string) (string, *tconfig.SessionInfo) {
	if cfg == nil || sid == "" {
		return "", nil
	}
	for name, info := range cfg.Sessions {
		if eventlog.SID(name) == sid {
			return name, info
		}
	}
	return "", nil
}

// eventLogStats — счётчики для /api/health: файлы и байты журнала событий.
func eventLogStats(dir string) map[string]any {
	out := map[string]any{"dir": dir, "files": 0, "bytes": int64(0)}
	if dir == "" {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	files := 0
	var total int64
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".jsonl") && !strings.HasSuffix(name, ".jsonl.1") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files++
		total += info.Size()
	}
	out["files"] = files
	out["bytes"] = total
	return out
}
