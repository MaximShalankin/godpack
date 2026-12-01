package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"image"
	_ "image/jpeg" // DecodeConfig для PhotoWithinLimits
	_ "image/png"  // DecodeConfig для PhotoWithinLimits
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/tgoutbox"
)

// DebugLog — шов на debug-логгер main: пакет не
// импортирует main; main выставляет реализацию в init.
var DebugLog = func(format string, args ...any) {}

// apiFunc / sleepFunc — тестовые швы для 429-retry: проверка
// повторов не должна ходить в Telegram и реально спать retry_after.
var (
	apiFunc   = API
	sleepFunc = time.Sleep
)

// ipv4Dialer creates a dialer that forces IPv4 connections
// This fixes issues where IPv6 is available but broken (e.g., to Telegram API)
func ipv4Dialer() *net.Dialer {
	return &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
}

// ipv4Transport creates an HTTP transport that forces IPv4
func ipv4Transport() *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// Force IPv4 by using "tcp4" instead of "tcp"
			return ipv4Dialer().DialContext(ctx, "tcp4", addr)
		},
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// createHTTPClient creates an HTTP client that forces IPv4
func createHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: ipv4Transport(),
	}
}

// Shared HTTP client for Telegram API calls (SendMessage, EditMessage, etc.)
var HTTPClient = createHTTPClient(35 * time.Second)

// UploadClient — клиент медиа-загрузок (SendPhoto/Voice/Video/File).
// Bot API принимает до 50 МБ; на медленном канале 35 с общего бюджета
// HTTPClient не хватает, поэтому у загрузок отдельный, более щедрый лимит.
var UploadClient = createHTTPClient(5 * time.Minute)

// Separate client for long-polling getUpdates — needs larger timeout to avoid
// premature Client.Timeout when Telegram long-poll (timeout=30) + network latency
var PollClient = createHTTPClient(60 * time.Second)

// === In-Memory MultiSelect State (replaces file-based) ===
var (
	multiselectStates = make(map[string]*MultiSelectState) // key: "session:qIdx"
	multiselectMutex  sync.RWMutex
)

func multiselectKey(session string, qIdx int) string {
	return fmt.Sprintf("%s:%d", session, qIdx)
}

func getMultiSelectState(session string, qIdx int) *MultiSelectState {
	multiselectMutex.RLock()
	defer multiselectMutex.RUnlock()
	return multiselectStates[multiselectKey(session, qIdx)]
}

func setMultiSelectState(state *MultiSelectState) {
	multiselectMutex.Lock()
	defer multiselectMutex.Unlock()
	multiselectStates[multiselectKey(state.Session, state.QuestionIndex)] = state
}

func DeleteMultiSelectStateMem(session string, qIdx int) {
	multiselectMutex.Lock()
	defer multiselectMutex.Unlock()
	delete(multiselectStates, multiselectKey(session, qIdx))
}

// === File-based MultiSelect State (for inter-process communication) ===

// getMultiSelectFilePath returns the path to the multiselect state file
// (: per-session каталог координации — в контейнере это
// gp-home, смонтированный тем же путём).
func getMultiSelectFilePath(session string, qIdx int) string {
	return paths.RunFileFor(session, fmt.Sprintf("godpack-ms-%s-%d.json", session, qIdx))
}

// SaveMultiSelectStateToFile saves the multiselect state to a file
func SaveMultiSelectStateToFile(state *MultiSelectState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := paths.EnsureRunDir(state.Session); err != nil {
		return err
	}
	return os.WriteFile(getMultiSelectFilePath(state.Session, state.QuestionIndex), data, 0600)
}

// LoadMultiSelectStateFromFile loads the multiselect state from a file
func LoadMultiSelectStateFromFile(session string, qIdx int) (*MultiSelectState, error) {
	data, err := os.ReadFile(getMultiSelectFilePath(session, qIdx))
	if err != nil {
		return nil, err
	}
	var state MultiSelectState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// DeleteMultiSelectStateFile removes the multiselect state file
func DeleteMultiSelectStateFile(session string, qIdx int) error {
	return os.Remove(getMultiSelectFilePath(session, qIdx))
}

const MaxResponseSize = 10 * 1024 * 1024         // 10MB
const maxTelegramDownloadSize = 50 * 1024 * 1024 // 50MB - max file download size

// LogTelegram writes to a debug file for Telegram operations
func LogTelegram(format string, args ...interface{}) {
	f, err := os.OpenFile("/tmp/godpack-telegram-debug.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// sanitizeUTF8 replaces invalid UTF-8 sequences with the replacement character
// This prevents Telegram API errors when text contains invalid UTF-8
func sanitizeUTF8(s string) string {
	valid := true
	for i, r := range s {
		if r == utf8.RuneError {
			// Check if it's a real error or just a valid rune that looks like error
			if !utf8.ValidRune(r) {
				valid = false
				LogTelegram("WARNING: invalid UTF-8 at position %d", i)
			}
		}
	}

	if valid && utf8.ValidString(s) {
		return s
	}

	// Rebuild string with only valid UTF-8 runes
	var result strings.Builder
	result.Grow(len(s))
	for _, r := range s {
		if r == utf8.RuneError || !utf8.ValidRune(r) {
			result.WriteRune('\ufffd') // Unicode replacement character
		} else {
			result.WriteRune(r)
		}
	}
	cleaned := result.String()

	if !utf8.ValidString(cleaned) {
		// Final fallback - strip all non-ASCII if still invalid
		result.Reset()
		for _, r := range cleaned {
			if r < 128 || utf8.ValidRune(r) {
				result.WriteRune(r)
			}
		}
		cleaned = result.String()
	}

	return cleaned
}

// redactTokenError replaces the bot token in error messages with "***"
func redactTokenError(err error, token string) error {
	if err == nil || token == "" {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), token, "***"))
}

// Get performs an HTTP GET and redacts the bot token from any errors
func Get(token string, url string) (*http.Response, error) {
	resp, err := HTTPClient.Get(url)
	if err != nil {
		return nil, redactTokenError(err, token)
	}
	return resp, nil
}

// ClientGet performs an HTTP GET with a custom client and redacts the bot token from any errors
func ClientGet(client *http.Client, token string, url string) (*http.Response, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, redactTokenError(err, token)
	}
	return resp, nil
}

