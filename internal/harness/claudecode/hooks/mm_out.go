package hooks

// mm_out.go — исходящие Mattermost из hook-процессов.
// Hook-процесс отправляет карточку/уведомление в MM напрямую REST'ом
// (токен в конфиге), мимо listener'а: ask-карточке нужен post id сразу —
// для MessageRef в стор вопроса. Синтез адреса — config.LoadTo
// (SessionInfo.MMChannel / default_channel); здесь только имя канала.
//
// Гейты (§6): transports.mattermost выключен/не настроен, у сессии нет
// канала или канал не резолвится → тихий no-op, TG-ветка не меняется.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// mmAskCardHint — подсказка текстового ответа на MM-карточку (§3: кнопок
// в MM нет, не имитируем).
const mmAskCardHint = "\nОтветь reply на это сообщение: номер варианта (1–N), текст варианта или \"skip\"."

// mmOutHTTP — клиент исходящих (var — подменяется тестами).
var mmOutHTTP = &http.Client{Timeout: 10 * time.Second}

// SendAskCardMM — отправить ask-карточку текстом в MM-канал сессии;
// возвращает MessageRef «mm:<channelID>:<postID>» ("" — гейт/ошибка).
// Шов: тесты подменяют без стенда.
var SendAskCardMM = func(cfg *tconfig.Config, sessionName, text string) string {
	channelID, ok := mmOutChannel(cfg, sessionName)
	if !ok {
		return ""
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := mmOutDo(cfg, "POST", "/api/v4/posts", map[string]string{
		"channel_id": channelID, "message": text,
	}, &p); err != nil {
		logDebug("mm out: ask card: %v", err)
		return ""
	}
	if p.ID == "" {
		return ""
	}
	return "mm:" + channelID + ":" + p.ID
}

// NotifySessionMM — зеркало уведомления сессии в MM-канал (§2: Stop/
// Notification/вопросы идут по ВСЕМ адресам сессии). Best-effort.
var NotifySessionMM = func(cfg *tconfig.Config, sessionName, text string) {
	channelID, ok := mmOutChannel(cfg, sessionName)
	if !ok {
		return
	}
	if err := mmOutDo(cfg, "POST", "/api/v4/posts", map[string]string{
		"channel_id": channelID, "message": text,
	}, nil); err != nil {
		logDebug("mm out: notify: %v", err)
	}
}

// mmOutChannel — канал сессии по имени (гейт: enabled + url/token/team).
func mmOutChannel(cfg *tconfig.Config, sessionName string) (string, bool) {
	if cfg == nil {
		return "", false
	}
	mmc := cfg.Transports.Mattermost
	if !mmc.Enabled || mmc.URL == "" || mmc.Token == "" || mmc.Team == "" {
		return "", false
	}
	name := ""
	if info := cfg.Sessions[sessionName]; info != nil {
		name = info.MMChannel
		if name == "" {
			name = mmc.DefaultChannel
		}
	}
	if name == "" {
		return "", false
	}
	var team struct {
		ID string `json:"id"`
	}
	if err := mmOutDo(cfg, "GET", "/api/v4/teams/name/"+mmc.Team, nil, &team); err != nil {
		logDebug("mm out: team: %v", err)
		return "", false
	}
	var ch struct {
		ID string `json:"id"`
	}
	if err := mmOutDo(cfg, "GET", "/api/v4/teams/"+team.ID+"/channels/name/"+name, nil, &ch); err != nil {
		// §6: незнакомый канал — warning, не падение
		logDebug("mm out: канал %q не найден в team %q: %v", name, mmc.Team, err)
		return "", false
	}
	return ch.ID, true
}

// mmOutDo — REST-вызов с токеном транспорта.
func mmOutDo(cfg *tconfig.Config, method, path string, body, out any) error {
	base := strings.TrimRight(cfg.Transports.Mattermost.URL, "/")
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Transports.Mattermost.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := mmOutHTTP.Do(req)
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
