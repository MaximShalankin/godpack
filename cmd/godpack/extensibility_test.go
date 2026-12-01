package main

// Приёмочный тест расширяемости — регресс-гейт навсегда.
//
// Проверяет конвенцию: новая команда = свой пакет, который сам зовёт
// actions.Register из init(), + одна строка вайринга. Здесь вайринг —
// пустой импорт ниже; сама команда — internal/actions/extfixture (ровно
// два файла на фичу). Фикстура подключена только тестом, поэтому в
// производственный бинарь /echo не попадает.
//
// Если тест сломается после переноса пакетов — конвенция расширяемости
// поехала, и аддоны строить нельзя, пока не починено.

import (
	"strings"
	"testing"

	_ "github.com/MaximShalankin/godpack/internal/actions/extfixture"
)

func TestExtensibilityEchoCommand(t *testing.T) {
	if !actionKnown("echo") {
		t.Fatal("wired package did not register /echo: actions.Register seam is broken")
	}

	io := &fakeActionIO{}
	handled, err := DispatchAction(&ActionContext{Session: "no-such-session", IO: io}, "/echo привет")
	if err != nil {
		t.Fatalf("/echo dispatch: %v", err)
	}
	if !handled {
		t.Fatal("/echo must be handled by the registry, not sent to the session")
	}
	if len(io.info) != 1 || io.info[0] != "привет" {
		t.Fatalf("/echo output = %v, want [привет]", io.info)
	}
}

func TestExtensibilityCommandVisibleInHelp(t *testing.T) {
	io := &fakeActionIO{}
	if err := actionHelp(&ActionContext{IO: io}, ""); err != nil {
		t.Fatalf("/help: %v", err)
	}
	if len(io.info) != 1 || !strings.Contains(io.info[0], "/echo — Extensibility test command") {
		t.Fatalf("/help must be generated from the registry, got %v", io.info)
	}

	found := false
	for _, c := range botCommands() {
		if c.Command == "echo" {
			found = true
		}
	}
	if !found {
		t.Fatal("Telegram menu must be generated from the registry: /echo missing")
	}
}
