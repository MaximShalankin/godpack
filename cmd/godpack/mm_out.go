package main

// mm_out.go — исходящие Mattermost: посты карточек,
// mm-MessageRef, правка поста (cross-channel close), резолв имени канала
// в id. Адресация — SessionInfo.MMChannel / default_channel (синтез ref —
// в config.LoadTo). Гейты: transports.mattermost.enabled=false, пустые
// url/token/team или нерезолвящийся канал → исходящих в MM нет, TG не
// меняется; незнакомый канал — warning в лог, не падение (§6).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/answers"
	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// Швы REST-вызовов (подменяются тестами без стенда).
var (
	// mmOutResolveID — имя канала в team → channel id (кэш внутри).
	mmOutResolveID = mmResolveChannelIDReal
	// mmOutCreatePost — пост в канал (rootID — ответ в тред).
	mmOutCreatePost = mmCreatePostReal
	// mmOutEditPost — правка поста (cross-channel close).
	mmOutEditPost = mmEditPostReal
)

// mmOutClient — клиент из конфига (nil, если транспорт не настроен).
func mmOutClient(cfg *Config) *mmClient {
	if cfg == nil {
		return nil
	}
	mmc := cfg.Transports.Mattermost
	if !mmc.Enabled || mmc.URL == "" || mmc.Token == "" || mmc.Team == "" {
		return nil
	}
	return &mmClient{base: strings.TrimRight(mmc.URL, "/"), token: mmc.Token,
		http: &http.Client{Timeout: 10 * time.Second}}
}

// mmOutChannelName — имя MM-канала сессии (MMChannel → default_channel);
// ok=false — канала нет или транспорт выключен (§6), исходящих в MM нет.
func mmOutChannelName(cfg *Config, sessionName string) (string, bool) {
	if cfg == nil || !cfg.Transports.Mattermost.Enabled {
		return "", false
	}
	info := cfg.Sessions[sessionName]
	if info != nil && info.MMChannel != "" {
		return info.MMChannel, true
	}
	if name := cfg.Transports.Mattermost.DefaultChannel; name != "" {
		return name, true
	}
	return "", false
}

// mmResolveChannelIDReal — имя → id (GET team по имени, затем канал).
// Кэш per-run (ключ team/name): имена в team стабильны.
var mmChannelIDCache sync.Map

func mmResolveChannelIDReal(cfg *Config, name string) (string, error) {
	c := mmOutClient(cfg)
	if c == nil {
		return "", fmt.Errorf("mattermost: транспорт не настроен")
	}
	cacheKey := cfg.Transports.Mattermost.Team + "/" + name
	if id, ok := mmChannelIDCache.Load(cacheKey); ok {
		return id.(string), nil
	}
	var team struct {
		ID string `json:"id"`
	}
	if err := c.do("GET", "/api/v4/teams/name/"+cfg.Transports.Mattermost.Team, nil, &team); err != nil {
		return "", fmt.Errorf("team: %w", err)
	}
	var ch mmChannel
	if err := c.do("GET", "/api/v4/teams/"+team.ID+"/channels/name/"+name, nil, &ch); err != nil {
		return "", fmt.Errorf("канал %q не найден в team %q: %w", name, cfg.Transports.Mattermost.Team, err)
	}
	mmChannelIDCache.Store(cacheKey, ch.ID)
	return ch.ID, nil
}