// APIBase returns the Bot API base URL (no trailing slash).
//
// TGTMUX_TELEGRAM_API_BASE overrides the public endpoint — used by the user
// simulator to run a real listener against a local fake Bot API
// without any external network traffic. Empty/unset keeps the public API, so
// production behavior is unchanged.
func APIBase() string {
	base := strings.TrimRight(os.Getenv("TGTMUX_TELEGRAM_API_BASE"), "/")
	if base == "" {
		return "https://api.telegram.org"
	}
	return base
}

// apiMethodURL builds <base>/bot<token>/<method>.
func apiMethodURL(token, method string) string {
	return fmt.Sprintf("%s/bot%s/%s", APIBase(), token, method)
}

func API(config *tconfig.Config, method string, params url.Values) (*TelegramResponse, error) {
	apiURL := apiMethodURL(config.BotToken, method)
	resp, err := HTTPClient.PostForm(apiURL, params)
	if err != nil {
		return nil, redactTokenError(err, config.BotToken)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, MaxResponseSize))
	var result TelegramResponse
	json.Unmarshal(body, &result)
	return &result, nil
}

// Delivered — шов аудита доставки: вызывается, когда Bot API подтвердил
// создание исходящего сообщения и вернул message_id. По умолчанию no-op;
// main вешает сюда запись в основной лог и в event log сессии, которой
// принадлежит топик — чтобы на вопрос «пришло ли сообщение» отвечали
// постоянные логи, а не /tmp/godpack-telegram-debug.log (который чистится
// при перезагрузке). chars — длина отправленной части в байтах.
var Delivered = func(chatID, threadID, messageID int64, chars int) {}

func SendMessage(config *tconfig.Config, chatID int64, threadID int64, text string) error {
	_, err := SendMessageGetID(config, chatID, threadID, text)
	return err
}

// SendMessageAsync ставит сообщение в персистентную очередь listener'а
// : hook не ждёт Telegram и не спит в retry_after. При ошибке
// постановки — синхронная отправка как fallback.
func SendMessageAsync(config *tconfig.Config, chatID int64, threadID int64, text, dedupKey string) error {
	store := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}
	if _, err := store.Enqueue(tgoutbox.Entry{
		ChatID:   chatID,
		ThreadID: threadID,
		Text:     text,
		DedupKey: dedupKey,
	}); err != nil {
		LogTelegram("SendMessageAsync: enqueue failed, falling back to sync: %v", err)
		return SendMessage(config, chatID, threadID, text)
	}
	LogTelegram("SendMessageAsync: queued chatID=%d threadID=%d text_len=%d dedup=%t",
		chatID, threadID, len(text), dedupKey != "")
	return nil
}

// SendNotify — исходящее уведомление, уважающее global enabled. Используется
// автоматизациями/алертами, которые продолжают работать при выключенных
// Telegram-уведомлениях (S2).
func SendNotify(config *tconfig.Config, chatID int64, threadID int64, text string) error {
	if config == nil || !config.Enabled {
		return nil
	}
	return SendMessage(config, chatID, threadID, text)
}

const (
	// maxRateLimitRetries — сколько раз повторять отправку одной части
	// после 429, прежде чем сдаться (иначе возможен бесконечный цикл).
	maxRateLimitRetries = 5
	// maxRateLimitWait — суммарный бюджет ожидания retry_after на одно
	// сообщение. Хук Claude Code живёт с дефолтным timeout (60 с), и
	// длинный sleep внутри него рискует быть убит посреди отправки.
	maxRateLimitWait = 45 * time.Second
)

