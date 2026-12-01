// Package container — Docker-сессии godpack: контракт
// образа агента и Linux-бинаря godpack, которые listener монтирует в
// контейнер. Жизненный цикл контейнера (spawn/stop/doctor) — P1.3.
package container

import "runtime"

// DefaultImage — тег образа агента по умолчанию.
const DefaultImage = "godpack-agent:latest"

// ClaudeCLIVersion — пин версии @anthropic-ai/claude-code для образа
// (build-arg CLAUDE_CLI_VERSION). Меняется осознанно, вместе с проверкой
// совместимости хуков/транскриптов; см. docs/container-sessions.md.
const ClaudeCLIVersion = "2.1.312"

// GoVersion — пин toolchain Go для образа (build-arg GO_VERSION,
// ). Без Go в образе дети на Go-проектах не могли собирать
// внутри контейнера. Меняется вместе с Dockerfile (проверяется тестом,
// как ClaudeCLIVersion).
const GoVersion = "1.24.10"

// DefaultEgressImage — тег образа egress-прокси (squid) по умолчанию
// .
const DefaultEgressImage = "godpack-egress:latest"

// EgressSquidTag — пин тега базового ubuntu/squid для egress-образа
// (build-arg SQUID_TAG в images/egress/Dockerfile). Теги ubuntu/squid
// бывают только *_beta/*_edge; 24.04 — LTS-база. Фактическое содержимое
// тега (2026-11-23): тот же образ, что ubuntu/squid:latest — squid 6.13
// на Ubuntu 24.04, т.е. ровно то, что прошло P0-пробы.
const EgressSquidTag = "6.6-24.04_beta"

// LinuxBinaryName — имя кросс-собранного бинаря godpack для контейнера:
// godpack-linux-<GOARCH>. Он монтируется в контейнер ro и должен быть
// собран из того же коммита, что listener (build-hash handshake).
func LinuxBinaryName(goarch string) string {
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return "godpack-linux-" + goarch
}
