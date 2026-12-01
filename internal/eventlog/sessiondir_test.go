package eventlog

// sessiondir_test.go — per-session каталог журнала:
// container-сессия пишет/читается в своём gp-home logs, host-сессия — в
// глобальном; изоляция сохраняется.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionDirResolverCreatesEventDir(t *testing.T) {
	global := t.TempDir()
	cont := filepath.Join(t.TempDir(), "events") // ещё не существует
	l := New(global)
	old := SessionDirResolver
	t.Cleanup(func() { SessionDirResolver = old })
	SessionDirResolver = func(session string) string {
		if session == "cont" {
			return cont
		}
		return ""
	}
	mustAppend(t, l, "cont", Event{Type: TypeUserMessage, Text: "c"})
	if _, err := os.Stat(filepath.Join(cont, SID("cont")+".jsonl")); err != nil {
		t.Fatalf("event dir not created: %v", err)
	}
}

func TestSessionDirResolverRoutesEvents(t *testing.T) {
	dirGlobal := t.TempDir()
	dirCont := t.TempDir()
	l := New(dirGlobal)

	old := SessionDirResolver
	t.Cleanup(func() { SessionDirResolver = old })
	SessionDirResolver = func(session string) string {
		if session == "cont" {
			return dirCont
		}
		return ""
	}

	mustAppend(t, l, "host", Event{Type: TypeUserMessage, Text: "h"})
	mustAppend(t, l, "cont", Event{Type: TypeUserMessage, Text: "c"})

	if _, err := os.Stat(filepath.Join(dirGlobal, SID("host")+".jsonl")); err != nil {
		t.Fatalf("host event not in global dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirCont, SID("cont")+".jsonl")); err != nil {
		t.Fatalf("container event not in per-session dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirGlobal, SID("cont")+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("container event leaked into global dir: %v", err)
	}
	// seq/lock тоже per-session.
	if _, err := os.Stat(filepath.Join(dirCont, SID("cont")+".seq")); err != nil {
		t.Fatalf("container seq not in per-session dir: %v", err)
	}

	res, err := l.ReadTail("cont", 10)
	if err != nil || len(res.Events) != 1 || res.Events[0].Text != "c" {
		t.Fatalf("ReadTail(cont) = %+v, %v", res, err)
	}
	resHost, err := l.ReadTail("host", 10)
	if err != nil || len(resHost.Events) != 1 || resHost.Events[0].Text != "h" {
		t.Fatalf("ReadTail(host) = %+v, %v", resHost, err)
	}
}
