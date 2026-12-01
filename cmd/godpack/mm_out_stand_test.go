package main

// mm_out_stand_test.go — live-journeys исходящего MM
// против стенда (:8065). Пропуск как у mattermost_test.go:
// TGTMUX_SIM_INTEGRATION=1 + доступный стенд + .token.
//
// Покрытие контракта: карточка в MM-канале сессии (TextBody + подсказка
// reply), reply-ответ (номер) доставляется агенту через resolver,
// cross-channel close (ответ из web правит MM-пост «✓ Отвечено (web)»),
// default_channel, канал не задан → только TG.

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/answers"
	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// mmStandDiskConfig — конфиг на диске изолированного HOME: эффекты
// ответа (answerSession, cross-channel close) идут через
// currentConfig(), а не через in-memory cfg fixture.
func mmStandDiskConfig(t *testing.T, cfg *Config) {
	t.Helper()
	raw := fmt.Sprintf(`{"chat_id":1,"enabled":false,
		"transports":{"mattermost":{"url":%q,"token":%q,"team":%q,"enabled":true,"default_channel":%q}},
		"sessions":{"mmsess":{"topic_id":1,"path":"/tmp/mmsess","mm_channel":%q},"plain":{"topic_id":1,"path":"/tmp/plain"}}}`,
		cfg.Transports.Mattermost.URL, cfg.Transports.Mattermost.Token,
		cfg.Transports.Mattermost.Team, mmStandChannel, mmStandChannel)
	if err := os.WriteFile(getConfigPath(), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
}

// mmFeedReply — пост-ответ владельца в треде rootID (полный путь адаптера).
func mmFeedReply(state *mmState, cfg *Config, channelID, fromUserID, rootID, text string) {
	mmHandlePost(cfg, state, mmChannel{ID: channelID, Name: mmStandChannel, Type: "O"}, mmPost{
		ID:        fmt.Sprintf("test-reply-%d", time.Now().UnixNano()),
		CreateAt:  time.Now().UnixMilli(),
		UserID:    fromUserID,
		ChannelID: channelID,
		RootID:    rootID,
		Message:   text,
	})
}

// mmPostTextByID — текст поста по id (проверка правки cross-close).
func mmPostTextByID(t *testing.T, state *mmState, postID string) string {
	t.Helper()
	var p mmPost
	if err := state.client.do("GET", "/api/v4/posts/"+postID, nil, &p); err != nil {
		t.Fatalf("get post: %v", err)
	}
	return p.Message
}

func TestMMOutAskCardReplyJourney(t *testing.T) {
	state, cfg, chID := mmStandFixture(t)
	mmResetThrottle(t)

	// Сессия с MMChannel = канал стенда; TG-гейт выключен (нет токена).
	cfg.Sessions = map[string]*config.SessionInfo{
		"mmsess": {TopicID: 1, MMChannel: mmStandChannel},
	}
	cfg.Enabled = false
	mmStandDiskConfig(t, cfg)

	// Ответ(reply) НЕ должен уходить доставкой в сессию — перехватываем шов.
	var delivered string
	orig := mmDeliverUserText
	mmDeliverUserText = func(c *Config, sess, text string, src eventlog.Source, notify func(string)) (DeliveryResult, error) {
		delivered = text
		return DeliveryResult{}, nil
	}
	t.Cleanup(func() { mmDeliverUserText = orig })

	store := answers.NewStore(answersStoreDirGlobal())
	p := answers.AskPayload{Index: 0, Total: 1, Header: "P2a", Question: "что делаем?",
		Labels: []string{"работать", "отдыхать"}}
	q, err := store.CreateAsk("mmsess", "/tmp/mmsess", p)
	if err != nil {
		t.Fatal(err)
	}
	ref := mmPostAskCard(cfg, "mmsess", answers.CardFromAsk(p).TextBody())
	if ref == "" {
		t.Fatal("MM-карточка не отправлена")
	}
	if _, err := store.SetMessageRef(q.ID, ref); err != nil {
		t.Fatal(err)
	}
	// Карточка содержит нумерованный список и reply-подсказку (§3).
	_, postID := parseMMRefHalf(t, ref)
	if body := mmPostTextByID(t, state, postID); !strings.Contains(body, "1. работать") ||
		!strings.Contains(body, "Ответь reply") {
		t.Fatalf("карточка без списка/подсказки: %q", body)
	}

	// Reply владельца номером «2» → вариант 1, Transport=mattermost.
	ownerID := mmAPI(t, state.client.token, "GET", "/api/v4/users/username/owner-mm")["id"].(string)
	since := time.Now().UnixMilli()
	mmFeedReply(state, cfg, chID, ownerID, postID, "2")

	got, err := store.Get(q.ID)
	if err != nil || got.Status != answers.StatusAnswered {
		t.Fatalf("reply не ответил на вопрос: %+v %v", got, err)
	}
	if got.Choice != "1" || got.AnsweredBy != "mattermost" {
		t.Fatalf("choice/transport = %q/%q", got.Choice, got.AnsweredBy)
	}
	if delivered != "" {
		t.Fatalf("reply ушёл доставкой в сессию: %q", delivered)
	}
	// Бот отчитался в канале.
	posts := mmBotPostsInChannel(t, state.client, state.me.ID, chID, since)
	if len(posts) == 0 || !strings.Contains(posts[0].Message, "✓ Отвечено") {
		t.Fatalf("нет отчёта об ответе: %+v", posts)
	}
}

// Cross-channel close: ответ из web гасит MM-карточку правкой поста.
func TestMMOutCrossChannelClose(t *testing.T) {
	state, cfg, _ := mmStandFixture(t)
	mmResetThrottle(t)
	cfg.Sessions = map[string]*config.SessionInfo{
		"mmsess": {TopicID: 1, MMChannel: mmStandChannel},
	}
	cfg.Enabled = false
	mmStandDiskConfig(t, cfg)

	store := answers.NewStore(answersStoreDirGlobal())
	p := answers.AskPayload{Index: 0, Total: 1, Question: "закрыть из web?", Labels: []string{"да", "нет"}}
	q, err := store.CreateAsk("mmsess", "/tmp/mmsess", p)
	if err != nil {
		t.Fatal(err)
	}
	ref := mmPostAskCard(cfg, "mmsess", answers.CardFromAsk(p).TextBody())
	if ref == "" {
		t.Fatal("карточка не отправлена")
	}
	_, postID := parseMMRefHalf(t, ref)
	if _, err := store.SetMessageRef(q.ID, "tg:-100:77,"+ref); err != nil {
		t.Fatal(err)
	}

	// Ответ «из web» через тот же resolver, что и live-путь.
	res, err := answerResolverFor(store).Resolve(answers.Answer{
		Kind: answers.KindAsk, ObjectID: q.ID, Choice: "0",
		Transport: "web", MessageRef: "web",
	})
	if err != nil || !res.Applied {
		t.Fatalf("resolve: %+v %v", res, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if body := mmPostTextByID(t, state, postID); strings.Contains(body, "✓ Отвечено (web)") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("MM-пост не погашен: %q", mmPostTextByID(t, state, postID))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// default_channel: сессия без MMChannel получает канал по умолчанию;
// канал не задан вовсе → исходящих в MM нет (только TG).
func TestMMOutDefaultChannelAndGate(t *testing.T) {
	_, cfg, _ := mmStandFixture(t)
	mmResetThrottle(t)
	cfg.Sessions = map[string]*config.SessionInfo{
		"plain": {TopicID: 1},
	}
	cfg.Enabled = false
	mmStandDiskConfig(t, cfg)
	cfg.Transports.Mattermost.DefaultChannel = mmStandChannel

	p := answers.AskPayload{Index: 0, Question: "default?", Labels: []string{"a"}}
	if ref := mmPostAskCard(cfg, "plain", answers.CardFromAsk(p).TextBody()); ref == "" {
		t.Fatal("default_channel не сработал")
	}

	cfg.Transports.Mattermost.DefaultChannel = ""
	if ref := mmPostAskCard(cfg, "plain", answers.CardFromAsk(p).TextBody()); ref != "" {
		t.Fatalf("без канала карточка ушла в MM: %q", ref)
	}
	cfg.Transports.Mattermost.Enabled = false
	cfg.Transports.Mattermost.DefaultChannel = mmStandChannel
	if ref := mmPostAskCard(cfg, "plain", answers.CardFromAsk(p).TextBody()); ref != "" {
		t.Fatalf("выключенный MM: карточка ушла: %q", ref)
	}
}

// parseMMRefHalf — channel/post из mm-MessageRef (тестовое удобство).
func parseMMRefHalf(t *testing.T, ref string) (string, string) {
	t.Helper()
	ch, post, ok := parseMMMessageRef(ref)
	if !ok {
		t.Fatalf("битый mm-ref %q", ref)
	}
	return ch, post
}