// telegramTextLen считает длину так, как её считает Telegram: в UTF-16
// code units (символы вне BMP — 2 units). len() в байтах для кириллицы
// завышает длину вдвое и заставляет split'ить сообщения без нужды.
func telegramTextLen(s string) int {
	units := 0
	for _, r := range s {
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

// utf16ByteLimit — наибольший байтовый индекс i, при котором
// telegramTextLen(s[:i]) <= maxUnits и s[:i] оканчивается на границе руны.
func utf16ByteLimit(s string, maxUnits int) int {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > maxUnits {
			return i
		}
		units += w
	}
	return len(s)
}

var (
	// htmlTagRE снимает теги при аварийной plain-отправке одной части.
	htmlTagRE = regexp.MustCompile(`<[^>]*>`)
	// reHTMLAnchor сохраняет URL ссылки при снятии тегов.
	reHTMLAnchor = regexp.MustCompile(`<a href="([^"]*)">([^<]*)</a>`)
	// reRetryAfter достаёт задержку из "Too Many Requests: retry after N".
	reRetryAfter = regexp.MustCompile(`retry after (\d+)`)
)

// htmlPartToPlain — видимый текст HTML-части для отправки без parse_mode:
// теги снимаем (часть могла быть срезана посреди тега), HTML-сущности
// раскрываем обратно. URL ссылки сохраняем текстом — иначе он потеряется.
func htmlPartToPlain(s string) string {
	s = reHTMLAnchor.ReplaceAllString(s, "$2 ($1)")
	return html.UnescapeString(htmlTagRE.ReplaceAllString(s, ""))
}

// rateLimitBudget — общий бюджет ожидания 429 для одного логического
// действия (одно сообщение, один edit).
type rateLimitBudget struct {
	waited  time.Duration
	retries int
}

// callWithRateLimit вызывает Bot API и повторяет 429 с retry_after в
// пределах бюджета. Не-OK ответы, не связанные с 429, возвращаются
// вызывающему без ошибки — он сам решает, что это (parse error,
// «not modified» и т.п.).
func callWithRateLimit(config *tconfig.Config, method string, params url.Values, budget *rateLimitBudget) (*TelegramResponse, error) {
	for {
		result, err := apiFunc(config, method, params)
		if err != nil {
			return nil, err
		}
		if result.OK {
			return result, nil
		}
		if !strings.Contains(result.Description, "Too Many Requests") {
			return result, nil
		}
		matches := reRetryAfter.FindStringSubmatch(result.Description)
		if len(matches) <= 1 {
			return result, nil
		}
		if budget.retries >= maxRateLimitRetries {
			return result, fmt.Errorf("telegram error: %s (rate-limit retries exhausted)", result.Description)
		}
		delaySeconds, _ := strconv.Atoi(matches[1])
		delay := time.Duration(delaySeconds) * time.Second
		if budget.waited+delay > maxRateLimitWait {
			LogTelegram("%s: rate-limit wait %s would exceed budget %s", method, delay, maxRateLimitWait)
			return result, fmt.Errorf("telegram error: %s (rate-limit wait budget %s exceeded)", result.Description, maxRateLimitWait)
		}
		budget.retries++
		budget.waited += delay
		LogTelegram("%s: rate limited, retry %d/%d after %d seconds (total wait %s/%s)",
			method, budget.retries, maxRateLimitRetries, delaySeconds, budget.waited, maxRateLimitWait)
		fmt.Printf("[telegram] %s rate limited, waiting %d seconds...\n", method, delaySeconds)
		sleepFunc(delay)
	}
}

// SendMessageGetID sends a message and returns the message ID for later editing
func SendMessageGetID(config *tconfig.Config, chatID int64, threadID int64, text string) (int64, error) {
	return sendMessageGetID(config, chatID, threadID, text, false)
}

// sendMessageGetID — общий путь отправки. htmlPrepared=true означает, что
// text уже сконвертирован в Telegram HTML (overflow-части EditMessage) и
// повторно прогонять его через MarkdownToTelegramHTML нельзя.
func sendMessageGetID(config *tconfig.Config, chatID int64, threadID int64, text string, htmlPrepared bool) (int64, error) {
	const maxLen = 4000

	LogTelegram("SendMessageGetID called: chatID=%d threadID=%d text_len=%d", chatID, threadID, len(text))

	// Sanitize UTF-8 to prevent Telegram API errors
	text = sanitizeUTF8(text)
	if !utf8.ValidString(text) {
		LogTelegram("ERROR: text still invalid after sanitization, stripping non-ASCII")
		var result strings.Builder
		for _, r := range text {
			if r < 128 {
				result.WriteRune(r)
			}
		}
		text = result.String()
	}

	// HTML с пер-частевой аварийной отправкой: если Telegram отверг HTML
	// одной части, повторяем только эту часть как plain text — уже
	// доставленные части не дублируются.
	var textToSend string
	if htmlPrepared {
		textToSend = text
		LogTelegram("using preformatted HTML, html_len=%d", len(textToSend))
	} else {
		textToSend = MarkdownToTelegramHTML(text)
		LogTelegram("using HTML formatting, html_len=%d", len(textToSend))
	}

	// Split long messages (HTML-aware: теги не рвутся на границе)
	messages := splitHTMLMessage(textToSend, maxLen)
	LogTelegram("split into %d message(s)", len(messages))
	var lastMsgID int64
	budget := &rateLimitBudget{}

	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		// Add continuation marker to parts after the first
		if i > 0 {
			msg = "📄 " + msg
		}
		// Sanitize each part as well
		msg = sanitizeUTF8(msg)
		parseMode := "HTML"
		var result *TelegramResponse

		// Retry loop for one part: rate limit и битый HTML не должны
		// сдвигать отправку к следующей части.
		for {
			LogTelegram("sending part %d/%d (len=%d)", i+1, len(messages), len(msg))
			params := url.Values{
				"chat_id": {fmt.Sprintf("%d", chatID)},
				"text":    {msg},
			}
			if parseMode != "" {
				params.Set("parse_mode", parseMode)
			}
			if threadID > 0 {
				params.Set("message_thread_id", fmt.Sprintf("%d", threadID))
			}

			var err error
			result, err = callWithRateLimit(config, "SendMessage", params, budget)
			if err != nil {
				LogTelegram("ERROR part %d/%d: %v", i+1, len(messages), err)
				fmt.Printf("[telegram ERROR] SendMessage part %d/%d: %v\n", i+1, len(messages), err)
				return 0, err
			}
			if result.OK {
				break
			}
			// HTML этой части не распарсился — отправляем её без разметки.
			if parseMode != "" && strings.Contains(result.Description, "can't parse entities") {
				LogTelegram("HTML parse error on part %d/%d: %s; resending part as plain text", i+1, len(messages), result.Description)
				fmt.Printf("[telegram] HTML parse error, sending part %d/%d as plain text\n", i+1, len(messages))
				msg = htmlPartToPlain(msg)
				parseMode = ""
				continue
			}
			LogTelegram("ERROR part %d/%d: %s", i+1, len(messages), result.Description)
			fmt.Printf("[telegram ERROR] SendMessage part %d/%d: %s\n", i+1, len(messages), result.Description)
			return 0, fmt.Errorf("telegram error: %s", result.Description)
		}
		// Extract message_id from result (нужен и для аудита доставки).
		partID := int64(0)
		if len(result.Result) > 0 {
			var msgResult struct {
				MessageID int64 `json:"message_id"`
			}
			if json.Unmarshal(result.Result, &msgResult) == nil {
				partID = msgResult.MessageID
			}
		}
		// message_id в основном логе (stdout listener'а → ~/.godpack.log) и
		// в /tmp-логе: по нему ищут конкретное сообщение при «не пришло».
		LogTelegram("OK sent part %d/%d to chat=%d thread=%d message_id=%d", i+1, len(messages), chatID, threadID, partID)
		fmt.Printf("[telegram OK] sent part %d/%d (len=%d) to chat=%d thread=%d message_id=%d\n", i+1, len(messages), len(msg), chatID, threadID, partID)
		if partID > 0 {
			lastMsgID = partID
			Delivered(chatID, threadID, partID, len(msg))
		}

		// Small delay between messages to maintain order
		if len(messages) > 1 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	LogTelegram("returning lastMsgID=%d err=nil", lastMsgID)
	return lastMsgID, nil
}

// EditMessage edits an existing message, sending overflow as new messages
func EditMessage(config *tconfig.Config, chatID int64, messageID int64, threadID int64, text string) error {
	const maxLen = 4000

	// Sanitize UTF-8
	text = sanitizeUTF8(text)
	if !utf8.ValidString(text) {
		var result strings.Builder
		for _, r := range text {
			if r < 128 {
				result.WriteRune(r)
			}
		}
		text = result.String()
	}

	// Try HTML formatting first
	htmlText := MarkdownToTelegramHTML(text)

	// Split message - first part goes to edit, rest as new messages
	messages := splitHTMLMessage(htmlText, maxLen)

	// Edit existing message with first part (try HTML first)
	params := url.Values{
		"chat_id":    {fmt.Sprintf("%d", chatID)},
		"message_id": {fmt.Sprintf("%d", messageID)},
		"text":       {messages[0]},
		"parse_mode": {"HTML"},
	}

	plainFallback := false
	budget := &rateLimitBudget{}
	result, err := callWithRateLimit(config, "editMessageText", params, budget)
	if err != nil {
		return err
	}
	if !result.OK {
		// If edit fails due to parse error, try without HTML
		if strings.Contains(result.Description, "can't parse entities") {
			LogTelegram("EditMessage HTML parse error, retrying without parse_mode")
			plainMessages := splitMessage(text, maxLen)
			params.Set("text", plainMessages[0])
			params.Del("parse_mode")
			result, err = callWithRateLimit(config, "editMessageText", params, budget)
			if err != nil {
				return err
			}
			messages = plainMessages
			plainFallback = true
		}
		if !result.OK {
			// Штатный случай: содержимое не изменилось.
			if strings.Contains(result.Description, "message is not modified") {
				return nil
			}
			// 429 уже обработан callWithRateLimit; остальные ошибки —
			// реальный сбой правки, не глотаем.
			LogTelegram("EditMessage failed: %s", result.Description)
			return fmt.Errorf("telegram error: %s", result.Description)
		}
	}

	// Send remaining parts as new messages. HTML-части отправляем как
	// preformatted, иначе sendMessageGetID прогонит их через markdown-
	// конвертер повторно и экранирует теги. В plain-фолбэке messages —
	// исходный markdown, его наоборот нужно сконвертировать.
	for i := 1; i < len(messages); i++ {
		time.Sleep(100 * time.Millisecond)
		if _, err := sendMessageGetID(config, chatID, threadID, messages[i], !plainFallback); err != nil {
			LogTelegram("EditMessage overflow part %d/%d: %v", i+1, len(messages), err)
			return err
		}
	}

	return nil
}

// SendMessageWithKeyboard sends a message with inline keyboard (returns message_id for tracking)
func SendMessageWithKeyboard(config *tconfig.Config, chatID int64, threadID int64, text string, buttons [][]InlineKeyboardButton) (int64, error) {
	return SendMessageWithKeyboardRetry(config, chatID, threadID, text, buttons, 1)
}

// SendMessageWithKeyboardRetry sends a message with inline keyboard and retry support
func SendMessageWithKeyboardRetry(config *tconfig.Config, chatID int64, threadID int64, text string, buttons [][]InlineKeyboardButton, attempt int) (int64, error) {
	// Check if bot is disabled
	if !config.Enabled {
		return 0, nil
	}

	const maxLen = 4000

	// Sanitize UTF-8
	text = sanitizeUTF8(text)
	if !utf8.ValidString(text) {
		var result strings.Builder
		for _, r := range text {
			if r < 128 {
				result.WriteRune(r)
			}
		}
		text = result.String()
	}

	// Try HTML formatting first
	htmlText := MarkdownToTelegramHTML(text)

	// Split long messages - send all but last as regular messages, last with keyboard
	messages := splitHTMLMessage(htmlText, maxLen)

	// Send all but the last message as regular messages. Части уже в HTML —
	// без повторной markdown-конвертации.
	for i := 0; i < len(messages)-1; i++ {
		if _, partErr := sendMessageGetID(config, chatID, threadID, messages[i], true); partErr != nil {
			LogTelegram("SendMessageWithKeyboard: part %d/%d failed: %v", i+1, len(messages), partErr)
			fmt.Printf("[telegram ERROR] SendMessageWithKeyboard part %d/%d: %v\n", i+1, len(messages), partErr)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Send the last message with keyboard
	keyboard := map[string]interface{}{
		"inline_keyboard": buttons,
	}
	keyboardJSON, _ := json.Marshal(keyboard)

	params := url.Values{
		"chat_id":      {fmt.Sprintf("%d", chatID)},
		"text":         {messages[len(messages)-1]},
		"reply_markup": {string(keyboardJSON)},
		"parse_mode":   {"HTML"},
	}
	if threadID > 0 {
		params.Set("message_thread_id", fmt.Sprintf("%d", threadID))
	}

	// Budget общий на всю отправку: 429 на кнопочной части раньше не
	// ретраился вообще (2-частное гейт-сообщение
	// теряло хвост с кнопками без единой строки в логе).
	budget := &rateLimitBudget{}
	result, err := callWithRateLimit(config, "SendMessage", params, budget)
	if err != nil {
		LogTelegram("SendMessageWithKeyboard final part failed: %v", err)
		fmt.Printf("[telegram ERROR] SendMessageWithKeyboard (keyboard part): %v\n", err)
		return 0, err
	}
	if !result.OK {
		// If parse error, retry without HTML
		if strings.Contains(result.Description, "can't parse entities") {
			LogTelegram("SendMessageWithKeyboard HTML parse error, retrying without parse_mode")
			plainMessages := splitMessage(text, maxLen)
			// Re-send earlier messages with plain text
			for i := 0; i < len(plainMessages)-1; i++ {
				SendMessage(config, chatID, threadID, plainMessages[i])
				time.Sleep(100 * time.Millisecond)
			}
			params.Set("text", plainMessages[len(plainMessages)-1])
			params.Del("parse_mode")
			result, err = callWithRateLimit(config, "SendMessage", params, budget)
			if err != nil {
				LogTelegram("SendMessageWithKeyboard final part (plain) failed: %v", err)
				fmt.Printf("[telegram ERROR] SendMessageWithKeyboard (keyboard part, plain): %v\n", err)
				return 0, err
			}
		}
		if !result.OK {
			LogTelegram("SendMessageWithKeyboard rejected: %s", result.Description)
			fmt.Printf("[telegram ERROR] SendMessageWithKeyboard (keyboard part): %s\n", result.Description)
			return 0, fmt.Errorf("telegram error: %s", result.Description)
		}
	}

	// Extract message_id from result
	var messageID int64
	if len(result.Result) > 0 {
		var msgResult struct {
			MessageID int64 `json:"message_id"`
		}
		if json.Unmarshal(result.Result, &msgResult) == nil {
			messageID = msgResult.MessageID
		}
	}
	if messageID > 0 {
		Delivered(chatID, threadID, messageID, len(messages[len(messages)-1]))
	}

	LogTelegram("SendMessageWithKeyboard OK: chat=%d thread=%d message_id=%d parts=%d",
		chatID, threadID, messageID, len(messages))
	return messageID, nil
}

// PinChatMessage закрепляет сообщение в чате/топике (best-effort).
// Нужен human-гейтам рецептов: сообщение с кнопками должно оставаться
// видимым, даже если его вытеснили следующие сообщения.
func PinChatMessage(config *tconfig.Config, chatID, messageID int64) error {
	if config == nil || chatID == 0 || messageID == 0 {
		return nil
	}
	params := url.Values{
		"chat_id":              {fmt.Sprintf("%d", chatID)},
		"message_id":           {fmt.Sprintf("%d", messageID)},
		"disable_notification": {"true"},
	}
	result, err := callWithRateLimit(config, "pinChatMessage", params, &rateLimitBudget{})
	if err != nil {
		return err
	}
	if !result.OK {
		return fmt.Errorf("telegram error: %s", result.Description)
	}
	return nil
}

// SendQuestionWithRetry sends a question with retry logic
// Returns message_id and error
func SendQuestionWithRetry(config *tconfig.Config, chatID int64, threadID int64, msg string, buttons [][]InlineKeyboardButton, maxRetries int, sessionName string, questionIndex int) (int64, error) {
	var lastErr error

	for attempt := 1; attempt <= maxRetries; attempt++ {
		// Update status to "sending"
		UpdateQuestionStatus(sessionName, questionIndex, "sending", 0, "")
		DebugLog("Q%d: sending (attempt %d/%d)...", questionIndex, attempt, maxRetries)

		messageID, err := SendMessageWithKeyboardRetry(config, chatID, threadID, msg, buttons, attempt)
		if err == nil {
			// Success - update status to "sent"
			UpdateQuestionStatus(sessionName, questionIndex, "sent", messageID, "")
			DebugLog("Q%d: sent successfully (message_id=%d)", questionIndex, messageID)
			return messageID, nil
		}

		lastErr = err
		DebugLog("Q%d: failed (%v), attempt %d/%d", questionIndex, err, attempt, maxRetries)

		if attempt < maxRetries {
			DebugLog("Q%d: retrying in 2s...", questionIndex)
			time.Sleep(2 * time.Second)
		}
	}

	// All retries failed - update status to "failed"
	errMsg := ""
	if lastErr != nil {
		errMsg = lastErr.Error()
		// Truncate error message if too long
		if len(errMsg) > 100 {
			errMsg = errMsg[:97] + "..."
		}
	}
	UpdateQuestionStatus(sessionName, questionIndex, "failed", 0, errMsg)
	DebugLog("Q%d: FAILED after %d attempts: %s", questionIndex, maxRetries, errMsg)

	return 0, lastErr
}

// AnswerCallbackQuery отвечает на callback_query. С text — всплывающий
// toast (: toast-вариант жил сырым вызовом в main).
func AnswerCallbackQuery(config *tconfig.Config, callbackID string, text ...string) {
	params := url.Values{
		"callback_query_id": {callbackID},
	}
	if len(text) > 0 && text[0] != "" {
		params.Set("text", text[0])
	}
	API(config, "AnswerCallbackQuery", params)
}

// GetUpdatesURL — URL long-poll'а getUpdates (: сборка URL
// переехала из cmd/godpack, чтобы параметры poll'а жили в одном месте).
//
// allowed_updates=[] (empty JSON array) resets the update-type filter
// to the default "all types". Telegram remembers the last filter from
// any getUpdates/setWebhook call; an external experiment left it at
// ["message"], so every callback_query was dropped server-side and
// AskUserQuestion button clicks never reached the listener.
// Pass it on every poll so the filter can never stick again.
func GetUpdatesURL(token string, offset, timeoutSec int) string {
	return fmt.Sprintf("%s?offset=%d&timeout=%d&allowed_updates=%%5B%%5D",
		apiMethodURL(token, "getUpdates"), offset, timeoutSec)
}

func EditMessageRemoveKeyboard(config *tconfig.Config, chatID int64, messageID int, newText string) {
	const maxLen = 4000

	// Split long text, first part edits existing message, rest as new messages
	messages := splitMessage(newText, maxLen)

	params := url.Values{
		"chat_id":    {fmt.Sprintf("%d", chatID)},
		"message_id": {fmt.Sprintf("%d", messageID)},
		"text":       {messages[0]},
	}
	if result, err := callWithRateLimit(config, "editMessageText", params, &rateLimitBudget{}); err != nil {
		LogTelegram("EditMessageRemoveKeyboard: %v", err)
	} else if !result.OK {
		LogTelegram("EditMessageRemoveKeyboard failed: %s", result.Description)
	}

	// Send remaining parts as new messages (with continuation marker)
	for i := 1; i < len(messages); i++ {
		time.Sleep(100 * time.Millisecond)
		// Use topic thread ID from the original message if available
		threadID := int64(0)
		SendMessage(config, chatID, threadID, "📄 "+messages[i])
	}
}

func SendTypingAction(config *tconfig.Config, chatID int64, threadID int64) {
	params := url.Values{
		"chat_id": {fmt.Sprintf("%d", chatID)},
		"action":  {"typing"},
	}
	if threadID > 0 {
		params.Set("message_thread_id", fmt.Sprintf("%d", threadID))
	}
	API(config, "sendChatAction", params)
}

// SendTypingActionCtx — typing-индикатор с контекстом и возвращаемой
// ошибкой: ephemeral-пин исполняет свой 5с
// бюджет, сбой транспорта виден вызывающему. Существующий
// SendTypingAction (void, горячие пути) не трогаем.
func SendTypingActionCtx(ctx context.Context, config *tconfig.Config, chatID int64, threadID int64) error {
	params := url.Values{
		"chat_id": {fmt.Sprintf("%d", chatID)},
		"action":  {"typing"},
	}
	if threadID > 0 {
		params.Set("message_thread_id", fmt.Sprintf("%d", threadID))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		apiMethodURL(config.BotToken, "sendChatAction"),
		strings.NewReader(params.Encode()))
	if err != nil {
		return redactTokenError(err, config.BotToken)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return redactTokenError(err, config.BotToken)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, MaxResponseSize))
	var result TelegramResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("sendChatAction: разбор ответа: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("telegram error: %s", result.Description)
	}
	return nil
}

func splitMessage(text string, maxLen int) []string {
	if telegramTextLen(text) <= maxLen {
		return []string{text}
	}

	var messages []string
	remaining := text

	for telegramTextLen(remaining) > maxLen {
		// byteLimit — граница по UTF-16 units, не по байтам: для
		// кириллицы байтовый порог резал сообщение вдвое раньше.
		byteLimit := utf16ByteLimit(remaining, maxLen)
		if byteLimit <= 0 {
			byteLimit = len(remaining)
		}
		// Find a good split point (newline or space)
		splitAt := byteLimit

		// Try to split at a newline first
		if idx := strings.LastIndex(remaining[:byteLimit], "\n"); idx >= 0 &&
			telegramTextLen(remaining[:idx+1]) > maxLen/2 {
			splitAt = idx + 1
		} else if idx := strings.LastIndex(remaining[:byteLimit], " "); idx >= 0 &&
			telegramTextLen(remaining[:idx+1]) > maxLen/2 {
			// Fall back to space
			splitAt = idx + 1
		}

		messages = append(messages, strings.TrimRight(remaining[:splitAt], " \n"))
		remaining = remaining[splitAt:]
	}
	if remaining != "" {
		messages = append(messages, remaining)
	}

	return messages
}

// SendFile sends a file to Telegram (max 50MB)
func SendFile(config *tconfig.Config, chatID int64, threadID int64, filePath string, caption string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	// Add chat_id
	writer.WriteField("chat_id", fmt.Sprintf("%d", chatID))
	if threadID > 0 {
		writer.WriteField("message_thread_id", fmt.Sprintf("%d", threadID))
	}
	if caption != "" {
		writer.WriteField("caption", caption)
	}

	// Add file
	part, err := writer.CreateFormFile("document", filepath.Base(filePath))
	if err != nil {
		return err
	}
	io.Copy(part, file)
	writer.Close()

	resp, err := UploadClient.Post(
		apiMethodURL(config.BotToken, "sendDocument"),
		writer.FormDataContentType(),
		body,
	)
	if err != nil {
		return redactTokenError(err, config.BotToken)
	}
	defer resp.Body.Close()

	var result TelegramResponse
	json.NewDecoder(resp.Body).Decode(&result)
	if !result.OK {
		return fmt.Errorf("telegram error: %s", result.Description)
	}
	return nil
}

// SendVoice sends a voice message (OGG/Opus) to Telegram
func SendVoice(config *tconfig.Config, chatID int64, threadID int64, filePath string, caption string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	writer.WriteField("chat_id", fmt.Sprintf("%d", chatID))
	if threadID > 0 {
		writer.WriteField("message_thread_id", fmt.Sprintf("%d", threadID))
	}
	if caption != "" {
		writer.WriteField("caption", caption)
	}

	part, err := writer.CreateFormFile("voice", filepath.Base(filePath))
	if err != nil {
		return err
	}
	io.Copy(part, file)
	writer.Close()

	resp, err := UploadClient.Post(
		apiMethodURL(config.BotToken, "SendVoice"),
		writer.FormDataContentType(),
		body,
	)
	if err != nil {
		return redactTokenError(err, config.BotToken)
	}
	defer resp.Body.Close()

	var result TelegramResponse
	json.NewDecoder(resp.Body).Decode(&result)
	if !result.OK {
		return fmt.Errorf("telegram error: %s", result.Description)
	}
	return nil
}

const maxPhotoSize = 10 * 1024 * 1024 // 10MB - max photo size for Telegram Bot API

// === Pending File Tracking System ===

// QuestionStatus represents the status of a single question
type QuestionStatus struct {
	Index     int    `json:"index"`
	Header    string `json:"header"`
	Status    string `json:"status"` // pending, sending, sent, failed
	MessageID int64  `json:"message_id,omitempty"`
	Error     string `json:"error,omitempty"`
	Attempts  int    `json:"attempts"`
}

// PendingFile represents the tracking file for questions
type PendingFile struct {
	Session        string           `json:"session"`
	Created        string           `json:"created"`
	Questions      []QuestionStatus `json:"questions"`
	TotalQuestions int              `json:"total_questions"`
}

// GetPendingFilePath returns the path to the pending file for a session
// (: per-session каталог координации).
func GetPendingFilePath(sessionName string) string {
	return paths.RunFileFor(sessionName, "godpack-pending-"+sessionName+".json")
}

// QuestionData represents a question from the hook (matches HookData.ToolInput.Questions type)
type QuestionData struct {
	Question    string `json:"question"`
	Header      string `json:"header"`
	MultiSelect bool   `json:"multiSelect"`
	Options     []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
}

// CreatePendingFile creates a new pending file with all questions in "pending" status
func CreatePendingFile(sessionName string, questions []QuestionData) error {
	if err := paths.EnsureRunDir(sessionName); err != nil {
		return err
	}
	pending := PendingFile{
		Session:        sessionName,
		Created:        time.Now().Format("2006-01-02T15:04:05"),
		TotalQuestions: len(questions),
		Questions:      make([]QuestionStatus, len(questions)),
	}

	for i, q := range questions {
		pending.Questions[i] = QuestionStatus{
			Index:    i,
			Header:   q.Header,
			Status:   "pending",
			Attempts: 0,
		}
	}

	data, err := json.MarshalIndent(pending, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(GetPendingFilePath(sessionName), data, 0600)
}

// LoadPendingFile loads the pending file for a session
func LoadPendingFile(sessionName string) (*PendingFile, error) {
	data, err := os.ReadFile(GetPendingFilePath(sessionName))
	if err != nil {
		return nil, err
	}

	var pending PendingFile
	if err := json.Unmarshal(data, &pending); err != nil {
		return nil, err
	}

	return &pending, nil
}

// SavePendingFile saves the pending file
func SavePendingFile(sessionName string, pending *PendingFile) error {
	data, err := json.MarshalIndent(pending, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(GetPendingFilePath(sessionName), data, 0600)
}

// UpdateQuestionStatus updates the status of a question in the pending file
func UpdateQuestionStatus(sessionName string, index int, status string, messageID int64, errMsg string) error {
	pending, err := LoadPendingFile(sessionName)
	if err != nil {
		return err
	}

	if index >= 0 && index < len(pending.Questions) {
		pending.Questions[index].Status = status
		pending.Questions[index].MessageID = messageID
		pending.Questions[index].Error = errMsg
		pending.Questions[index].Attempts++
	}

	return SavePendingFile(sessionName, pending)
}

// DeletePendingFile removes the pending file
func DeletePendingFile(sessionName string) error {
	return os.Remove(GetPendingFilePath(sessionName))
}

// CountSentQuestions returns the number of successfully sent questions
func CountSentQuestions(pending *PendingFile) int {
	count := 0
	for _, q := range pending.Questions {
		if q.Status == "sent" {
			count++
		}
	}
	return count
}

// CountFailedQuestions returns the number of failed questions
func CountFailedQuestions(pending *PendingFile) int {
	count := 0
	for _, q := range pending.Questions {
		if q.Status == "failed" {
			count++
		}
	}
	return count
}

// === MultiSelect Support (Part 3) ===

// MultiSelectState tracks the selected options for a MultiSelect question
type MultiSelectState struct {
	Session       string   `json:"session"`
	QuestionIndex int      `json:"question_index"`
	Selected      []int    `json:"selected"`      // 0-based indices of selected options
	ChatID        int64    `json:"chat_id"`       // Telegram chat ID for editing
	OptionLabels  []string `json:"option_labels"` // Original option labels for display
}

// ToggleOption adds or removes an option from the selected list
func ToggleOption(selected []int, optionIndex int) []int {
	for i, idx := range selected {
		if idx == optionIndex {
			// Remove it
			return append(selected[:i], selected[i+1:]...)
		}
	}
	// Add it (maintain sorted order)
	result := append(selected, optionIndex)
	// Sort
	for i := 0; i < len(result)-1; i++ {
		for j := i + 1; j < len(result); j++ {
			if result[i] > result[j] {
				result[i], result[j] = result[j], result[i]
			}
		}
	}
	return result
}

// FormatMultiSelectAnswer formats selected options for the Claude Code MultiSelect TUI.
// Returns "<digits>\t\n" where digits are concatenated 1-based option indices.
// Each digit is a cursor-independent toggle shortcut, Tab opens the submit dialog,
// and Enter confirms submission. Verified empirically 2026-06-21.
//
// Examples:
//
//	[1] (0-based) → "2\t\n" (toggle opt 2, submit)
//	[0,2] (0-based) → "13\t\n" (toggle opt 1 and opt 3, submit)
//
// sendKeysToTmux sends this via `tmux send-keys -l`, which transmits each byte as a
// literal keystroke; \t = Tab key, \n = Enter key. (Bracketed paste would insert
// them as literal text and break the dialog Phase 1.)
func FormatMultiSelectAnswer(selected []int) string {
	if len(selected) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, idx := range selected {
		sb.WriteString(strconv.Itoa(idx + 1))
	}
	sb.WriteString("\t\n")
	return sb.String()
}

// ParseMultiSelectCallback parses the new simplified callback format: ms:session:qIdx:optIdx
func ParseMultiSelectCallback(data string) (session string, qIdx, optIdx int, ok bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 4 || parts[0] != "ms" {
		return "", 0, 0, false
	}
	session = parts[1]
	qIdx, _ = strconv.Atoi(parts[2])
	optIdx, _ = strconv.Atoi(parts[3])
	return session, qIdx, optIdx, true
}

// IsValidImage checks if the file is a valid JPEG or PNG image
func IsValidImage(filePath string) error {
	// Check extension
	ext := strings.ToLower(filepath.Ext(filePath))
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		return fmt.Errorf("invalid image format: only JPEG and PNG are allowed (got %s)", ext)
	}

	// Check if file exists
	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("file not found: %s", filePath)
		}
		return fmt.Errorf("cannot access file: %w", err)
	}

	// Check file size
	if info.Size() > maxPhotoSize {
		return fmt.Errorf("file too large: %d bytes (max %d bytes = 10MB)", info.Size(), maxPhotoSize)
	}

	return nil
}

// Габаритные лимиты photo Bot API: соотношение сторон ≤ 20, сумма
// ширины и высоты ≤ 10000 (: канвас-скриншоты с экстремальным
// ratio Telegram отклоняет PHOTO_INVALID_DIMENSIONS).
const (
	maxPhotoDimensionSum   = 10000
	maxPhotoDimensionRatio = 20
)

// PhotoWithinLimits — габариты файла в рамках photo Bot API. Нечитаемый
// или непарсящийся файл — false: решение за document (иначе отправка
// photo гарантированно упадёт).
func PhotoWithinLimits(filePath string) bool {
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return false
	}
	if cfg.Width+cfg.Height > maxPhotoDimensionSum {
		return false
	}
	w, h := cfg.Width, cfg.Height
	if w < h {
		w, h = h, w
	}
	return w <= h*maxPhotoDimensionRatio
}

