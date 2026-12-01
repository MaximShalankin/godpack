package main

// container_stub_test.go — D3 (контейнерная приёмка W4): тесты пинов/
// нотификаций идут по host-путю (HTTP), но в Docker-контейнере детект
// /.dockerenv переключает код на spool. Шов inContainerFn подменяем —
// тесты герметичны к окружению, в котором запущены.

import "testing"

// stubHostContainer возвращает inContainerFn в host-режим на время теста.
func stubHostContainer(t *testing.T) {
	t.Helper()
	old := inContainerFn
	inContainerFn = func() bool { return false }
	t.Cleanup(func() { inContainerFn = old })
}
