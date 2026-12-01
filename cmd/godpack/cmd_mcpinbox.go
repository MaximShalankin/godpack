package main

// cmd_mcpinbox.go — `godpack mcp-inbox`: MCP-сервер
// inbox-фасада на stdio. Запускается MCP-хостом (Claude Code из
// .mcp.json проекта): cwd = корень проекта. stdout — только JSON-RPC;
// все логи — stderr.

import (
	"fmt"
	"os"

	"github.com/MaximShalankin/godpack/internal/inbox"
	"github.com/MaximShalankin/godpack/internal/mcpinbox"
)

func cmdMCPInbox(_ []string) {
	cfg, _ := loadConfig() // реестр проектов; без конфига — send недоступен, read/list живут
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp-inbox: cwd: %v\n", err)
		os.Exit(1)
	}
	own := ""
	if cfg != nil {
		own, _ = inbox.CanonicalProjectForPath(cfg, cwd)
	}
	srv := mcpinbox.New(cfg, cwd, own)
	if err := srv.Serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "mcp-inbox: %v\n", err)
		os.Exit(1)
	}
}
