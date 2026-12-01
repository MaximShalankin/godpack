package main

// session_answer.go — реализация выхода out.session.answer[harness]
//: запись ответа на AskUserQuestion.
//
// Протокол один для всех каналов (Part 2): ответ кладётся
// файлом в /tmp/godpack-answers-<session>/qN, hook-permission отдаёт его
// в правильном порядке; «skip» — маркер /tmp/godpack-skip-<session>.
// Потребители (Telegram-кнопки, web UI, текстовый ответ в answering-режиме)
// ходят через адаптер answerSession; проверки «вопрос ещё открыт» и
// сообщения канала остаются у них.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// AnswerRequest — вход out.session.answer.
type AnswerRequest struct {
	Session string
	Skip    bool
	// QuestionIndex — индекс вопроса; -1 = взять следующий свободный
	// (текстовый ответ без привязки к кнопке).
	QuestionIndex int
	// OptionIndex — номер варианта; -1 = ответ не вариантом (текст).
	OptionIndex int
	// Text — текст ответа; для варианта может быть меткой (идёт в событие).
	Text string
	// MultiSelect — Text уже собран из выбранных вариантов.
	MultiSelect bool
	Source      eventlog.Source
}

// AnswerResult — что записано.
type AnswerResult struct {
	QuestionIndex int
	Kind          string // option|text|skip
	Path          string
}

// answerSessionImpl — запись ответа. Вызывается провайдером
// out.session.answer; вне listener'а — напрямую через адаптер.
func answerSessionImpl(cfg *Config, req AnswerRequest) (AnswerResult, error) {
	var res AnswerResult
	if cfg == nil {
		return res, fmt.Errorf("no config")
	}
	name := req.Session
	if name == "" {
		return res, fmt.Errorf("empty session")
	}
	source := req.Source
	if source == "" {
		source = eventlog.SourceUI
	}
	res.QuestionIndex = req.QuestionIndex

	if req.Skip {
		if err := paths.EnsureRunDir(name); err != nil {
			return res, err
		}
		if err := os.WriteFile(paths.RunFileFor(name, "godpack-skip-"+name), []byte("1"), 0600); err != nil {
			return res, err
		}
		appendSessionEvent(name, eventlog.Event{
			Source: source,
			Type:   eventlog.TypeAnswer,
			Role:   eventlog.RoleUser,
			Text:   "skip",
			Meta:   map[string]any{"skip": true},
		})
		res.Kind = "skip"
		return res, nil
	}

	answer := ""
	meta := map[string]any{}
	switch {
	case req.MultiSelect:
		answer = req.Text
		if strings.TrimSpace(answer) == "" {
			return res, fmt.Errorf("пустой multiselect-ответ")
		}
		meta["multi_select"] = true
		res.Kind = "text"
	case req.OptionIndex >= 0:
		answer = fmt.Sprintf("%d", req.OptionIndex)
		meta["option_index"] = req.OptionIndex
		res.Kind = "option"
	case strings.TrimSpace(req.Text) != "":
		answer = req.Text
		meta["text"] = true
		res.Kind = "text"
	default:
		return res, fmt.Errorf("пустой ответ")
	}

	answersDir := paths.RunFileFor(name, "godpack-answers-"+name)
	qIdx := req.QuestionIndex
	if qIdx < 0 {
		qIdx = nextAnswerIndex(answersDir)
	}
	meta["question_index"] = qIdx
	res.QuestionIndex = qIdx

	if err := os.MkdirAll(answersDir, 0700); err != nil {
		return res, err
	}
	path := filepath.Join(answersDir, fmt.Sprintf("q%d", qIdx))
	if err := os.WriteFile(path, []byte(answer), 0600); err != nil {
		return res, err
	}
	res.Path = path
	eventText := req.Text
	if strings.TrimSpace(eventText) == "" {
		// Кнопка без метки: в событии остаётся номер варианта.
		eventText = answer
	}
	appendSessionEvent(name, eventlog.Event{
		Source: source,
		Type:   eventlog.TypeAnswer,
		Role:   eventlog.RoleUser,
		Text:   eventText,
		Meta:   meta,
	})
	return res, nil
}

// nextAnswerIndex — первый свободный qN в каталоге ответов.
func nextAnswerIndex(dir string) int {
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("q%d", i))); err != nil {
			return i
		}
	}
}
