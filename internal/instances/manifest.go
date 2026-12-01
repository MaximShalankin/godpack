package instances

// manifest.go — имя instance-манифеста и чтение с legacy-fallback
//. Новые экземпляры пишут .godpack-instance.json;
// существующие до переименования читаются из .tgtmux-instance.json.

import (
	"os"
	"path/filepath"
)

const (
	ManifestName       = ".godpack-instance.json"
	LegacyManifestName = ".tgtmux-instance.json"
)

// HasManifest reports whether dir is the root of an instance worktree
// (either current or legacy manifest name).
func HasManifest(dir string) bool {
	for _, name := range []string{ManifestName, LegacyManifestName} {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

// ReadManifest читает манифест из dir, предпочитая новое имя.
func ReadManifest(dir string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err == nil {
		return data, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, LegacyManifestName))
}
