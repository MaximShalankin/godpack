package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// version — semver релиза. var, а не const: release.yml
// подставляет версию тега через -ldflags "-X main.version=0.1.0".
var version = "0.1.0"

// buildHash подставляется при сборке: -ldflags "-X main.buildHash=$(git rev-parse --short HEAD)".
var buildHash = "dev"

// versionString — единый формат для CLI и тестов.
func versionString() string {
	return fmt.Sprintf("godpack version %s (build %s)", version, buildHash)
}

// Конфиг-типы (Config, SessionInfo, UIConfig, FeedConfig, Automation*,
// PeakWindow, InterpreterConfig) переехали в internal/config (
// Р3.1а); в пакете main остались type-алиасы — см. config.go.

// Telegram API-типы (TelegramMessage, CallbackQuery, TelegramResponse и
// др.) переехали в internal/telegram; в main остались
// type-алиасы — см. telegram_shim.go.

// HookOption / HookQuestion / HookToolInput / HookData переехали в
// internal/hooks (волна hooks); в main остались
// type-алиасы — см. hooks_shim.go.

// logDebug writes to a debug file since stderr from hooks may not be visible
func logDebug(format string, args ...interface{}) {
	//: изолированный прогон (GODPACK_HOME/TGTMUX_HOME задан)
	// пишет дебаг-лог в свой корень, а не в общий /tmp — иначе хуки
	// scratch-контура засоряют живой лог. Путь резолвит internal/paths.
	path := paths.DebugLog()
	if inContainerFn() {
		//: debug-лог контейнерного хука должен быть виден
		// с хоста — пишем в per-session run-dir (gp-home смонтирован).
		if err := paths.EnsureRunDir(""); err == nil {
			path = paths.RunFile("hook-debug.log")
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

func init() {
	initPaths()
	initTTSPaths()
}

func main() {
	// Handle flags
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-h", "--help", "help":
			printHelp()
			return
		case "-v", "--version", "version":
			fmt.Println(versionString())
			return
		}
	}

	if len(os.Args) < 2 {
		// No args: start/attach tmux session with topic
		if err := startSession(false); err != nil {
			os.Exit(1)
		}
		return
	}

	// Check for -c flag (continue) as first arg
	if os.Args[1] == "-c" {
		if err := startSession(true); err != nil {
			os.Exit(1)
		}
		return
	}

	// Р2.4: диспетчеризация по таблице подкоманд (cmd_table.go).
	if cmd, ok := subcommands[os.Args[1]]; ok {
		cmd.fn(os.Args[2:])
		return
	}

	// Не команда — отправить текст в сессию текущего каталога
	if err := send(strings.Join(os.Args[1:], " ")); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
