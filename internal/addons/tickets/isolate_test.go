package tickets

// isolate_test.go — D1 (env-негерметичность, раунд 3): мутации тикетов
// зовут actions.LogAction → eventlog.Default() (paths.Home =
// GODPACK_HOME). Без изоляции тесты писали event-логи alpha/evil в
// реальный GODPACK_HOME окружения. Изоляция на весь пакет — TestMain.

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tickets-test-home")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("GODPACK_HOME", dir); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
