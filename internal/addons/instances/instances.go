// Package instances — web-панель control plane экземпляров (
// §11.10). Данные — /api/instances; создание — POST /api/instances
// (outbox, listener-воркер); live-обновление доски — пин
// in.instance.event. Отключается addons.instances.enabled.
package instances

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/MaximShalankin/godpack/internal/addons"
)

const ID = "instances"

//go:embed assets
var assets embed.FS

func init() {
	addons.Register(addons.Manifest{
		ID:           ID,
		Title:        "Экземпляры",
		Description:  "Sub-harness control plane: история i001…, статусы, spawn",
		Version:      "2",
		HasUI:        true,
		Pins:         addons.PinsDecl{Uses: []string{"in.instance.event"}},
		Capabilities: []string{"instances-read"},
		Panels: []addons.Panel{
			{Slot: "page", Title: "Экземпляры", Entry: "panel.js"},
		},
	})
	addons.RegisterHandler(ID, http.HandlerFunc(serveAsset))
}

func serveAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	clean := path.Clean("/" + name)
	if clean != "/panel.js" {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(assets, "assets"+clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}
