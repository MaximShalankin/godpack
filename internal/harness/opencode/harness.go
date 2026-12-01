package opencode

// harness.go — реализация контрактов internal/harness для OpenCode
// (порция 8а). Session = ServerSession: opencode-сервер на
// проект + сессия по REST; события — отдельно (bridge.go, SSE→eventlog
// мост зашивает ядро в 8б).

import (
	"fmt"

	"github.com/MaximShalankin/godpack/internal/harness"
)

// OpenCode — Harness OpenCode (server-режим).
type OpenCode struct{}

var (
	_ harness.Harness = OpenCode{}
	_ harness.Session = (*ServerSession)(nil)
)

func (OpenCode) Name() string { return "opencode" }

func (OpenCode) Detect() string { return FindBinary() }

func (OpenCode) Health() error {
	if FindBinary() == "" {
		return fmt.Errorf("opencode не найден в PATH")
	}
	return nil
}

// TranscriptDir — у opencode нет файлового layout'а транскриптов
// (SQLite + REST); метрики/backfill идут через Client.Messages.
func (OpenCode) TranscriptDir(projectPath string) string { return "" }

// ServerSession — harness.Session поверх opencode-сервера проекта.
type ServerSession struct {
	WorkDir string
	Title   string
	Model   *ModelRef // nil — модель из конфига opencode

	server    *Server
	sessionID string
}

// NewServerSession — сессия opencode для workdir.
func NewServerSession(workDir, title string, model *ModelRef) *ServerSession {
	return &ServerSession{WorkDir: workDir, Title: title, Model: model}
}

// Start — сервер проекта (реестр) + create session. Идемпотентно.
func (s *ServerSession) Start() error {
	srv, err := EnsureServer(s.WorkDir)
	if err != nil {
		return err
	}
	s.server = srv
	if s.sessionID != "" {
		return nil
	}
	oc, err := NewClient(srv.Base).CreateSession(s.Title)
	if err != nil {
		return err
	}
	s.sessionID = oc.ID
	return nil
}

// Send — текст как ввод пользователя (prompt_async).
func (s *ServerSession) Send(text string) error {
	if s.sessionID == "" {
		return fmt.Errorf("opencode: сессия не запущена")
	}
	return NewClient(s.server.Base).PromptAsync(s.sessionID, text, s.Model)
}

// Stop — сервер проекта целиком (сессия в SQLite переживает; история
// доступна после перезапуска через export/messages).
func (s *ServerSession) Stop() error {
	return StopServer(s.WorkDir)
}

// Interrupt — abort текущего хода (Esc-аналог).
func (s *ServerSession) Interrupt() error {
	if s.sessionID == "" {
		return nil
	}
	return NewClient(s.server.Base).Abort(s.sessionID)
}

// TranscriptSource — "" : транскрипт через API (LastAssistantText/Messages),
// не файлом.
func (s *ServerSession) TranscriptSource() string { return "" }

// ContextInfo — снимок токенов последнего ответа (для /context-подобных
// команд ядра), nil — сессия не запущена.
func (s *ServerSession) ContextInfo() []string {
	if s.sessionID == "" || s.server == nil {
		return nil
	}
	msgs, err := NewClient(s.server.Base).Messages(s.sessionID)
	if err != nil || len(msgs) == 0 {
		return nil
	}
	last := msgs[len(msgs)-1]
	if last.Info.Tokens == nil {
		return nil
	}
	t := last.Info.Tokens
	return []string{fmt.Sprintf("tokens: in %d · out %d · cache read %d", t.Input, t.Output, t.Cache.Read)}
}

// SessionID — id сессии opencode (для моста SSE→eventlog).
func (s *ServerSession) SessionID() string { return s.sessionID }

// SetServer — привязка к живому серверу (перед Start; ядро порции 8б
// управляет adopt/спавном через EnsureServerAdopt).
func (s *ServerSession) SetServer(srv *Server) { s.server = srv }

// RestoreID — привязка к существующей сессии (SQLite проекта переживает
// рестарты сервера): без create.
func (s *ServerSession) RestoreID(srv *Server, id string) {
	s.server = srv
	s.sessionID = id
}

// BaseURL — база сервера проекта (для моста/диагностики).
func (s *ServerSession) BaseURL() string {
	if s.server == nil {
		return ""
	}
	return s.server.Base
}
