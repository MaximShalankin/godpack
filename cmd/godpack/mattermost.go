package main

// mattermost.go — минимальный MM-адаптер входящих
// против стенда (simulator/mattermost). Read-only вход:
// poll REST API (WebSocket — позже при нагрузке), только текст
// (кнопки/медиа — P1c/P2, не имитируем). Гейт — тот же единый
// transportDispatcher; эффекты (deny-polite ответ, аудит) — MM-ные.
//
// Конфиг: transports.mattermost.{url, token, team, enabled}; выкл по
// умолчанию; токен — только локальный конфиг, не в репо.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/transport"
)

// mmSource — источник событий MM в event log (аддитивно к константам
// eventlog, без правки пакета).
const mmSource = eventlog.Source("mattermost")

// mmPollInterval — период опроса каналов (var — подменяется тестами).
var mmPollInterval = 3 * time.Second

// mmDeliverUserText — шов доставки текста в сессию (подменяется
// интеграционным тестом стенда).
var mmDeliverUserText = deliverUserText

// mmClient — тонкий REST-клиент Mattermost API v4.
type mmClient struct {
	base  string // например http://localhost:8065
	token string
	http  *http.Client
}

func (c *mmClient) do(method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("mm %s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

type mmUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

type mmChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"` // O — public, P — private, D — direct
}

type mmPost struct {
	ID        string `json:"id"`
	CreateAt  int64  `json:"create_at"`
	DeleteAt  int64  `json:"delete_at"`
	UserID    string `json:"user_id"`
	ChannelID string `json:"channel_id"`
	RootID    string `json:"root_id"`
	Message   string `json:"message"`
	Type      string `json:"type"`
}

type mmPostList struct {
	Order []string          `json:"order"`
	Posts map[string]mmPost `json:"posts"`
}

// mmState — контекст воркера между опросами.
type mmState struct {
	client    *mmClient
	me        mmUser
	teamID    string
	channels  []mmChannel
	lastCheck int64 // ms epoch
}

// mmChatType — маппинг типа канала MM в TG-подобный chatType
// (policy-резолвер выбирает deny-kind: группы → polite, личка → silent).
func mmChatType(channelType string) string {
	switch channelType {
	case "O", "P":
		return "group"
	case "D":
		return "private"
	}
	return channelType
}

// startMattermostWorker — воркер listener'а: при
// transports.mattermost.enabled опрашивает каналы team и прогоняет
// входящие через единый dispatcher. Выкл — тихий no-op на каждом тике.
func startMattermostWorker() {
	go func() {
		var state *mmState
		ticker := time.NewTicker(mmPollInterval)
		defer ticker.Stop()
		for range ticker.C {
			cfg := currentConfig()
			if cfg == nil || !cfg.Transports.Mattermost.Enabled {
				state = nil
				continue
			}
			var err error
			state, err = mmPoll(cfg, state)
			if err != nil {
				logDebug("mattermost: %v", err)
			}
		}
	}()
}

// mmPoll — один цикл: ленивая инициализация (клиент/me/team/каналы) +
// выборка новых постов с since=lastCheck. Возвращает state (nil при
// ошибке инициализации — следующий тик начнёт заново).
func mmPoll(cfg *Config, state *mmState) (*mmState, error) {
	mmc := cfg.Transports.Mattermost
	if state == nil {
		state = &mmState{
			client: &mmClient{base: strings.TrimRight(mmc.URL, "/"), token: mmc.Token, http: &http.Client{Timeout: 10 * time.Second}},
		}
		if err := state.client.do("GET", "/api/v4/users/me", nil, &state.me); err != nil {
			return nil, fmt.Errorf("users/me: %w", err)
		}
		var team struct {
			ID string `json:"id"`
		}
		if err := state.client.do("GET", "/api/v4/teams/name/"+mmc.Team, nil, &team); err != nil {
			return nil, fmt.Errorf("team %q: %w", mmc.Team, err)
		}
		state.teamID = team.ID
		if err := state.client.do("GET", "/api/v4/users/me/teams/"+team.ID+"/channels", nil, &state.channels); err != nil {
			return nil, fmt.Errorf("channels: %w", err)
		}
		// Слушаем только канальные чаты (O/P): direct-каналы — P1c.
		var chans []mmChannel
		for _, ch := range state.channels {
			if ch.Type == "O" || ch.Type == "P" {
				chans = append(chans, ch)
			}
		}
		state.channels = chans
		state.lastCheck = time.Now().Add(-2 * time.Second).UnixMilli()
	}
	now := time.Now().UnixMilli()
	for _, ch := range state.channels {
		var list mmPostList
		if err := state.client.do("GET", "/api/v4/channels/"+ch.ID+"/posts?since="+fmt.Sprint(state.lastCheck), nil, &list); err != nil {
			return state, fmt.Errorf("posts %s: %w", ch.Name, err)
		}
		for _, id := range list.Order {
			p, ok := list.Posts[id]
			if !ok || p.CreateAt <= state.lastCheck || p.DeleteAt != 0 {
				continue
			}
			if p.Type != "" { // system/join-посты и прочие не-сообщения
				continue
			}
			mmHandlePost(cfg, state, ch, p)
		}
	}
	state.lastCheck = now
	return state, nil
}

// mmHandlePost — нормализация поста → единый dispatcher → эффекты.
func mmHandlePost(cfg *Config, state *mmState, ch mmChannel, p mmPost) {
	m := transport.Message{
		Transport: "mattermost",
		Ref: config.ChannelRef{
			Transport: "mattermost",
			Channel:   ch.ID,
			Thread:    p.RootID,
		},
		From:     p.UserID,
		ChatType: mmChatType(ch.Type),
		Self:     p.UserID == state.me.ID,
		Kind:     transport.KindText,
		Text:     p.Message,
	}
	dec := transportDispatcher.Dispatch(m, cfg.ResolvePrincipal)
	if dec.Self {
		return
	}
	if dec.AuditDeny {
		mmAuditDeny(m)
	}
	if dec.AuditObserve {
		mmAuditObserver(m)
	}
	if !dec.Deliver {
		if dec.Polite {
			mmSendDenyPolite(state.client, m)
		}
		return
	}
	emitPin(pins.Event{Pin: "in.mattermost.update", Source: "mattermost",
		Payload: map[string]any{
			"kind":    m.AuditKind(),
			"channel": m.Ref.Channel,
			"thread":  m.Ref.Thread,
			"text":    pinText(m.Text, 200),
		}})
	mmRoute(cfg, state, m)
}

// mmRoute — доставка прошедшего гейт: реестр команд (owner/operator
// read-only) + текст в сессию по Ref (sessions.ByAddress). Только
// текст (инвариант 5: кнопки/медиа — P1c/P2).
func mmRoute(cfg *Config, state *mmState, m transport.Message) {
	text := strings.TrimSpace(m.Text)
	if text == "" {
		return
	}
	if strings.HasPrefix(text, "/") {
		if handled := mmDispatchAction(cfg, state, m, text); handled {
			return
		}
	}
	//: reply в треде MM-карточки ask-вопроса — текстовый
	// ответ на неё (normalizeAskTextChoice, Transport=mattermost), а не
	// текст в сессию. Не карточка — обычная доставка ниже.
	if m.Ref.Thread != "" {
		if mmReplyAskResolve(cfg, m.Ref.Channel, m.Ref.Thread, text, func(reply string) {
			mmPostText(state.client, m.Ref.Channel, reply)
		}) {
			return
		}
	}
	session := mmSessionByAddress(cfg, state, m)
	if session == "" {
		mmPostText(state.client, m.Ref.Channel, "⚠️ No session linked to this channel.")
		return
	}
	if _, err := mmDeliverUserText(cfg, session, text, mmSource, func(reply string) {
		mmPostText(state.client, m.Ref.Channel, reply)
	}); err != nil {
		logDebug("deliverUserText mattermost: %v", err)
	}
}

// mmSessionByAddress — сессия по MM-адресу входящего:
// входящий пост несёт channel ID, а синтезированный ref сессии — имя
// канала из MMChannel/default_channel; матчатся оба представления.
func mmSessionByAddress(cfg *Config, state *mmState, m transport.Message) string {
	if session := sessions.ByAddress(cfg, "mattermost", m.Ref.Channel, m.Ref.Thread); session != "" {
		return session
	}
	for _, ch := range state.channels {
		if ch.ID == m.Ref.Channel {
			return sessions.ByAddress(cfg, "mattermost", ch.Name, m.Ref.Thread)
		}
	}
	return ""
}

// mmDispatchAction — команды реестра из MM (аналог
// dispatchTelegramActionWithIO; сессия — по mattermost-ref).
func mmDispatchAction(cfg *Config, state *mmState, m transport.Message, text string) bool {
	name, args, ok := parseSlashCommand(text)
	if !ok || !actionKnown(name) {
		return false
	}
	// Sessionless-набор — как в TG (иначе команде негде исполняться).
	sessionless := map[string]bool{
		"stats": true, "toggle": true, "interp": true, "inbox": true,
		"help": true, "auth": true, "schedule": true,
	}
	session := mmSessionByAddress(cfg, state, m)
	if !sessionless[name] && session == "" {
		mmPostText(state.client, m.Ref.Channel, "⚠️ No session linked to this channel.")
		return true
	}
	out := &mmActionIO{client: state.client, channelID: m.Ref.Channel}
	ctx := &ActionContext{
		Config:     cfg,
		LiveConfig: cfg,
		Session:    session,
		Source:     mmSource,
		IO:         out,
		Actor:      "mm:" + m.From,
	}
	started := time.Now()
	handled, err := DispatchActionName(ctx, name, args)
	if handled {
		logActionActor(ctx.Actor, mmSource, session, name, started, err)
	}
	if handled && err != nil {
		logDebug("mm action %s: %v", name, err)
	}
	return handled
}

// mmActionIO — ActionIO поверх MM REST: ответы команд уходят постом в
// канал-источник. Кнопок нет (KeyboardIO не реализован — Context.
// Keyboardf честно деградирует в текст).
type mmActionIO struct {
	client    *mmClient
	channelID string
}

func (o *mmActionIO) Info(text string)  { mmPostText(o.client, o.channelID, text) }
func (o *mmActionIO) Error(text string) { mmPostText(o.client, o.channelID, text) }

// InfoToTopic — MM-треды не поддержаны (P1c): отвечаем в канал.
func (o *mmActionIO) InfoToTopic(_ int64, text string) { o.Info(text) }

func (o *mmActionIO) StartProgress(text string) string {
	p, err := mmCreatePost(o.client, o.channelID, "", text)
	if err != nil || p.ID == "" {
		return "0"
	}
	return p.ID
}

func (o *mmActionIO) UpdateProgress(id, text string, _ bool) {
	if id == "" || id == "0" {
		o.Info(text)
		return
	}
	if err := o.client.do("PUT", "/api/v4/posts/"+id, map[string]string{
		"id": id, "message": text,
	}, nil); err != nil {
		o.Info(text)
	}
}

func (o *mmActionIO) Attachment(_, _, _ string) error {
	return fmt.Errorf("mattermost: исходящие вложения — P1c")
}

// mmCreatePost — пост (root_id — для ответа в тред).
func mmCreatePost(c *mmClient, channelID, rootID, text string) (mmPost, error) {
	var p mmPost
	err := c.do("POST", "/api/v4/posts", map[string]string{
		"channel_id": channelID,
		"message":    text,
		"root_id":    rootID,
	}, &p)
	return p, err
}

func mmPostText(c *mmClient, channelID, text string) {
	if _, err := mmCreatePost(c, channelID, "", text); err != nil {
		logDebug("mm post: %v", err)
	}
}

// mmSendDenyPolite — throttled polite-ответ (тот же текст/окно, что в
// TG; ключ — (channel, user), throttle-стор общий).
func mmSendDenyPolite(c *mmClient, m transport.Message) {
	if denyAuditTGThrottled(fmt.Sprintf("polite|%s|%s", m.Ref.Channel, m.From)) {
		return
	}
	mmPostText(c, m.Ref.Channel, denyPoliteText)
}

// mmAuditDeny — аудит отказа (без текста входящего;).
func mmAuditDeny(m transport.Message) {
	if denyAuditTGThrottled(fmt.Sprintf("deny|%s|%s|%s", m.Ref.Channel, m.From, m.AuditKind())) {
		return
	}
	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	_, _ = lg.AppendAction(mmSource, eventlog.SystemSession, eventlog.ActionFields{
		Action:  "incoming-deny:" + m.AuditKind(),
		OK:      false,
		Verdict: "deny",
		Actor:   "mm:" + m.Ref.Channel + ":" + m.From,
	})
}

// mmAuditObserver — аудит наблюдателя.
func mmAuditObserver(m transport.Message) {
	if denyAuditTGThrottled(fmt.Sprintf("obs|%s|%s", m.Ref.Channel, m.From)) {
		return
	}
	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	_, _ = lg.AppendAction(mmSource, eventlog.SystemSession, eventlog.ActionFields{
		Action:  fmt.Sprintf("observer-mm: channel=%s from=%s", m.Ref.Channel, m.From),
		OK:      false,
		Verdict: "deny",
		Actor:   "mm:" + m.Ref.Channel + ":" + m.From,
	})
}
