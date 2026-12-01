package main

// mm_out_test.go P2a: mm-MessageRef, составные MessageRef,
// отправка MM-карточки (сшимленные REST-стыки), reply-ответы (номер/
// текст/skip), cross-channel close. Живой стенд — в mm_out_stand_test.go.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/answers"
	"github.com/MaximShalankin/godpack/internal/config"
)

func TestParseMMMessageRef(t *testing.T) {
	ch, post, ok := parseMMMessageRef("mm:abc123:xyz789")
	if !ok || ch != "abc123" || post != "xyz789" {
		t.Fatalf("%q %q %v", ch, post, ok)
	}
	for _, bad := range []string{"tg:1:2", "mm:", "mm:a:", "web", "mm:a:b:c"} {
		if _, _, ok := parseMMMessageRef(bad); ok {
			t.Fatalf("%q распознан как mm-ref", bad)
		}
	}
}

func TestSplitJoinMessageRefs(t *testing.T) {
	joined := joinMessageRefs([]string{"tg:-100:5", "mm:ch:p"})
	parts := splitMessageRefs(joined)
	if len(parts) != 2 || parts[0] != "tg:-100:5" || parts[1] != "mm:ch:p" {
		t.Fatalf("%v", parts)
	}
	if !messageRefHas(joined, "mm:ch:p") || messageRefHas(joined, "mm:ch:q") {
		t.Fatal("messageRefHas")
	}
	if got := splitMessageRefs(" tg:1:2 "); len(got) != 1 || got[0] != "tg:1:2" {
		t.Fatalf("%v", got)
	}
}

// mmSeams — подмена REST-стыков с записью вызовов.
func mmSeams(t *testing.T, channelID, postID string, unknownChannel bool) *[]string {
	t.Helper()
	edited := &[]string{}
	origResolve, origCreate, origEdit := mmOutResolveID, mmOutCreatePost, mmOutEditPost
	mmOutResolveID = func(cfg *Config, name string) (string, error) {
		if unknownChannel {
			return "", fmt.Errorf("канал %q не найден", name)
		}
		return channelID, nil
	}
	mmOutCreatePost = func(cfg *Config, ch, root, text string) (string, error) {
		if !strings.Contains(text, "Ответь reply") {
			t.Errorf("карточка без reply-подсказки: %q", text)
		}
		return postID, nil
	}
	mmOutEditPost = func(cfg *Config, post, text string) error {
		*edited = append(*edited, post+"|"+text)
		return nil
	}
	t.Cleanup(func() {
		mmOutResolveID, mmOutCreatePost, mmOutEditPost = origResolve, origCreate, origEdit
	})
	return edited
}

func mmTestCfg(mmEnabled bool, mmChannel string) *Config {
	return &Config{
		Enabled: true,
		Transports: config.TransportsConfig{Mattermost: config.MattermostConfig{
			URL: "http://localhost:8065", Token: "x", Team: "t", Enabled: mmEnabled,
			DefaultChannel: "general",
		}},
		Sessions: map[string]*config.SessionInfo{
			"sess": {TopicID: 7, MMChannel: mmChannel},
		},
	}
}

// Карточка в MM-канале: гейты (выкл/нет канала/незнакомый канал) и
// счастливый путь с mm-MessageRef.
func TestMMPostAskCard(t *testing.T) {
	edited := mmSeams(t, "ch1", "p1", false)
	card := answers.CardFromAsk(answers.AskPayload{Header: "h", Question: "q?", Labels: []string{"a", "b"}})

	if ref := mmPostAskCard(mmTestCfg(true, "own"), "sess", card.TextBody()); ref != "mm:ch1:p1" {
		t.Fatalf("ref = %q", ref)
	}
	if ref := mmPostAskCard(mmTestCfg(false, "own"), "sess", card.TextBody()); ref != "" {
		t.Fatalf("выключенный MM: ref = %q", ref)
	}
	if ref := mmPostAskCard(mmTestCfg(true, ""), "sess", card.TextBody()); ref != "mm:ch1:p1" {
		t.Fatalf("default_channel не сработал: %q", ref)
	}
	// Незнакомый канал — warning (no-op), не паника (§6).
	unknown := mmSeams(t, "", "", true)
	if ref := mmPostAskCard(mmTestCfg(true, "own"), "sess", card.TextBody()); ref != "" {
		t.Fatalf("незнакомый канал: ref = %q", ref)
	}
	_ = unknown
	if len(*edited) != 0 {
		t.Fatalf("правки не ожидались: %v", *edited)
	}
}

// mmAnswersHome — изолированный HOME со стором вопросов и конфигом.
func mmAnswersHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	// Минимальный конфиг: currentConfig() для эффектов ответа; Enabled=false
	// гасит TG-ветки close (network-free тест).
	if err := os.MkdirAll(filepath.Dir(getConfigPath()), 0755); err != nil {
		t.Fatal(err)
	}
	raw := `{"chat_id":1,"enabled":false,"sessions":{"sess":{"topic_id":7,"path":"/tmp/sess"}}}`
	if err := os.WriteFile(getConfigPath(), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
}

