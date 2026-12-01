package main

import "testing"

// isolateHome подменяет HOME, GODPACK_HOME и legacy TGTMUX_HOME на
// tmp-каталог: пути данных смотрят
// GODPACK_HOME первым, затем TGTMUX_HOME, и редирект одного HOME тест не
// изолирует. Возвращает tmp home.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	// D-1: шина pins привязана к путям HOME на init() процесса —
	// после смены env пересоздаём, иначе audit/journal уходят в реальный
	// GODPACK_HOME.
	resetPinsBusForTest()
	return home
}
