package main

// pins_msgregistry.go — host-реестр message_id, отправленных через
// pins-мост container-сессий (; аудиты alpha r3 / beta r3,
// 2026-11-24). Мост форсит chat/thread вызова, но out.notify.edit
// принимал произвольный message_id → контейнер правил любые сообщения
// бота в общей супергруппе (id сквозные), включая дайджесты прогонов и
// human-гейты с кнопками ✅/❌. Теперь send-пины через мост пишут id в
// host-only журнал, а edit разрешён только для id своей сессии.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// notifyMsgRegistryPath — шов пути журнала (тесты подменяют). Лежит в
// ~/.godpack-logs — host-only: контейнеры монтируют только свой
// gp-home, до общего лог-каталога listener'а не достают.
var notifyMsgRegistryPath = func() string {
	return paths.LogsJoin("notify-messages.jsonl")
}

// Потолок журнала: при загрузке сверх max записей файл уплотняется до
// keep последних. Vars (не const) — тесты уплотнение гоняют на маленьких
// числах.
var (
	notifyMsgRegistryMax  = 100000
	notifyMsgRegistryKeep = 50000
)

// notifyMsgRecord — одна строка журнала: кем из container-сессий
// отправлено сообщение бота.
type notifyMsgRecord struct {
	MessageID int64  `json:"message_id"`
	Session   string `json:"session"`
	ChatID    int64  `json:"chat_id,omitempty"`
	ThreadID  int64  `json:"thread_id,omitempty"`
	TS        int64  `json:"ts"`
}

var notifyMsgRegistry = struct {
	sync.Mutex
	loaded bool
	byID   map[int64]notifyMsgRecord
}{byID: make(map[int64]notifyMsgRecord)}

// notifyMsgRegistryLoadLocked — ленивая загрузка журнала (один раз за
// жизнь listener'а). Битые строки пропускаем; уплотнение — по месту.
func notifyMsgRegistryLoadLocked() {
	if notifyMsgRegistry.loaded {
		return
	}
	notifyMsgRegistry.loaded = true
	path := notifyMsgRegistryPath()
	f, err := os.Open(path)
	if err != nil {
		return // журнала ещё нет — реестр пуст
	}
	defer f.Close()
	var recs []notifyMsgRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var rec notifyMsgRecord
		if json.Unmarshal(sc.Bytes(), &rec) == nil && rec.MessageID != 0 {
			recs = append(recs, rec)
		}
	}
	if len(recs) > notifyMsgRegistryMax {
		recs = recs[len(recs)-notifyMsgRegistryKeep:]
		notifyMsgRegistryRewriteLocked(path, recs)
	}
	for _, rec := range recs {
		notifyMsgRegistry.byID[rec.MessageID] = rec
	}
}

// notifyMsgRegistryRewriteLocked — уплотнение: перезапись журнала
// хвостом записей (атомарно через tmp+rename).
func notifyMsgRegistryRewriteLocked(path string, recs []notifyMsgRecord) {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	for _, rec := range recs {
		if line, err := json.Marshal(rec); err == nil {
			f.Write(append(line, '\n'))
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return
	}
	os.Rename(tmp, path)
}

// recordNotifyMessage — фиксация владения: message_id отправлен ботом
// по вызову container-сессии session. Идемпотентно по id (последняя
// запись выигрывает — id сквозные и не повторяются).
func recordNotifyMessage(session string, chatID, threadID, messageID int64) {
	if messageID == 0 || session == "" {
		return
	}
	rec := notifyMsgRecord{
		MessageID: messageID, Session: session,
		ChatID: chatID, ThreadID: threadID, TS: time.Now().Unix(),
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	notifyMsgRegistry.Lock()
	defer notifyMsgRegistry.Unlock()
	notifyMsgRegistryLoadLocked()
	notifyMsgRegistry.byID[messageID] = rec
	path := notifyMsgRegistryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		logDebug("msgregistry: append: %v", err)
		return
	}
	defer f.Close()
	f.Write(append(line, '\n'))
}

// notifyMessageOwnedBy — message_id записан в реестре за session.
// Неизвестный id (отправлен до фикса или вовсе не через мост) → false:
// для container-вызывающего неизвестное сообщение недоступно.
func notifyMessageOwnedBy(session string, messageID int64) bool {
	if messageID == 0 {
		return false
	}
	notifyMsgRegistry.Lock()
	defer notifyMsgRegistry.Unlock()
	notifyMsgRegistryLoadLocked()
	rec, ok := notifyMsgRegistry.byID[messageID]
	return ok && rec.Session == session
}

// resetNotifyMsgRegistry — сброс глобального состояния (тесты).
func resetNotifyMsgRegistry() {
	notifyMsgRegistry.Lock()
	defer notifyMsgRegistry.Unlock()
	notifyMsgRegistry.loaded = false
	notifyMsgRegistry.byID = make(map[int64]notifyMsgRecord)
}
