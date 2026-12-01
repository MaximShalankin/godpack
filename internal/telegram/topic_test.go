package telegram

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// : createForumTopic должен пережить Telegram 429 с retry_after,
// иначе batch-спавн инстансов сжигает id и оставляет worktree.
func TestCreateForumTopicRetriesRateLimit(t *testing.T) {
	resetTopicSeams(t)

	calls := 0
	var sleeps []time.Duration
	apiFunc = func(_ *tconfig.Config, method string, _ url.Values) (*TelegramResponse, error) {
		calls++
		if method != "CreateForumTopic" {
			t.Fatalf("method = %q, want CreateForumTopic", method)
		}
		if calls == 1 {
			return &TelegramResponse{OK: false, Description: "Too Many Requests: retry after 2"}, nil
		}
		return &TelegramResponse{OK: true, Result: json.RawMessage(`{"message_thread_id":777}`)}, nil
	}
	sleepFunc = func(d time.Duration) { sleeps = append(sleeps, d) }

	cfg := &tconfig.Config{BotToken: "t", GroupID: 1}
	id, err := CreateForumTopic(cfg, "repo--i013")
	if err != nil {
		t.Fatalf("CreateForumTopic: %v", err)
	}
	if id != 777 {
		t.Fatalf("topic id = %d, want 777", id)
	}
	if calls != 2 {
		t.Fatalf("API calls = %d, want 2", calls)
	}
	if len(sleeps) != 1 || sleeps[0] != 2*time.Second {
		t.Fatalf("sleeps = %v, want exactly [2s] retry_after", sleeps)
	}
}

// Бюджет повторов ограничен: бесконечного цикла на постоянном 429 нет.
func TestCreateForumTopicGivesUpAfterRetries(t *testing.T) {
	resetTopicSeams(t)

	calls := 0
	sleepFunc = func(time.Duration) {}
	apiFunc = func(*tconfig.Config, string, url.Values) (*TelegramResponse, error) {
		calls++
		return &TelegramResponse{OK: false, Description: "Too Many Requests: retry after 1"}, nil
	}

	cfg := &tconfig.Config{BotToken: "t", GroupID: 1}
	_, err := CreateForumTopic(cfg, "x")
	if err == nil || !strings.Contains(err.Error(), "rate-limit retries exhausted") {
		t.Fatalf("err = %v, want retries exhausted", err)
	}
	if calls != maxRateLimitRetries+1 {
		t.Fatalf("API calls = %d, want %d", calls, maxRateLimitRetries+1)
	}
}

// Не-429 ошибка не ретраится — сразу возвращается вызывающему.
func TestCreateForumTopicNonRateLimitError(t *testing.T) {
	resetTopicSeams(t)

	calls := 0
	sleepFunc = func(time.Duration) {}
	apiFunc = func(*tconfig.Config, string, url.Values) (*TelegramResponse, error) {
		calls++
		return &TelegramResponse{OK: false, Description: "Bad Request: chat not found"}, nil
	}

	_, err := CreateForumTopic(&tconfig.Config{BotToken: "t", GroupID: 1}, "x")
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("err = %v, want chat not found", err)
	}
	if calls != 1 {
		t.Fatalf("API calls = %d, want 1", calls)
	}
}

// Последовательные createForumTopic разнесены минимум на
// minTopicCreateInterval, чтобы не долбить лимит Telegram.
func TestCreateForumTopicThrottlesConsecutiveCalls(t *testing.T) {
	resetTopicSeams(t)

	var sleeps []time.Duration
	sleepFunc = func(d time.Duration) { sleeps = append(sleeps, d) }
	apiFunc = func(*tconfig.Config, string, url.Values) (*TelegramResponse, error) {
		return &TelegramResponse{OK: true, Result: json.RawMessage(`{"message_thread_id":1}`)}, nil
	}

	cfg := &tconfig.Config{BotToken: "t", GroupID: 1}
	if _, err := CreateForumTopic(cfg, "a"); err != nil {
		t.Fatalf("first topic: %v", err)
	}
	if len(sleeps) != 0 {
		t.Fatalf("first call must not throttle, sleeps=%v", sleeps)
	}
	if _, err := CreateForumTopic(cfg, "b"); err != nil {
		t.Fatalf("second topic: %v", err)
	}
	if len(sleeps) != 1 || sleeps[0] <= 0 || sleeps[0] > minTopicCreateInterval {
		t.Fatalf("second call sleeps = %v, want one pause in (0, %s]", sleeps, minTopicCreateInterval)
	}
}

func resetTopicSeams(t *testing.T) {
	t.Helper()
	oldAPI, oldSleep := apiFunc, sleepFunc
	lastTopicCreate.Store(0)
	t.Cleanup(func() {
		apiFunc, sleepFunc = oldAPI, oldSleep
		lastTopicCreate.Store(0)
	})
}