const maxVideoSize = 50 * 1024 * 1024 // 50MB — Bot API limit for sendVideo

// IsValidVideo reports whether filePath can be delivered inline via
// sendVideo. Telegram clients play MP4/MOV (H.264) natively; other
// containers (e.g. WebM) must go as documents.
func IsValidVideo(filePath string) error {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".mp4", ".mov", ".m4v", ".mpeg", ".mpg":
	default:
		return fmt.Errorf("invalid video format: %s (sendVideo supports MP4/MOV)", filepath.Ext(filePath))
	}
	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("file not found: %s", filePath)
		}
		return fmt.Errorf("cannot access file: %w", err)
	}
	if info.Size() > maxVideoSize {
		return fmt.Errorf("file too large: %d bytes (max %d bytes = 50MB)", info.Size(), maxVideoSize)
	}
	return nil
}

// SendVideo sends a video inline (playable in the chat, unlike sendDocument).
// Same Bot API limit as documents: 50MB.
func SendVideo(config *tconfig.Config, chatID int64, threadID int64, filePath string, caption string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	writer.WriteField("chat_id", fmt.Sprintf("%d", chatID))
	if threadID > 0 {
		writer.WriteField("message_thread_id", fmt.Sprintf("%d", threadID))
	}
	if caption != "" {
		writer.WriteField("caption", sanitizeUTF8(caption))
	}
	writer.WriteField("supports_streaming", "true")

	part, err := writer.CreateFormFile("video", filepath.Base(filePath))
	if err != nil {
		return err
	}
	io.Copy(part, file)
	writer.Close()

	resp, err := UploadClient.Post(
		apiMethodURL(config.BotToken, "sendVideo"),
		writer.FormDataContentType(),
		body,
	)
	if err != nil {
		return redactTokenError(err, config.BotToken)
	}
	defer resp.Body.Close()

	var result TelegramResponse
	json.NewDecoder(resp.Body).Decode(&result)
	if !result.OK {
		return fmt.Errorf("telegram error: %s", result.Description)
	}
	return nil
}

