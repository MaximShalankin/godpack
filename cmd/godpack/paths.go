package main

// Шим над internal/paths: корень данных — $GODPACK_HOME
// (тесты, нестандартные установки) или домашний каталог пользователя.

import "github.com/MaximShalankin/godpack/internal/paths"

func dataHome() string                   { return paths.Home() }
func dataFile(n string) string           { return paths.File(n) }
func dataLogsJoin(elem ...string) string { return paths.LogsJoin(elem...) }