func mmCreateAskedQuestion(t *testing.T, refs string) answers.Question {
	t.Helper()
	store := answers.NewStore(answersStoreDirGlobal())
	q, err := store.CreateAsk("sess", "/tmp/sess", answers.AskPayload{
		Index: 0, Total: 1, Header: "h", Question: "что делать?",
		Labels: []string{"Работать", "Отдыхать"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if refs != "" {
		if _, err := store.SetMessageRef(q.ID, refs); err != nil {
			t.Fatal(err)
		}
	}
	return q
}

// Reply-ответы в MM: номер / текст варианта / skip / мусор (
// повторяемая ошибка, вопрос открыт) / повторный ответ (closed).
func TestMMReplyAskResolveJourneys(t *testing.T) {
	mmAnswersHome(t)
	store := answers.NewStore(answersStoreDirGlobal())

	cases := []struct {
		name, text, wantChoice, postID string
	}{
		{"номер", "2", "1", "p-num"},
		{"текст варианта", "работать", "0", "p-text"},
		{"skip", "skip", "skip", "p-skip"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := mmCreateAskedQuestion(t, "mm:ch1:"+c.postID)
			var reported string
			if !mmReplyAskResolve(mmTestCfg(true, "own"), "ch1", c.postID, c.text, func(m string) { reported = m }) {
				t.Fatal("reply не распознан как ответ на карточку")
			}
			got, err := store.Get(q.ID)
			if err != nil || got.Status != answers.StatusAnswered || got.Choice != c.wantChoice {
				t.Fatalf("вопрос не отвечен: %+v %v", got, err)
			}
			if got.AnsweredBy != "mattermost" {
				t.Fatalf("AnsweredBy = %q", got.AnsweredBy)
			}
			if reported == "" || !strings.Contains(reported, "✓") {
				t.Fatalf("report = %q", reported)
			}
		})
	}

	t.Run("мусор — повторяемая ошибка", func(t *testing.T) {
		q := mmCreateAskedQuestion(t, "mm:ch1:p9")
		var reported string
		if !mmReplyAskResolve(mmTestCfg(true, "own"), "ch1", "p9", "мусор", func(m string) { reported = m }) {
			t.Fatal("reply не распознан")
		}
		if reported == "" || !strings.Contains(reported, "⚠️") {
			t.Fatalf("report = %q", reported)
		}
		got, _ := store.Get(q.ID)
		if got.Status != answers.StatusPending {
			t.Fatalf("вопрос должен остаться открытым: %s", got.Status)
		}
	})

	t.Run("повторный ответ — closed", func(t *testing.T) {
		mmCreateAskedQuestion(t, "mm:ch1:p2")
		mmReplyAskResolve(mmTestCfg(true, "own"), "ch1", "p2", "1", func(string) {})
		var reported string
		mmReplyAskResolve(mmTestCfg(true, "own"), "ch1", "p2", "1", func(m string) { reported = m })
		if !strings.Contains(reported, "⏹") {
			t.Fatalf("report = %q", reported)
		}
	})

	t.Run("не карточка — false", func(t *testing.T) {
		mmCreateAskedQuestion(t, "mm:ch1:p-other")
		if mmReplyAskResolve(mmTestCfg(true, "own"), "ch1", "nope", "1", func(string) {}) {
			t.Fatal("чужой root не должен резолвиться")
		}
	})
}

// Cross-channel close: ответ из TG/web гасит MM-карточку правкой поста,
// ответ из MM — не трогает её (и наоборот, TG-компонента гасится).
func TestCloseAskCardsOther(t *testing.T) {
	mmAnswersHome(t)
	store := answers.NewStore(answersStoreDirGlobal())
	edited := mmSeams(t, "ch1", "p1", false)

	t.Run("ответ из web гасит mm-пост", func(t *testing.T) {
		q := mmCreateAskedQuestion(t, "mm:ch1:postA")
		upd, err := store.Answer(q.ID, answers.Answer{Choice: "1", Transport: "web"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		closeAskCardsOther(upd, "web")
		if len(*edited) != 1 || !strings.Contains((*edited)[0], "postA|") || !strings.Contains((*edited)[0], "✓ Отвечено (web)") {
			t.Fatalf("edits = %v", *edited)
		}
		*edited = (*edited)[:0]
	})

	t.Run("ответ из mm — mm-пост не правится", func(t *testing.T) {
		q := mmCreateAskedQuestion(t, "mm:ch1:postB")
		upd, err := store.Answer(q.ID, answers.Answer{Choice: "1", Transport: "mattermost"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		closeAskCardsOther(upd, "mattermost")
		if len(*edited) != 0 {
			t.Fatalf("mm-правка при ответе из MM: %v", *edited)
		}
	})

	t.Run("составной ref — правится только mm-компонента", func(t *testing.T) {
		q := mmCreateAskedQuestion(t, "tg:-100:77,mm:ch1:postC")
		upd, err := store.Answer(q.ID, answers.Answer{Choice: "1", Transport: "telegram"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Отвечено из TG: TG-карточку не гасим (это канал ответа), MM — гасим.
		closeAskCardsOther(upd, "telegram")
		if len(*edited) != 1 || !strings.Contains((*edited)[0], "postC|") {
			t.Fatalf("edits = %v", *edited)
		}
	})
}
