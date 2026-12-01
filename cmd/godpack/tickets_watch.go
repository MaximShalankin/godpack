package main

// tickets_watch.go — продюсер in.tickets.change: следит
// за tickets/*.md проектов реестра и эмитит created/modified/deleted при
// смене статуса/заголовка. Дешёвый путь: stat каждого файла; содержимое
// читается только при изменении mtime/size. Базовая линия (первый тик
// после подписки) не эмитится — подписчик не получает «шторм created»;
// без внешних подписчиков сканирование пропускается (§10.2).

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons/tickets"
	"github.com/MaximShalankin/godpack/internal/pins"
)

var ticketsWatchEvery = 10 * time.Second

type ticketFileSig struct {
	mtime  int64
	size   int64
	status string
	title  string
}

type ticketKey struct {
	project string
	file    string
}

type ticketsWatcher struct {
	mu          sync.Mutex
	initialized bool
	files       map[ticketKey]ticketFileSig
}

// startTicketsWatch — воркер listener'а.
func startTicketsWatch() {
	w := &ticketsWatcher{}
	go func() {
		ticker := time.NewTicker(ticketsWatchEvery)
		defer ticker.Stop()
		for range ticker.C {
			w.scan(currentConfig(), time.Now())
		}
	}()
}

func (w *ticketsWatcher) scan(cfg *Config, now time.Time) {
	if cfg == nil || !pinsBusActive {
		return
	}
	if pinsBus.SubscriberCount("in.tickets.change") == 0 {
		w.mu.Lock()
		w.initialized = false
		w.files = nil
		w.mu.Unlock()
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.files == nil {
		w.files = map[ticketKey]ticketFileSig{}
	}
	seen := map[ticketKey]bool{}
	seenPaths := map[string]bool{}
	for name, info := range cfg.Sessions {
		if info == nil || info.Path == "" || seenPaths[info.Path] {
			continue
		}
		seenPaths[info.Path] = true
		dir := filepath.Join(info.Path, "tickets")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			lower := strings.ToLower(e.Name())
			if e.IsDir() || !strings.HasPrefix(lower, "ticket-") || !strings.HasSuffix(lower, ".md") {
				continue
			}
			full := filepath.Join(dir, e.Name())
			st, err := os.Stat(full)
			if err != nil {
				continue
			}
			key := ticketKey{project: name, file: e.Name()}
			seen[key] = true
			sig := ticketFileSig{mtime: st.ModTime().UnixNano(), size: st.Size()}
			prev, ok := w.files[key]
			if ok && prev.mtime == sig.mtime && prev.size == sig.size {
				continue
			}
			body, err := os.ReadFile(full)
			if err != nil {
				continue
			}
			c := tickets.ParseTicket(name, e.Name(), body)
			sig.status, sig.title = c.Status, c.Title
			w.files[key] = sig
			if !w.initialized {
				continue
			}
			if ok && prev.status == c.Status && prev.title == c.Title {
				continue // mtime/size изменились, а карточка та же
			}
			change := "modified"
			if !ok {
				change = "created"
			}
			emitTicketChange(name, e.Name(), c, change)
		}
	}

	if !w.initialized {
		w.initialized = true
		return
	}
	for key, sig := range w.files {
		if seen[key] {
			continue
		}
		emitTicketChange(key.project, key.file, tickets.Card{
			Project: key.project, File: key.file, Status: sig.status, Title: sig.title,
		}, "deleted")
		delete(w.files, key)
	}
}

func emitTicketChange(project, file string, c tickets.Card, change string) {
	emitPin(pins.Event{Pin: "in.tickets.change", Session: project, Source: "tickets-watch",
		Payload: map[string]any{
			"project": project,
			"ticket":  file,
			"status":  c.Status,
			"title":   c.Title,
			"change":  change,
		}})
}
