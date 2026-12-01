package main

// deleting_marker.go — маркер «сессия удаляется».
//
// instance delete — CLI-процесс, а deliver-автостарт живёт в listener'е:
// между остановкой контейнера и удалением сессии из конфига listener со
// stale-конфигом мог автостартовать сессию заново (inbox/automation →
// deliverUserText → startContainerPane → EnsureRunning → docker run) и
// пересоздать только что удалённый контейнер. In-memory флаг не подходит
// (два процесса), поэтому маркер — файл в run-каталоге сессии. Ставится
// ПЕРВЫМ в delete, снимается при (пере)создании сессии с тем же именем.

import (
	"fmt"
	"os"
	"strings"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// deletingMarkerPath — путь маркера удаления сессии. ВАЖНО: глобальный
// RunDir, а не RunFileFor — per-session резолвер (containerRunDirForSession)
// зависит от наличия сессии в конфиге, а маркер обязан переживать
// config-delete: иначе для container-сессии путь «переезжает» ровно в
// момент удаления из конфига и deliver-гвард маркер не видит.
func deletingMarkerPath(session string) string {
	return paths.RunFile("godpack-deleting-" + session)
}

// markSessionDeleting ставит маркер «сессия удаляется». Сбой — не фатален
// для delete (config-delete первым всё равно сужает окно), поэтому ошибку
// возвращаем, а решение — у вызывающего.
func markSessionDeleting(session string) error {
	if err := os.MkdirAll(paths.RunDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(deletingMarkerPath(session), []byte("1\n"), 0o600)
}

// clearSessionDeleting снимает маркер (пересоздание сессии с тем же
// именем). Отсутствие — не ошибка.
func clearSessionDeleting(session string) {
	_ = os.Remove(deletingMarkerPath(session))
}

// isSessionDeleting — маркер стоит: автостарт сессии запрещён.
func isSessionDeleting(session string) bool {
	_, err := os.Stat(deletingMarkerPath(session))
	return err == nil
}

// containerStartGuard — отказ старта контейнера для удаляемой/удалённой
// сессии. Три независимых сигнала, потому что у каждого есть
// окно рассинхронизации: маркер (ставится первым), отсутствие в конфиге
// (config-delete идёт до stop), tombstone в instance-registry. Живую
// сессию не задевает: сессия в конфиге + registry active — старт разрешён
// (restart при временной рассинхронизации — норма).
func containerStartGuard(cfg *Config, name string) error {
	if isSessionDeleting(name) {
		return fmt.Errorf("container: сессия %q удаляется (instance delete в процессе)", name)
	}
	if cfg == nil || cfg.Sessions[name] == nil {
		return fmt.Errorf("container: сессия %q отсутствует в конфиге", name)
	}
	if base := instances.BaseSession(name); base != "" {
		id := strings.TrimPrefix(name, base+"--")
		reg, found, err := instances.NewService(paths.Home()).Get(base, id)
		if err == nil && found &&
			(reg.Status == instances.StatusDeleted || reg.Status == instances.StatusMerged) {
			return fmt.Errorf("container: instance %s уже %s — пересоздание запрещено", name, reg.Status)
		}
	}
	return nil
}