func mmCreatePostReal(cfg *Config, channelID, rootID, text string) (string, error) {
	c := mmOutClient(cfg)
	if c == nil {
		return "", fmt.Errorf("mattermost: транспорт не настроен")
	}
	p, err := mmCreatePost(c, channelID, rootID, text)
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

func mmEditPostReal(cfg *Config, postID, text string) error {
	c := mmOutClient(cfg)
	if c == nil {
		return fmt.Errorf("mattermost: транспорт не настроен")
	}
	return c.do("PUT", "/api/v4/posts/"+postID, map[string]string{
		"id": postID, "message": text,
	}, nil)
}

// mmMessageRef / parseMMMessageRef — «mm:<channelID>:<postID>»
// . channelID постов MM — 26-символьный id, без двоеточий.
func mmMessageRef(channelID, postID string) string {
	return "mm:" + channelID + ":" + postID
}

func parseMMMessageRef(ref string) (channelID, postID string, ok bool) {
	parts := strings.Split(ref, ":")
	if len(parts) != 3 || parts[0] != "mm" {
		return "", "", false
	}
	if parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// MessageRef вопроса может адресовать карточки в НЕСКОЛЬКИХ каналах
// (TG-топик + MM-канал): храним списком через запятую.
// Формат аддитивный — одиночный ref читается как раньше.
func splitMessageRefs(joined string) []string {
	var out []string
	for _, part := range strings.Split(joined, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func joinMessageRefs(refs []string) string {
	return strings.Join(refs, ",")
}

func messageRefHas(joined, ref string) bool {
	for _, r := range splitMessageRefs(joined) {
		if r == ref {
			return true
		}
	}
	return false
}

// mmAskCardHint — подсказка текстового ответа на MM-карточку (§3:
// кнопок в MM нет, не имитируем).
const mmAskCardHint = "\nОтветь reply на это сообщение: номер варианта (1–N), текст варианта или \"skip\"."

// mmPostAskCard — отправить ask-карточку текстом (answers.Card.TextBody)
// в канал сессии; возвращает mm-MessageRef ("" при гейте/ошибке — TG
// не меняется).
func mmPostAskCard(cfg *Config, sessionName string, body string) string {
	name, ok := mmOutChannelName(cfg, sessionName)
	if !ok {
		return ""
	}
	channelID, err := mmOutResolveID(cfg, name)
	if err != nil {
		logDebug("mm out: %v", err) // §6: warning, не падение
		return ""
	}
	postID, err := mmOutCreatePost(cfg, channelID, "", body+mmAskCardHint)
	if err != nil {
		logDebug("mm out: post ask card: %v", err)
		return ""
	}
	return mmMessageRef(channelID, postID)
}

// closeAskCardMM — погасить MM-карточку вопроса правкой поста
// («✓ Отвечено (transport)», зеркало closeAskCardTG). Best-effort.
func closeAskCardMM(q answers.Question) {
	cfg := currentConfig()
	if cfg == nil {
		return
	}
	for _, ref := range splitMessageRefs(q.MessageRef) {
		_, postID, ok := parseMMMessageRef(ref)
		if !ok {
			continue
		}
		text := fmt.Sprintf("%s\n\n✓ Отвечено (%s)", askCardTitle(q), q.AnsweredBy)
		if err := mmOutEditPost(cfg, postID, text); err != nil {
			logDebug("mm out: close card %s: %v", postID, err)
		}
	}
}

// closeAskCardsOther — cross-channel close (§5): погасить карточки во
// ВСЕХ каналах, кроме того, откуда пришёл ответ.
func closeAskCardsOther(q answers.Question, answeredFrom string) {
	hasTG := false
	for _, ref := range splitMessageRefs(q.MessageRef) {
		if _, _, ok := parseTGMessageRef(ref); ok {
			hasTG = true
		}
	}
	if hasTG && answeredFrom != "telegram" {
		closeAskCardTG(q)
	}
	if answeredFrom != "mattermost" {
		closeAskCardMM(q)
	}
}

// findAskByRefComponent — ask-вопрос по ОДНОЙ компоненте составного
// MessageRef (mm:<chan>:<post> / tg:<chat>:<msg>); статус — любой
// (answered → адаптер канала показывает «уже отвечено»). Стор не умеет
// поиск по компонентам — сканируем каталоги сторов напрямую (формат
// <id>.json публичен: Store.Dir + Question).
func findAskByRefComponent(ref string) (*answersStoreEntry, bool) {
	for _, dir := range answersStoreDirs() {
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, f.Name()))
			if err != nil {
				continue
			}
			var q answers.Question
			if json.Unmarshal(raw, &q) != nil || q.Session == "" {
				continue
			}
			if q.ID != "" && messageRefHas(q.MessageRef, ref) {
				return &answersStoreEntry{dir: dir, q: q}, true
			}
		}
	}
	return nil, false
}

// answersStoreEntry — найденный вопрос + каталог его стора.
type answersStoreEntry struct {
	dir string
	q   answers.Question
}

// store — стор каталога записи.
func (e *answersStoreEntry) store() *answers.Store { return answers.NewStore(e.dir) }

// answersStoreDirs — каталоги всех сторов вопросов (глобальный +
// container-сессии), без построения сторов.
func answersStoreDirs() []string {
	out := []string{answersStoreDirGlobal()}
	cfg := currentConfig()
	if cfg == nil {
		return out
	}
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		_, gpHome, _ := container.SessionDirs(paths.Home(), name)
		out = append(out, gpHome+"/.godpack/answers")
	}
	return out
}

// mmReplyAskResolve — reply-пост в MM как текстовый ответ на ask-карточку
// (§4): root post → mm-MessageRef → normalizeAskTextChoice → resolver с
// Transport=mattermost. Возвращает true, если пост был ответом на открытую
// карточку (текст в сессию не идёт). report — эффекты в канал.
func mmReplyAskResolve(cfg *Config, channelID, rootPostID, text string, report func(msg string)) bool {
	ref := mmMessageRef(channelID, rootPostID)
	entry, ok := findAskByRefComponent(ref)
	if !ok {
		return false
	}
	q := entry.q
	if q.Status != answers.StatusPending {
		report("⏹ Уже отвечено (" + q.AnsweredBy + ")")
		return true
	}
	// «skip» — валидный текстовый ответ (§3), до разбора вариантов.
	choice := strings.TrimSpace(text)
	if !strings.EqualFold(choice, "skip") {
		var err error
		choice, err = normalizeAskTextChoice(q.Ask(), text)
		if err != nil {
			report("⚠️ " + err.Error())
			return true
		}
	}
	res, err := answerResolverFor(entry.store()).Resolve(answers.Answer{
		Kind: answers.KindAsk, ObjectID: q.ID, Choice: choice,
		Actor: "owner", Transport: "mattermost", MessageRef: ref,
	})
	switch {
	case err == nil:
		label := res.Label
		if label == "" {
			label = choice
		}
		report("✓ Отвечено: " + label)
	case errors.Is(err, errAskClosed):
		_, _ = entry.store().Close(q.ID, answers.StatusCancelled)
		report("⏹ Вопрос уже закрыт")
	case err == answers.ErrClosed:
		report("⏹ Уже отвечено (" + res.Question.AnsweredBy + ")")
	case err == answers.ErrStale:
		report("⚠️ Вопрос устарел. Ответьте ещё раз для подтверждения.")
	default:
		logDebug("mm out: resolve %s: %v", q.ID, err)
		report("⚠️ Не удалось: " + err.Error())
	}
	return true
}
