package main

// hooks_shim.go — шим на internal/hooks (волна hooks):
// хук-хендлеры, HookData-типы, таблица событий и гейты inbox/vault живут в
// пакете; здесь — type-алиасы и function-vars для остального main (cmd_*,
// errorwatch, actions, transcript_backfill, eventlog_glue) и вайринг швов
// пакета на listener-склейку (eventlog_glue, peak, commands).

import (
	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
)

type HookOption = hooks.HookOption
type HookQuestion = hooks.HookQuestion
type HookToolInput = hooks.HookToolInput
type HookData = hooks.HookData

// hookTable — единая точка «событие → CLI → хендлер» (Р4.1); потребители —
// cmd_table.go (CLI-диспетчер) и cmd_install.go (settings.json).
var hookTable = hooks.Table

var (
	handleHook             = hooks.HandleHook
	handleNotificationHook = hooks.HandleNotificationHook
	handlePermissionHook   = hooks.HandlePermissionHook
	handleOutputHook       = hooks.HandleOutputHook
	handlePromptHook       = hooks.HandlePromptHook
	handleSessionStartHook = hooks.HandleSessionStartHook
	handleQuestionHook     = hooks.HandleQuestionHook
)

// Хелперы, которыми пользуется остальной main.
var (
	findTranscriptPath      = hooks.FindTranscriptPath
	readTranscriptPointer   = hooks.ReadTranscriptPointer
	getLastAssistantMessage = hooks.GetLastAssistantMessage
	readLastNLines          = hooks.ReadLastNLines
	getBackendPrefix        = hooks.GetBackendPrefix
	truncateString          = hooks.TruncateString
	eventTextPreview        = hooks.TextPreview
	toolInputSummary        = hooks.ToolInputSummary
	askUserDoneMarkerExists = hooks.AskUserDoneMarkerExists
)

// Шимы для тестов main-пакета (бывшие unexported-функции хуков).
var (
	logPromptMirror          = hooks.LogPromptMirror
	formatToolInputInfo      = hooks.FormatToolInputInfo
	resolveTmuxSessionName   = hooks.ResolveTmuxSessionName
	multiselectButtons       = hooks.MultiselectButtons
	singleSelectButtons      = hooks.SingleSelectButtons
	withSkipButton           = hooks.WithSkipButton
	recordToolEvent          = hooks.RecordToolEvent
	recordAssistantTextEvent = hooks.RecordAssistantTextEvent
	inboxAssessHookEvent     = hooks.AssessInboxHookEvent
	ticketsAssessHookEvent   = hooks.AssessTicketsHookEvent
	vaultAssessHookEvent     = hooks.AssessVaultHookEvent
)

// isAnsweringMarkerStale — commands.go (cleanupStaleAnsweringMarker) и webui;
// реализация в пакете (маркер принадлежит AskUser-потоку).
var isAnsweringMarkerStale = hooks.IsAnsweringMarkerStale

// Вайринг швов пакета (var-инициализация, порядок init не важен).
var (
	_ = wireHooksSeams()
)

func wireHooksSeams() bool {
	hooks.DebugLog = logDebug
	//: хук-процессы грузят конфиг тихо — stderr хука виден
	// владельцу (deny-причины), шум "[config] Loading/Loaded" тонет там.
	hooks.LoadConfig = loadConfigQuiet
	hooks.ActiveRunTopic = activeRunTopicForSession
	hooks.AppendEvent = appendSessionEvent
	hooks.AppendEventUnique = appendSessionEventUnique
	hooks.ConsumePendingUserSource = consumePendingUserSource
	hooks.PeakStatus = getPeakStatus
	hooks.PeakEmoji = backendPeakEmoji
	hooks.EmitPin = emitHookPin
	hooks.NotifyAsync = notifyAsyncViaPin
	hooks.EditMessage = editMessage
	hooks.NotifyMedia = notifyMediaViaPin
	//: в контейнере эти швы уходят в pins call-мост, на хосте —
	// прежний прямой транспорт.
	hooks.SendMessageGetID = hookSendMessageGetID
	hooks.SendPermissionCard = hookSendPermissionCard
	hooks.SendQuestionWithRetry = hookSendQuestionWithRetry
	hooks.SendQuestionMessage = hookSendQuestionMessage
	//: typing-индикатор — пин out.notify.typing[telegram].
	hooks.SendTyping = sendTypingViaPin
	return true
}
