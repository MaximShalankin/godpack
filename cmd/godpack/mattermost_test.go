package main

// mattermost_test.go — интеграционный круг MM-адаптера против стенда
// (docker compose + setup.sh, simulator/mattermost).
// Пропуск: TGTMUX_SIM_INTEGRATION != 1 или :8065 недоступен.
// Матрикс policy-вердиктов: stranger → один
// deny-polite ответ; operator /stats → проходит, доставка текста —
// нет; observer → тишина+аудит; owner → доставка в сессию-канал
// (через шов mmDeliverUserText).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/transport"
)

const (
	mmStandURL     = "http://localhost:8065"
	mmStandTeam    = "godpack-test"
	mmStandChannel = "town-square"
)

func mmStandReachable() bool {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(mmStandURL + "/api/v4/system/ping")
	return err == nil && resp.StatusCode < 500
}

// mmStandToken — токен godpack-mm-stand из локального (gitignored)
// simulator/mattermost/.token.
func mmStandToken(t *testing.T) string {
	t.Helper()
	for _, p := range []string{
		filepath.Join("..", "..", "simulator", "mattermost", ".token"),
		filepath.Join("simulator", "mattermost", ".token"),
	} {
		if b, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	t.Skip("нет simulator/mattermost/.token (setup.sh стенда)")
	return ""
}

// mmLogin — session-токен пользователя стенда (пароль Test1234!).
func mmLogin(t *testing.T, username string) string {
	t.Helper()
	body := fmt.Sprintf(`{"login_id":%q,"password":"Test1234!"}`, username+"@test.local")
	resp, err := http.Post(mmStandURL+"/api/v4/users/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("login %s: %v", username, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("login %s: %d", username, resp.StatusCode)
	}
	return resp.Header.Get("Token")
}

func mmAPI(t *testing.T, token, method, path string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(method, mmStandURL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s: %d %v", method, path, resp.StatusCode, out)
	}
	return out
}

// mmSend — JSON-запрос с токеном; возвращает декодированный ответ.
func mmSend(t *testing.T, token, method, path, body string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(method, mmStandURL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s: %d %v", method, path, resp.StatusCode, out)
	}
	return out
}

// mmEnsureBot — бот-аккаунт godpack-bot (админ создаёт юзера+токен,
// добавляет в team и канал стенда; существует — переиспользуем).
func mmEnsureBot(t *testing.T, adminToken string) string {
	t.Helper()
	const botName = "godpack-bot"
	if u, err := tryMMUsername(t, adminToken, botName); err == nil && u != nil {
		return mmUserToken(t, adminToken, u["id"].(string), botName)
	}
	u := mmSend(t, adminToken, "POST", "/api/v4/users",
		`{"email":"godpack-bot@test.local","username":"`+botName+`","password":"Test1234!"}`)
	botID := u["id"].(string)
	team := mmAPI(t, adminToken, "GET", "/api/v4/teams/name/"+mmStandTeam)
	mmSend(t, adminToken, "POST", "/api/v4/teams/"+team["id"].(string)+"/members",
		`{"team_id":"`+team["id"].(string)+`","user_id":"`+botID+`"}`)
	ch := mmAPI(t, adminToken, "GET", fmt.Sprintf("/api/v4/teams/%s/channels/name/%s", team["id"], mmStandChannel))
	mmSend(t, adminToken, "POST", "/api/v4/channels/"+ch["id"].(string)+"/members", `{"user_ids":["`+botID+`"]}`)
	return mmUserToken(t, adminToken, botID, botName)
}

// tryMMUsername — поиск пользователя без fatal (nil, если нет).
func tryMMUsername(t *testing.T, token, name string) (map[string]any, error) {
	t.Helper()
	req, _ := http.NewRequest("GET", mmStandURL+"/api/v4/users/username/"+name, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		return nil, fmt.Errorf("not found")
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out, nil
}

// mmUserToken — personal access token пользователя (выдаёт админ).
func mmUserToken(t *testing.T, adminToken, userID, desc string) string {
	t.Helper()
	out := mmSend(t, adminToken, "POST", "/api/v4/users/"+userID+"/tokens",
		`{"description":"`+desc+`"}`)
	return out["token"].(string)
}

// mmStandPostAs — пост от имени пользователя; возвращает post id.
func mmStandPostAs(t *testing.T, token, channelID, text string) string {
	t.Helper()
	body := fmt.Sprintf(`{"channel_id":%q,"message":%q}`, channelID, text)
	resp, err := http.Post(mmStandURL+"/api/v4/posts", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 300 {
		t.Fatalf("post: %d", resp.StatusCode)
	}
	return out.ID
}

// mmBotPostsInChannel — живые посты бота в канале не старше sinceMs
// (канал стенда общий между субтестами — фильтруем по времени).
func mmBotPostsInChannel(t *testing.T, client *mmClient, meID, channelID string, sinceMs int64) []mmPost {
	t.Helper()
	var list mmPostList
	if err := client.do("GET", "/api/v4/channels/"+channelID+"/posts?per_page=50", nil, &list); err != nil {
		t.Fatalf("channel posts: %v", err)
	}
	var out []mmPost
	for _, id := range list.Order {
		if p, ok := list.Posts[id]; ok && p.UserID == meID && p.DeleteAt == 0 && p.CreateAt >= sinceMs {
			out = append(out, p)
		}
	}
	return out
}

func mmResetThrottle(t *testing.T) {
	t.Helper()
	denyAuditTGMu.Lock()
	defer denyAuditTGMu.Unlock()
	denyAuditTGSeen = map[string]time.Time{}
}

// mmStandFixture — подготовка окружения теста: изолированный HOME,
// клиент/состояние адаптера, конфиг с принципалами стенда, канал.
func mmStandFixture(t *testing.T) (*mmState, *Config, string) {
	t.Helper()
	if os.Getenv("TGTMUX_SIM_INTEGRATION") != "1" {
		t.Skip("set TGTMUX_SIM_INTEGRATION=1 to run mattermost stand journeys")
	}
	if !mmStandReachable() {
		t.Skip("mattermost stand :8065 недоступен (docker compose up -d + setup.sh)")
	}
	// Изоляция HOME: аудит пишется в eventlog, конфиг-функции не должны
	// видеть реальный ~/.godpack.json (правило «Защита конфига»).
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)

	adminToken := mmStandToken(t)
	// Продакшн-топология: у адаптера СВОЙ бот-аккаунт (иначе посты
	// owner-mm — Self и гейт их гасит). Бота заводит админ стенда;
	// повторный запуск — переиспользует существующего.
	botToken := mmEnsureBot(t, adminToken)
	client := &mmClient{base: mmStandURL, token: botToken, http: &http.Client{Timeout: 10 * time.Second}}
	var me mmUser
	if err := client.do("GET", "/api/v4/users/me", nil, &me); err != nil {
		t.Fatalf("users/me: %v", err)
	}
	team := mmAPI(t, adminToken, "GET", "/api/v4/teams/name/"+mmStandTeam)
	ch := mmAPI(t, adminToken, "GET", fmt.Sprintf("/api/v4/teams/%s/channels/name/%s", team["id"], mmStandChannel))

	userID := func(name string) string {
		u := mmAPI(t, adminToken, "GET", "/api/v4/users/username/"+name)
		return u["id"].(string)
	}
	cfg := &Config{
		Transports: config.TransportsConfig{Mattermost: config.MattermostConfig{
			URL: mmStandURL, Token: botToken, Team: mmStandTeam, Enabled: true,
		}},
		Policy: config.PolicyConfig{Principals: []config.Principal{
			{Transport: "mattermost", User: userID("owner-mm"), Role: config.RoleOwner},
			{Transport: "mattermost", User: userID("operator-mm"), Role: config.RoleOperator},
			{Transport: "mattermost", User: userID("observer-mm"), Role: config.RoleObserver},
		}},
	}
	state := &mmState{client: client, me: me, teamID: team["id"].(string)}
	return state, cfg, ch["id"].(string)
}

// feed — прогон поста через полный путь адаптера (нормализация →
// dispatcher → эффекты → route).
func feed(state *mmState, cfg *Config, channelID, fromUserID, text string) {
	mmHandlePost(cfg, state, mmChannel{ID: channelID, Name: mmStandChannel, Type: "O"}, mmPost{
		ID:        fmt.Sprintf("test-%d", time.Now().UnixNano()),
		CreateAt:  time.Now().UnixMilli(),
		UserID:    fromUserID,
		ChannelID: channelID,
		Message:   text,
	})
}

func TestMMStrangerOnePoliteReply(t *testing.T) {
	state, cfg, chID := mmStandFixture(t)
	strangerID := mmAPI(t, state.client.token, "GET", "/api/v4/users/username/stranger-mm")["id"].(string)
	mmResetThrottle(t)
	since := time.Now().UnixMilli()

	secret := "строго-секретный-текст-216"
	for i := 0; i < 3; i++ {
		feed(state, cfg, chID, strangerID, secret)
	}
	posts := mmBotPostsInChannel(t, state.client, state.me.ID, chID, since)
	if len(posts) != 1 || posts[0].Message != denyPoliteText {
		t.Fatalf("ожидался ровно один polite-ответ, got %d: %v", len(posts), posts)
	}
	// Аудит есть, но без текста входящего.
	blob := ""
	if raw, err := os.ReadFile(filepath.Join(homeLogsEvents(t), eventlog.SID(eventlog.SystemSession)+".jsonl")); err == nil {
		blob = string(raw)
	}
	if !strings.Contains(blob, "incoming-deny:message") {
		t.Fatalf("аудит deny не записан: %q", blob)
	}
	if strings.Contains(blob, secret) {
		t.Fatalf("текст входящего утёк в аудит")
	}
}

func TestMMOperatorReadonlyVsDelivery(t *testing.T) {
	state, cfg, chID := mmStandFixture(t)
	opID := mmAPI(t, state.client.token, "GET", "/api/v4/users/username/operator-mm")["id"].(string)
	mmResetThrottle(t)
	since := time.Now().UnixMilli()

	// /stats проходит гейт: ответ команды есть и это не polite.
	feed(state, cfg, chID, opID, "/stats")
	posts := mmBotPostsInChannel(t, state.client, state.me.ID, chID, since)
	if len(posts) == 0 {
		t.Fatal("/stats оператора не прошёл гейт (нет ответа)")
	}
	if posts[0].Message == denyPoliteText { // order: новые первыми
		t.Fatalf("/stats оператора получил polite-отказ")
	}

	// Доставка текста — нет: один polite.
	before := len(mmBotPostsInChannel(t, state.client, state.me.ID, chID, since))
	feed(state, cfg, chID, opID, "запиши-это-в-сессию-216")
	posts = mmBotPostsInChannel(t, state.client, state.me.ID, chID, since)
	if len(posts) != before+1 || posts[0].Message != denyPoliteText {
		t.Fatalf("доставка оператора: ожидался один polite, got %d→%d", before, len(posts))
	}
}

func TestMMObserverSilent(t *testing.T) {
	state, cfg, chID := mmStandFixture(t)
	obsID := mmAPI(t, state.client.token, "GET", "/api/v4/users/username/observer-mm")["id"].(string)
	mmResetThrottle(t)
	since := time.Now().UnixMilli()

	before := len(mmBotPostsInChannel(t, state.client, state.me.ID, chID, since))
	feed(state, cfg, chID, obsID, "наблюдение-216")
	posts := mmBotPostsInChannel(t, state.client, state.me.ID, chID, since)
	if len(posts) != before {
		t.Fatalf("ответ наблюдателю: %d постов", len(posts)-before)
	}
	blob := ""
	if raw, err := os.ReadFile(filepath.Join(homeLogsEvents(t), eventlog.SID(eventlog.SystemSession)+".jsonl")); err == nil {
		blob = string(raw)
	}
	if !strings.Contains(blob, "observer-mm") {
		t.Fatalf("аудит наблюдателя не записан")
	}
}

func TestMMOwnerDeliveryToSession(t *testing.T) {
	state, cfg, chID := mmStandFixture(t)
	mmResetThrottle(t)
	since := time.Now().UnixMilli()

	// Сессия с mattermost-ref на канал стенда: доставка владельца
	// должна резолвиться в неё (шов mmDeliverUserText).
	cfg.Sessions = map[string]*config.SessionInfo{
		"mmsess": {Refs: []config.ChannelRef{{
			Transport: "mattermost", Channel: chID,
		}}},
	}
	var gotSession, gotText string
	orig := mmDeliverUserText
	mmDeliverUserText = func(c *Config, sess, text string, src eventlog.Source, notify func(string)) (DeliveryResult, error) {
		gotSession, gotText = sess, text
		if src != mmSource {
			t.Errorf("source = %q, want %q", src, mmSource)
		}
		return DeliveryResult{}, nil
	}
	t.Cleanup(func() { mmDeliverUserText = orig })

	ownerID := mmAPI(t, state.client.token, "GET", "/api/v4/users/username/owner-mm")["id"].(string)
	feed(state, cfg, chID, ownerID, "владелец-пишет-в-сессию-216")
	if gotSession != "mmsess" || gotText != "владелец-пишет-в-сессию-216" {
		t.Fatalf("доставка owner: session=%q text=%q", gotSession, gotText)
	}
	// Никакого polite/refuse-поста от бота.
	posts := mmBotPostsInChannel(t, state.client, state.me.ID, chID, since)
	for _, p := range posts {
		if p.Message == denyPoliteText {
			t.Fatalf("owner получил отказ")
		}
	}
}

func TestMMSelfFilter(t *testing.T) {
	state, cfg, chID := mmStandFixture(t)
	mmResetThrottle(t)
	since := time.Now().UnixMilli()
	// Собственный пост (user id == me) — молча, без аудита и ответа.
	before := len(mmBotPostsInChannel(t, state.client, state.me.ID, chID, since))
	feed(state, cfg, chID, state.me.ID, "self-noise-216")
	if got := len(mmBotPostsInChannel(t, state.client, state.me.ID, chID, since)); got != before {
		t.Fatalf("ответ на self-пост: %d", got-before)
	}
	// dispatcher это подтверждает напрямую (unit-уровень).
	dec := transportDispatcher.Dispatch(transport.Message{
		Transport: "mattermost", Self: true, Kind: transport.KindText,
	}, cfg.ResolvePrincipal)
	if !dec.Self || dec.Deliver || dec.AuditDeny {
		t.Fatalf("self-вердикт: %+v", dec)
	}
}

// homeLogsEvents — каталог eventlog изолированного HOME.
func homeLogsEvents(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(home, ".godpack-logs", "events")
}

func TestMMPollCycle(t *testing.T) {
	// Smoke пути воркера: инициализация state + два безошибочных тика
	// (второй — с since=lastCheck; наши посты там Self и гасятся).
	_, cfg, _ := mmStandFixture(t)
	mmResetThrottle(t)
	st, err := mmPoll(cfg, nil)
	if err != nil {
		t.Fatalf("mmPoll init: %v", err)
	}
	if st.me.ID == "" || st.teamID == "" || len(st.channels) == 0 {
		t.Fatalf("state не инициализирован: me=%q team=%q channels=%d", st.me.ID, st.teamID, len(st.channels))
	}
	if _, err := mmPoll(cfg, st); err != nil {
		t.Fatalf("mmPoll tick: %v", err)
	}
}
