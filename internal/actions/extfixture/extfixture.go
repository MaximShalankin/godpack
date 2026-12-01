// Package extfixture — фикстура приёмочного теста расширяемости
// : новая команда — это отдельный пакет со своим
// init(), который зовёт actions.Register, плюс одна строка вайринга
// (пустой импорт) в cmd.
//
// Пакет подключается ТОЛЬКО из теста (extensibility_test.go), поэтому в
// производственный бинарь /echo не попадает; механизм вайринга — тот же,
// что у настоящих пакетов-фич (см. auth_actions.go).
package extfixture

import "github.com/MaximShalankin/godpack/internal/actions"

func init() {
	actions.Register("echo", "Extensibility test command: /echo <text>", echo)
}

// echo возвращает аргументы как есть — команда без зависимостей от
// сессий/tmux, чтобы тест проверял только реестр.
func echo(ctx *actions.Context, args string) error {
	ctx.Infof("%s", args)
	return nil
}
