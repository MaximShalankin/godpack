package main

// telegram_delivery_test.go — аудит доставки пишется в event log той
// сессии, которой принадлежит топик (диагностика «сообщение не пришло»).

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestTelegramDeliveredWritesEventLog(t *testing.T) {
	isolateHome(t)
	prev := configStore.Snapshot()
	t.Cleanup(func() { configStore.Replace(prev) })
	configStore.Replace(&Config{
		GroupID:  -1003814933639,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 777, Path: t.TempDir()}},
	})

	telegramDelivered(-1003814933639, 777, 613758, 2077)

	lg, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := lg.ReadTail("proj", 10)
	if err != nil {
		t.Fatal(err)
	}
	var got *eventlog.Event
	for i := range res.Events {
		if res.Events[i].Type == eventlog.TypeTelegramSent {
			got = &res.Events[i]
		}
	}
	if got == nil {
		t.Fatalf("нет события %s: %+v", eventlog.TypeTelegramSent, res.Events)
	}
	if got.Source != eventlog.SourceSystem || got.Role != eventlog.RoleSystem {
		t.Fatalf("source/role = %q/%q, want system/system", got.Source, got.Role)
	}
	// Append нормализует Meta через JSON: числа приходят как float64.
	num := func(v any) int64 {
		switch n := v.(type) {
		case int64:
			return n
		case int:
			return int64(n)
		case float64:
			return int64(n)
		}
		return -1
	}
	for key, want := range map[string]int64{
		"chat_id":    -1003814933639,
		"thread_id":  777,
		"message_id": 613758,
		"chars":      2077,
	} {
		if v := num(got.Meta[key]); v != want {
			t.Fatalf("meta[%s] = %v, want %d", key, got.Meta[key], want)
		}
	}
}

// Топик без сессии: событие не пишется (некуда), но вызов не падает.
func TestTelegramDeliveredUnknownTopicDoesNotWrite(t *testing.T) {
	isolateHome(t)
	prev := configStore.Snapshot()
	t.Cleanup(func() { configStore.Replace(prev) })
	configStore.Replace(&Config{
		GroupID:  -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 777}},
	})

	telegramDelivered(-100, 999, 613759, 10)

	lg, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := lg.ReadTail("proj", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range res.Events {
		if ev.Type == eventlog.TypeTelegramSent {
			t.Fatalf("событие записано в чужую сессию: %+v", ev)
		}
	}
}
