package main

// Шим над internal/platform: установка и статус
// слушателя как сервиса (launchd/systemd) живут в пакете; здесь только
// точка входа для setup/main с уже вычисленным путём бинарника.

import "github.com/MaximShalankin/godpack/internal/platform"

func installService() error {
	return platform.Install(godpackPath)
}
