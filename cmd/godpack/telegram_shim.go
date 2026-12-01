package main

// Шим-слой над internal/telegram: транспорт и Telegram
// API-типы живут в пакете, здесь — алиасы и function-vars, чтобы ~60
// колл-сайтов main не менялись в этой волне.
//
// Решение 2026-11-25 (по вердикту bookworm-root): граница
// cmd/godpack ↔ internal/* ЗАМОРОЖЕНА — «волна cmd» не планируется, шимы
// остаются стабильным швом. Удаление шима — только отдельным тикетом с
// доказательством «0 ссылок вне шима».
//
// telegram_updates.go остался в main: это listener-склейка (schedule,
// actions, sessions, webui).

import "github.com/MaximShalankin/godpack/internal/telegram"

// Типы Bot API.
type (
	TelegramMessage      = telegram.TelegramMessage
	TelegramPhoto        = telegram.TelegramPhoto
	TelegramDocument     = telegram.TelegramDocument
	CallbackQuery        = telegram.CallbackQuery
	TelegramUpdateItem   = telegram.TelegramUpdateItem
	TelegramUpdate       = telegram.TelegramUpdate
	TelegramResponse     = telegram.TelegramResponse
	TopicResult          = telegram.TopicResult
	InlineKeyboardButton = telegram.InlineKeyboardButton
	MultiSelectState     = telegram.MultiSelectState
	QuestionData         = telegram.QuestionData
)

// Транспорт и его константы.
var (
	telegramHTTPClient = telegram.HTTPClient
	telegramPollClient = telegram.PollClient
	// telegramAPIBase — база Bot API (: env TGTMUX_TELEGRAM_API_BASE
	// для локального фейкового API симулятора; по умолчанию публичный API).
	telegramAPIBase = telegram.APIBase
)

const maxResponseSize = telegram.MaxResponseSize

// Функции пакета (пока как значения — сигнатуры не дублируются).
var (
	telegramAPI                  = telegram.API
	telegramGet                  = telegram.Get
	telegramClientGet            = telegram.ClientGet
	telegramGetUpdatesURL        = telegram.GetUpdatesURL
	sendMessage                  = telegram.SendMessage
	sendMessageGetID             = telegram.SendMessageGetID
	sendMessageWithKeyboard      = telegram.SendMessageWithKeyboard
	sendQuestionWithRetry        = telegram.SendQuestionWithRetry
	answerCallbackQuery          = telegram.AnswerCallbackQuery
	editMessageWithKeyboard      = telegram.EditMessageWithKeyboard
	sendTypingAction             = telegram.SendTypingAction
	isValidVideo                 = telegram.IsValidVideo
	isValidImage                 = telegram.IsValidImage
	downloadTelegramFile         = telegram.DownloadTelegramFile
	createForumTopic             = telegram.CreateForumTopic
	botCommands                  = telegram.BotCommands
	setBotCommands               = telegram.SetBotCommands
	logTelegram                  = telegram.LogTelegram
	getPendingFilePath           = telegram.GetPendingFilePath
	createPendingFile            = telegram.CreatePendingFile
	loadPendingFile              = telegram.LoadPendingFile
	deletePendingFile            = telegram.DeletePendingFile
	countSentQuestions           = telegram.CountSentQuestions
	countFailedQuestions         = telegram.CountFailedQuestions
	toggleOption                 = telegram.ToggleOption
	formatMultiSelectAnswer      = telegram.FormatMultiSelectAnswer
	parseMultiSelectCallback     = telegram.ParseMultiSelectCallback
	saveMultiSelectStateToFile   = telegram.SaveMultiSelectStateToFile
	loadMultiSelectStateFromFile = telegram.LoadMultiSelectStateFromFile
	deleteMultiSelectStateFile   = telegram.DeleteMultiSelectStateFile
	deleteMultiSelectStateMem    = telegram.DeleteMultiSelectStateMem
)

// getMultiSelectState/setMultiSelectState не шимим: main их не зовёт.

func init() {
	// Пакет не импортирует main — debug-логгер приходит швом.
	telegram.DebugLog = logDebug
	// Аудит доставки: message_id подтверждённых отправок — в основной лог
	// и event log сессии (telegram_delivery.go).
	telegram.Delivered = telegramDelivered
}