// SendPhoto sends a photo to Telegram (max 10MB for bots)
func SendPhoto(config *tconfig.Config, chatID int64, threadID int64, filePath string, caption string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	// Add chat_id
	writer.WriteField("chat_id", fmt.Sprintf("%d", chatID))
	if threadID > 0 {
		writer.WriteField("message_thread_id", fmt.Sprintf("%d", threadID))
	}
	if caption != "" {
		// Sanitize caption for UTF-8
		caption = sanitizeUTF8(caption)
		writer.WriteField("caption", caption)
	}

	// Add photo file
	part, err := writer.CreateFormFile("photo", filepath.Base(filePath))
	if err != nil {
		return err
	}
	io.Copy(part, file)
	writer.Close()

	resp, err := UploadClient.Post(
		apiMethodURL(config.BotToken, "SendPhoto"),
		writer.FormDataContentType(),
		body,
	)
	if err != nil {
		return redactTokenError(err, config.BotToken)
	}
	defer resp.Body.Close()

	var result TelegramResponse
	json.NewDecoder(resp.Body).Decode(&result)
	if !result.OK {
		return fmt.Errorf("telegram error: %s", result.Description)
	}
	return nil
}

// DownloadTelegramFile downloads a file from Telegram
func DownloadTelegramFile(config *tconfig.Config, fileID string, destPath string) error {
	// Get file path from Telegram
	resp, err := Get(config.BotToken, fmt.Sprintf("%s?file_id=%s", apiMethodURL(config.BotToken, "getFile"), fileID))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var result struct {
		OK     bool `json:"ok"`
		Result struct {
			FilePath string `json:"file_path"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return err
	}
	if !result.OK {
		return fmt.Errorf("failed to get file path")
	}

	// Download the file
	fileURL := fmt.Sprintf("%s/file/bot%s/%s", APIBase(), config.BotToken, result.Result.FilePath)
	fileResp, err := Get(config.BotToken, fileURL)
	if err != nil {
		return err
	}
	defer fileResp.Body.Close()

	// Check Content-Length if available for early rejection
	if contentLength := fileResp.ContentLength; contentLength > maxTelegramDownloadSize {
		return fmt.Errorf("file too large: %d bytes (max %d)", contentLength, maxTelegramDownloadSize)
	}

	out, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer out.Close()

	// Limit reader to prevent DoS via disk exhaustion
	limitedReader := io.LimitReader(fileResp.Body, maxTelegramDownloadSize)
	written, err := io.Copy(out, limitedReader)
	if err != nil {
		return err
	}

	// Check if we hit the limit (more data existed)
	if written == maxTelegramDownloadSize {
		return fmt.Errorf("file download exceeded size limit (max %d)", maxTelegramDownloadSize)
	}

	return nil
}

// minTopicCreateInterval — минимальная пауза между последовательными
// createForumTopic в одном процессе. Telegram ограничивает создание
// топиков (batch-спавн трёх `instance new` подряд стабильно ловил 429,
// ); пауза сглаживает серию, остальное добирает retry.
const minTopicCreateInterval = time.Second

// lastTopicCreate — unix-нано метка предыдущего CreateForumTopic.
var lastTopicCreate atomic.Int64

// throttleTopicCreation выдерживает minTopicCreateInterval после предыдущего
// вызова. Первый вызов не ждёт.
func throttleTopicCreation() {
	prev := lastTopicCreate.Load()
	now := time.Now().UnixNano()
	if prev != 0 {
		if wait := time.Duration(now - prev); wait < minTopicCreateInterval {
			sleepFunc(minTopicCreateInterval - wait)
		}
	}
	lastTopicCreate.Store(time.Now().UnixNano())
}

func CreateForumTopic(config *tconfig.Config, name string) (int64, error) {
	if config.GroupID == 0 {
		return 0, fmt.Errorf("no group configured. Add bot to a group with topics enabled and run: godpack setgroup")
	}

	throttleTopicCreation()

	params := url.Values{
		"chat_id": {fmt.Sprintf("%d", config.GroupID)},
		"name":    {name},
	}

	// 429 при создании топика больше не сжигает инстанс: callWithRateLimit
	// ждёт retry_after и повторяет в пределах общего бюджета.
	result, err := callWithRateLimit(config, "CreateForumTopic", params, &rateLimitBudget{})
	if err != nil {
		return 0, err
	}
	if !result.OK {
		return 0, fmt.Errorf("failed to create topic: %s", result.Description)
	}

	var topic TopicResult
	if err := json.Unmarshal(result.Result, &topic); err != nil {
		return 0, fmt.Errorf("failed to parse topic result: %w", err)
	}

	return topic.MessageThreadID, nil
}

// BotCommand is one entry of the bot command menu.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// BotCommands — меню Telegram, автогенерируемое из реестра действий (Р4.1:
// регистрация команды автоматически даёт ей пункт меню; setMyCommands
// заменяет список целиком при каждом старте listener'а).
func BotCommands() []BotCommand {
	specs := actions.List()
	out := make([]BotCommand, 0, len(specs))
	for _, s := range specs {
		out = append(out, BotCommand{Command: s.Name, Description: s.Description})
	}
	return out
}

// SetBotCommands registers the command menu for the current bot (config token).
// setMyCommands REPLACES the whole list — called on every listener start so the
// menu always matches this binary's handlers.
func SetBotCommands(botToken string) {
	payload, err := json.Marshal(map[string][]BotCommand{"commands": BotCommands()})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to marshal bot commands: %v\n", err)
		return
	}
	resp, err := HTTPClient.Post(
		apiMethodURL(botToken, "setMyCommands"),
		"application/json",
		bytes.NewReader(payload),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to set bot commands: %v\n", redactTokenError(err, botToken))
		return
	}
	resp.Body.Close()
}

// EditMessageWithKeyboard — правка текста с ПЕРЕВЕШИВАНИЕМ inline-клавиатуры
// (: per-пунктные вердикты не должны снимать остальные кнопки —
// editMessageText без reply_markup сносит разметку).
func EditMessageWithKeyboard(config *tconfig.Config, chatID int64, messageID int, newText, keyboardJSON string) {
	const maxLen = 4000
	messages := splitMessage(newText, maxLen)
	params := url.Values{
		"chat_id":      {fmt.Sprintf("%d", chatID)},
		"message_id":   {fmt.Sprintf("%d", messageID)},
		"text":         {messages[0]},
		"reply_markup": {keyboardJSON},
	}
	if result, err := callWithRateLimit(config, "editMessageText", params, &rateLimitBudget{}); err != nil {
		LogTelegram("EditMessageWithKeyboard: %v", err)
	} else if !result.OK {
		LogTelegram("EditMessageWithKeyboard failed: %s", result.Description)
	}
	for i := 1; i < len(messages); i++ {
		time.Sleep(100 * time.Millisecond)
		SendMessage(config, chatID, 0, "📄 "+messages[i])
	}
}
