package main

// Шим-слой над internal/tmuxx: работа с tmux-сессиями
// и разбор /context живут в пакете, здесь — function-vars, чтобы
// колл-сайты main не менялись в этой волне.

import (
	"fmt"
	"os"

	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

var (
	waitForClaude          = tmuxx.WaitForClaude
	tmuxSessionExists      = tmuxx.SessionExists
	sendToTmux             = tmuxx.SendText
	sendKeysToTmux         = tmuxx.SendKeys
	killTmuxSession        = tmuxx.KillSession
	killTmuxSessionAndWait = tmuxx.KillSessionAndWait
	findContextInBuf       = tmuxx.FindContextInBuf
	formatContextSummary   = tmuxx.FormatContextSummary
	readTranscriptTailFrom = tmuxx.ReadTranscriptTailFrom
)

// createTmuxSession — обёртка: путь godpack остаётся в main (binaries.go),
// пакет tmuxx его не знает.
func createTmuxSession(name, shortName, workDir string, continueSession bool) error {
	workDir = expandPath(workDir)
	if _, err := os.Stat(workDir); err != nil {
		return fmt.Errorf("workdir %q: %w", workDir, err)
	}
	return tmuxx.CreateSession(godpackPath, name, shortName, workDir, continueSession)
}
