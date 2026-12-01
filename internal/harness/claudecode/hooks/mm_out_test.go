package hooks

// mm_out_test.go P2a: MM-ветка ask-карточек (шов
// SendAskCardMM), дозапись mm-MessageRef в стор вопроса (составной ref),
// гейты NotifySessionMM и резолв имени канала через httptest-сервер.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/answers"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

func mmHookCfg(enabled bool) *tconfig.Config {
	return &tconfig.Config{
		Enabled: true, GroupID: -100,
		Transports: tconfig.TransportsConfig{Mattermost: tconfig.MattermostConfig{
			URL: "http://localhost:8065", Token: "x", Team: "team1", Enabled: enabled,
			DefaultChannel: "general",
		}},
		Sessions: map[string]*tconfig.SessionInfo{
			"sess": {TopicID: 7, MMChannel: "own"},
		},
	}
}

// Карточка уходит и в TG, и в MM; mm-ref дозаписывается в MessageRef.
func TestSendAskCardMMBranch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	var mmText string
	origSend := SendAskCardMM
	SendAskCardMM = func(cfg *tconfig.Config, session, text string) string {
		mmText = text
		return "mm:ch1:post1"
	}
	origQ := SendQuestionWithRetry
	SendQuestionWithRetry = func(cfg *tconfig.Config, chatID, threadID int64, msg string, buttons [][]telegram.InlineKeyboardButton, maxRetries int, sessionName string, questionIndex int) (int64, error) {
		return 55, nil
	}
	t.Cleanup(func() { SendAskCardMM, SendQuestionWithRetry = origSend, origQ })

	p := answers.AskPayload{Index: 0, Total: 1, Header: "h", Question: "q?",
		Labels: []string{"a", "b"}}
	id := sendAskCard(mmHookCfg(true), "sess", "/tmp/sess", 7, p)
	if id == "" {
		t.Fatal("вопрос не создан")
	}
	if !strings.Contains(mmText, "1. a") || !strings.Contains(mmText, "Ответь reply") {
		t.Fatalf("MM-карточка без списка/подсказки: %q", mmText)
	}
	store := answersStore()
	q, err := store.Get(id)
	if err != nil || q.MessageRef != "mm:ch1:post1" {
		t.Fatalf("mm-ref не записан: %+v %v", q, err)
	}
	// TG-компонента дозаписывается, не затирая mm.
	appendAskMessageRef(id, fmt.Sprintf("tg:%d:%d", -100, 55))
	q, _ = store.Get(id)
	if !strings.HasPrefix(q.MessageRef, "mm:ch1:post1,") || !strings.Contains(q.MessageRef, "tg:-100:55") {
		t.Fatalf("составной ref = %q", q.MessageRef)
	}
	// Идемпотентность повтора.
	appendAskMessageRef(id, "mm:ch1:post1")
	q, _ = store.Get(id)
	if got := len(strings.Split(q.MessageRef, ",")); got != 2 {
		t.Fatalf("дубликат компоненты: %q", q.MessageRef)
	}
}

// Выключенный MM / нет канала — SendAskCardMM-шов вызывается, но дефолт
// не ходит в сеть: mmOutChannel гасит по enabled/каналу.
func TestNotifySessionMMGates(t *testing.T) {
	orig := mmOutHTTP
	mmOutHTTP = &http.Client{Transport: fakeMMTransport{t: t}} // любой запрос → t.Error
	t.Cleanup(func() { mmOutHTTP = orig })

	NotifySessionMM(mmHookCfg(false), "sess", "текст") // выключен
	cfg := mmHookCfg(true)
	cfg.Sessions["sess"].MMChannel = ""
	cfg.Transports.Mattermost.DefaultChannel = "" // канала нет
	NotifySessionMM(cfg, "sess", "текст")
}

// fakeMMTransport — любой запрос проваливает тест (гейт не должен
// пускать запросы).
type fakeMMTransport struct{ t *testing.T }

func (f fakeMMTransport) RoundTrip(*http.Request) (*http.Response, error) {
	f.t.Error("network-запрос при выключенном гейте")
	return nil, fmt.Errorf("blocked")
}

// Резолв имени канала: httptest-сервер отдаёт team и channel по имени.
func TestMMOutChannelResolve(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/teams/name/team1"):
			json.NewEncoder(w).Encode(map[string]string{"id": "T1"})
		case strings.HasSuffix(r.URL.Path, "/teams/T1/channels/name/own"):
			json.NewEncoder(w).Encode(map[string]string{"id": "C1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := mmHookCfg(true)
	cfg.Transports.Mattermost.URL = srv.URL
	id, ok := mmOutChannel(cfg, "sess")
	if !ok || id != "C1" {
		t.Fatalf("channel = %q %v", id, ok)
	}

	// Незнакомый канал — false, без паники (§6).
	cfg.Sessions["sess"].MMChannel = "nope"
	if id, ok := mmOutChannel(cfg, "sess"); ok {
		t.Fatalf("незнакомый канал резолвился: %q", id)
	}

	// Сессия без MMChannel → default_channel.
	cfg.Sessions["sess"].MMChannel = ""
	cfg.Transports.Mattermost.DefaultChannel = "own"
	if id, ok := mmOutChannel(cfg, "sess"); !ok || id != "C1" {
		t.Fatalf("default_channel: %q %v", id, ok)
	}

	// Сессию не нашли / выключен транспорт — false.
	if _, ok := mmOutChannel(cfg, "ghost"); ok {
		t.Fatal("ghost-сессия резолвилась")
	}
	cfg.Transports.Mattermost.Enabled = false
	if _, ok := mmOutChannel(cfg, "sess"); ok {
		t.Fatal("выключенный транспорт резолвился")
	}
}
