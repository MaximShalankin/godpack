package main

// cmd_outbox.go — `godpack outbox status` (P2 из
// §4.4): пользовательский статус очереди исходящих Telegram-сообщений.
// Раньше «файл/сообщение лежит, не ушло и почему» было видно только в
// debug-логе (design 2026-10-24, plans).
//
// Очередь (`internal/tgoutbox`): queue/ → отправка с retry →
// failed/ после maxAttempts. Команда только читает, ничего не отправляет.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/MaximShalankin/godpack/internal/tgoutbox"
)

type outboxStatusReport struct {
	Dir           string           `json:"dir"`
	Queued        int              `json:"queued"`
	Failed        int              `json:"failed"`
	Queue         []tgoutbox.Entry `json:"queue,omitempty"`
	FailedEntries []tgoutbox.Entry `json:"failed_entries,omitempty"`
}

// outboxStatus собирает отчёт по каталогу очереди (тестируемая часть).
func outboxStatus(dir string) (outboxStatusReport, error) {
	store := tgoutbox.Store{Dir: dir}
	queue, err := store.List()
	if err != nil {
		return outboxStatusReport{}, err
	}
	failed, err := store.Failed()
	if err != nil {
		return outboxStatusReport{}, err
	}
	return outboxStatusReport{Dir: dir, Queued: len(queue), Failed: len(failed), Queue: queue, FailedEntries: failed}, nil
}

func cmdOutbox(args []string) {
	if len(args) == 0 || args[0] != "status" {
		fmt.Println("Usage: godpack outbox status [--json]")
		fmt.Println("  Показывает очередь исходящих Telegram-сообщений: ожидающие и failed с причиной.")
		return
	}
	jsonOut := false
	for _, a := range args[1:] {
		switch a {
		case "--json":
			jsonOut = true
		default:
			fmt.Fprintf(os.Stderr, "outbox status: unknown argument %q\n", a)
			os.Exit(2)
		}
	}

	rep, err := outboxStatus(tgoutbox.DefaultDir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "outbox status: %v\n", err)
		os.Exit(1)
	}
	if jsonOut {
		data, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(data))
		return
	}

	fmt.Printf("outbox: %s\n", rep.Dir)
	fmt.Printf("queue:  %d ожидает\n", rep.Queued)
	fmt.Printf("failed: %d не доставлено\n", rep.Failed)
	for _, e := range rep.Queue {
		fmt.Printf("  queue  %s attempts=%d chat=%d thread=%d: %s\n",
			e.ID, e.Attempts, e.ChatID, e.ThreadID, previewOutboxText(e.Text))
	}
	for _, e := range rep.FailedEntries {
		fmt.Printf("  failed %s attempts=%d chat=%d thread=%d: %s\n",
			e.ID, e.Attempts, e.ChatID, e.ThreadID, previewOutboxText(e.LastError))
	}
	if rep.Queued == 0 && rep.Failed == 0 {
		fmt.Println("очередь пуста")
	}
}

// previewOutboxText сокращает текст для консольной строки.
func previewOutboxText(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if s == "" {
		return "(пусто)"
	}
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}
