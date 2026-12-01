package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Р3.1б: refresh по mtime (ручные правки) и по флагу (web/actions)
// на tmp HOME; реальный ~/.godpack.json не участвует.
func TestRefreshConfigStoreMtimeAndFlag(t *testing.T) {
	home := isolateHome(t)
	liveConfigReload.Store(false) // флаг мог остаться от предыдущих тестов
	path := filepath.Join(home, ".godpack.json")
	// D3: на FS с грубым mtime (overlayfs/virtiofs в контейнере) две
	// записи подряд могут попасть в один тик — mtime-refresh не
	// сработает. Штампуем возрастающие mtime явно.
	var tick int64
	writeCfg := func(token string) {
		if err := os.WriteFile(path, []byte(`{"bot_token":"`+token+`","chat_id":1}`), 0600); err != nil {
			t.Fatal(err)
		}
		tick++
		mt := time.Unix(1700000000+tick*10, 0)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	writeCfg("one")
	if err := initConfigStore(); err != nil {
		t.Fatalf("initConfigStore: %v", err)
	}
	if s := configStore.Snapshot(); s == nil || s.BotToken != "one" {
		t.Fatalf("init snapshot: %+v", s)
	}

	// Без изменений refresh ничего не возвращает (и не делает disk-read).
	if c := refreshConfigStore(); c != nil {
		t.Error("refresh without changes must return nil")
	}

	// Ручная правка файла подхватывается по mtime, без флага.
	writeCfg("two")
	if c := refreshConfigStore(); c == nil || c.BotToken != "two" {
		t.Errorf("mtime refresh missed: %+v", c)
	}
	if s := configStore.Snapshot(); s.BotToken != "two" {
		t.Error("store not replaced after mtime refresh")
	}

	// Флаг перезагружает даже без изменения файла (например, save в тот же
	// mtime-тик или запрос из web-действия).
	requestLiveConfigReload()
	if c := refreshConfigStore(); c == nil || c.BotToken != "two" {
		t.Errorf("flag refresh missed: %+v", c)
	}

	// Сломанный конфиг не рушит store: refresh вернёт nil, старый снапшот жив.
	if err := os.WriteFile(path, []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	requestLiveConfigReload()
	if c := refreshConfigStore(); c != nil {
		t.Error("refresh on broken config must return nil")
	}
	if s := configStore.Snapshot(); s == nil || s.BotToken != "two" {
		t.Error("store must keep last good snapshot on broken reload")
	}
}
