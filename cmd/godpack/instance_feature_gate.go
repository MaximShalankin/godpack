package main

// instance_feature_gate.go — runtime-gate фичи instances (
// v2 P4). P1–P3 доставляют агенту знание о включённых фичах;
// этот гейт закрывает исполнение: при `instances: off` заявка на
// экземпляр отклоняется в единой точке instances.Service.Request
// (покрывает CLI new/request, automation action/recipe, пины
// out.instance.request, spawn-маркер хука). Воркер повторяет проверку
// на claim — файл заявки мог быть подложен на диск в обход Request.

import (
	"fmt"

	"github.com/MaximShalankin/godpack/internal/features"
	"github.com/MaximShalankin/godpack/internal/instances"
)

func init() {
	instances.RequestGate = gateInstanceRequest
}

func gateInstanceRequest(req instances.Request) error {
	return checkInstanceFeatureEnabled(currentConfig(), featureProjectPath(req))
}

// featureProjectPath — файловый корень проекта для фиче-гейта. Project —
// имя для control plane; features.Resolve ждёт путь к каталогу с
// godpack.features.json: без пути проектный тумблер не
// читался вовсе. Фолбэк по ParentPath — заявки, где путь не передан.
func featureProjectPath(req instances.Request) string {
	for _, p := range []string{req.ProjectPath, req.ParentPath, req.Project} {
		if p != "" {
			return p
		}
	}
	return ""
}

// checkInstanceFeatureEnabled — разрешена ли фича instances для проекта.
// Приоритет: <project>/godpack.features.json > ~/.godpack.json
// features.defaults > Default (on). Fail-open к дефолту при битом
// конфиге — как в SessionStart-доставке (v2).
func checkInstanceFeatureEnabled(cfg *Config, projectPath string) error {
	var defaults map[string]bool
	if cfg != nil {
		defaults = cfg.Features.Defaults
	}
	st := features.Resolve(projectPath, defaults)
	if !st.Enabled["instances"] {
		return fmt.Errorf("instances: фича отключена для проекта %s "+
			"(godpack.features.json / features.defaults)", projectPath)
	}
	return nil
}
