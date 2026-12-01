package main

// pins_msgregistry_test.go — реестр владения message_id:
// запись через send-пины моста, персист в host-only журнал, edit —
// только своих.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotifyMsgRegistryRecordAndOwnership(t *testing.T) {
	home := isolateHome(t)
	resetNotifyMsgRegistry()

	recordNotifyMessage("cont", 123, 77, 555)
	if !notifyMessageOwnedBy("cont", 555) {
		t.Fatal("свой id не признан своим")
	}
	if notifyMessageOwnedBy("other", 555) {
		t.Fatal("чужая сессия владеет id")
	}
	if notifyMessageOwnedBy("cont", 777) {
		t.Fatal("неизвестный id признан своим")
	}
	if notifyMessageOwnedBy("cont", 0) {
		t.Fatal("нулевой id признан своим")
	}

	// Персист: сброс in-memory → загрузка из журнала.
	resetNotifyMsgRegistry()
	if !notifyMessageOwnedBy("cont", 555) {
		t.Fatal("после перезагрузки владение потеряно")
	}
	data, err := os.ReadFile(filepath.Join(home, ".godpack-logs", "notify-messages.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"message_id":555`) || !strings.Contains(string(data), `"session":"cont"`) {
		t.Fatalf("журнал=%s", data)
	}
}

func TestNotifyMsgRegistryIgnoresZeroAndEmpty(t *testing.T) {
	isolateHome(t)
	resetNotifyMsgRegistry()

	recordNotifyMessage("", 123, 77, 555)
	recordNotifyMessage("cont", 123, 77, 0)
	if notifyMessageOwnedBy("cont", 555) {
		t.Fatal("запись с пустой сессией не должна попадать в реестр")
	}
	if notifyMessageOwnedBy("cont", 0) {
		t.Fatal("нулевой id не должен записываться")
	}
}

func TestNotifyMsgRegistryCompaction(t *testing.T) {
	home := isolateHome(t)
	resetNotifyMsgRegistry()
	oldMax, oldKeep := notifyMsgRegistryMax, notifyMsgRegistryKeep
	notifyMsgRegistryMax, notifyMsgRegistryKeep = 10, 5
	t.Cleanup(func() { notifyMsgRegistryMax, notifyMsgRegistryKeep = oldMax, oldKeep })

	for i := int64(1); i <= 12; i++ {
		recordNotifyMessage("cont", 123, 77, i)
	}
	// После уплотнения хвост жив, голова вытеснена.
	resetNotifyMsgRegistry()
	if !notifyMessageOwnedBy("cont", 12) || !notifyMessageOwnedBy("cont", 8) {
		t.Fatal("хвост журнала потерян при уплотнении")
	}
	if notifyMessageOwnedBy("cont", 1) {
		t.Fatal("голова журнала должна быть вытеснена")
	}
	data, err := os.ReadFile(filepath.Join(home, ".godpack-logs", "notify-messages.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(strings.TrimSpace(string(data)), "\n") + 1; lines > 6 {
		t.Fatalf("журнал не уплотнён: %d строк", lines)
	}
}
