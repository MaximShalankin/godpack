// Package harness — граница «ядро ↔ агент-CLI» (
// ). Ядро оперирует интерфейсами; вся специфика конкретного
// агента (бинарник, пути транскриптов, хук-контракты, settings-инъекция)
// живёт внутри реализаций (claudecode; opencode —).
//
// Контракт (набросок 072 §3, зафиксирован здесь):
//
//	Harness: Name / Detect / Health / TranscriptDir — сам agent-CLI.
//	Session: Start / Send / Stop / Interrupt / TranscriptSource /
//
// ContextInfo — одна живая сессия агента.
//
// События сессий ядро получает через event log и
// Subscribe-контракт (Р4.3) — отдельный интерфейс событий не нужен:
// хук-контракт claudecode пишет в тот же журнал, что и остальные
// источники.
package harness

import "time"

// Harness — реализация агент-CLI (claude-code, opencode, …).
type Harness interface {
	// Name — короткое имя ("claudecode"), для конфигов и логов.
	Name() string
	// Detect — путь к бинарнику агента ("" = не найден).
	Detect() string
	// Health — работоспособность (бинарь на месте и запускаемость).
	Health() error
	// TranscriptDir — каталог транскриптов проекта (агент-специфичный
	// layout, у claude — ~/.claude/projects/<encoded>).
	TranscriptDir(projectPath string) string
}

// Session — одна живая сессия агента (у claudecode — tmux-pane с claude).
type Session interface {
	// Start поднимает сессию (идемпотентно: существующая — ок).
	Start() error
	// Send доставляет текст как ввод пользователя.
	Send(text string) error
	// Stop завершает сессию мягко.
	Stop() error
	// Interrupt прерывает текущий ход (Esc).
	Interrupt() error
	// TranscriptSource — путь к файлу транскрипта (для метрик/backfill);
	// "" — неизвестен.
	TranscriptSource() string
	// ContextInfo — снимок заполнения контекста для /context (строки
	// вида "123k/200k (62%)"), nil — нет данных.
	ContextInfo() []string
}

// SessionInfo — сведения о живой сессии для Health/фиды.
type SessionInfo struct {
	Alive     bool
	StartedAt time.Time
}
