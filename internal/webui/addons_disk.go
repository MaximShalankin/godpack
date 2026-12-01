package webui

// Дисковые аддоны (порция 5.1): <TGTMUX_HOME>/.godpack-addons/<id>/
// с manifest.json + статикой панелей. Сторонний JS-аддон не требует
// правок ядра и пересборки: скан .godpack-addons выполняется на каждый
// /api/addons (подхват без рестарта), отдача /addons/<id>/* идёт с диска
// с sandbox'ом. Битый аддон (невалидный манифест) пропускается с логом —
// listener не роняется. Дефолт внешнего аддона — включён; переключатель
// общий: addons.<id>.enabled.

import (
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/paths"
)

const maxManifestSize = 64 << 10

// diskAddonExts — расширения, которые дисковый аддон может отдавать.
var diskAddonExts = map[string]string{
	".js":   "application/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".svg":  "image/svg+xml",
	".json": "application/json; charset=utf-8",
	".md":   "text/markdown; charset=utf-8",
}

// addonsRoot — новый каталог дисковых аддонов; до `godpack migrate`
// читаем legacy .tgtmux-addons.
func addonsRoot() string {
	root := paths.AddonsD()
	if _, err := os.Stat(root); err == nil {
		return root
	}
	if legacy := paths.LegacyAddonsD(); legacy != "" {
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return root
}

// scanExternalAddons — перечитать .godpack-addons и свести реестр внешних
// аддонов (reconcile в addons.SyncExternal). Дёшево (ReadDir + малые
// JSON), зовётся на /api/addons, toggle и отдачу статики.
func (s *webUIServer) scanExternalAddons() { ScanExternalAddons() }

// ScanExternalAddons — пакетный скан .godpack-addons:
// реестр внешних аддонов + advisory-пины в шине listener'а. Экспортирован
// для CLI (`godpack addons …` — шов scanExternalAddonsHook в cmd_addons.go)
// и старта listener'а (Start): воркер может постучаться раньше любого
// UI-запроса, пины должны быть зарегистрированы к его первому emit.
func ScanExternalAddons() {
	root := addonsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		addons.SyncExternal(nil)
		return
	}
	var list []addons.Manifest
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id := e.Name()
		data, err := os.ReadFile(filepath.Join(root, id, "manifest.json"))
		if err != nil || len(data) > maxManifestSize {
			continue // каталог без манифеста — не аддон; гигант — подозрителен
		}
		var m addons.Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			logDebug(".godpack-addons/%s: bad manifest.json: %v", id, err)
			continue
		}
		// Каталог — источник истины для id (иначе путаница в путях).
		if m.ID != "" && strings.ToLower(strings.TrimSpace(m.ID)) != id {
			logDebug(".godpack-addons/%s: manifest id %q != dir, использую имя каталога", id, m.ID)
		}
		m.ID = id
		list = append(list, m)
	}
	for id, rerr := range addons.SyncExternal(list) {
		logDebug(".godpack-addons/%s: rejected: %v", id, rerr)
	}
	//: advisory-пины дисковых аддонов (pins.provides из
	// манифеста) регистрируются в живой шине; идемпотентно и дёшево.
	if PinsBus != nil {
		if n := addons.SyncExternalPins(PinsBus()); n > 0 {
			logDebug(".godpack-addons: зарегистрировано advisory-пинов: %d", n)
		}
	}
}

// serveDiskAddon — отдача статики дискового аддона: rel — путь
// относительно корня аддона ("/panel.js"). Sandbox: чистый путь,
// whitelist расширений, symlink-контейнмент внутри каталога аддона.
func (s *webUIServer) serveDiskAddon(w http.ResponseWriter, r *http.Request, id, rel string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(rel, "/")
	clean := path.Clean("/" + name)
	if clean == "/" || strings.HasPrefix(clean, "/../") || clean != "/"+name {
		http.NotFound(w, r)
		return
	}
	ct, ok := diskAddonExts[strings.ToLower(path.Ext(clean))]
	if !ok {
		http.NotFound(w, r)
		return
	}
	root := filepath.Join(addonsRoot(), id)
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	realFull, err := filepath.EvalSymlinks(full)
	if err != nil || realFull != realRoot && !strings.HasPrefix(realFull, realRoot+string(os.PathSeparator)) {
		http.NotFound(w, r) // symlink ведёт наружу (или файла нет)
		return
	}
	data, err := os.ReadFile(realFull)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	if strings.HasSuffix(clean, ".js") {
		w.Header().Set("Cache-Control", "no-cache") // модули меняются на диске
	} else {
		w.Header().Set("Cache-Control", "public, max-age=60")
	}
	_, _ = w.Write(data)
}
