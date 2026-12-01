package main

// Шим-слой над internal/inbox: протокол (парсинг,
// валидация, ссылки), watcher-политика (режимы/state/pending/prompt/lazy/
// summary) и состояние живут в пакете; хук-гейт (HookData/logDebug/
// sendMessage) и доставка (deliverUserText/Telegram/eventlog) остаются
// в main до волн hooks/actions.

import "github.com/MaximShalankin/godpack/internal/inbox"

// Типы протокола и watcher-состояния.
type (
	inboxCheck           = inbox.Check
	inboxFrontmatter     = inbox.Frontmatter
	inboxFilename        = inbox.Filename
	inboxValidationInput = inbox.ValidationInput
	inboxWatchState      = inbox.WatchState
	inboxProjectState    = inbox.ProjectState
	inboxPendingFile     = inbox.PendingFile
	inboxNotice          = inbox.Notice
)

const (
	inboxDeny        = inbox.Deny
	inboxWarn        = inbox.Warn
	inboxKindRequest = inbox.KindRequest
	inboxKindInfo    = inbox.KindInfo
	inboxKindReceipt = inbox.KindReceipt

	InboxModeOff   = inbox.ModeOff
	InboxModeLazy  = inbox.ModeLazy
	InboxModeForce = inbox.ModeForce
	InboxModeQueue = inbox.ModeQueue

	inboxPollInterval = inbox.PollInterval
)

var (
	parseInboxFilename      = inbox.ParseFilename
	projectSlug             = inbox.ProjectSlug
	parseInboxFrontmatter   = inbox.ParseFrontmatter
	inboxStripQuotes        = inbox.StripQuotes
	inboxBody               = inbox.Body
	parseProjectRef         = inbox.ParseProjectRef
	resolveKnownProject     = inbox.ResolveKnownProject
	resolveProjectRefPath   = inbox.ResolveProjectRefPath
	canonicalProjectForPath = inbox.CanonicalProjectForPath
	validateInboxMessage    = inbox.Validate
	inboxTransitionChecks   = inbox.TransitionChecks
	inboxOverdue            = inbox.Overdue
	inboxHasDeny            = inbox.HasDeny
	inboxJoinMessages       = inbox.JoinMessages
	inboxMaybeInboxPath     = inbox.MaybeInboxPath
	resolvePathBestEffort   = inbox.ResolvePathBestEffort
	inboxOwnerForPath       = inbox.OwnerForPath
	inboxKnownProjects      = inbox.KnownProjects
	inboxWriterProject      = inbox.WriterProject
	validInboxMode          = inbox.ValidMode
	effectiveInboxMode      = inbox.EffectiveMode
	inboxStatePath          = inbox.StatePath
	loadInboxWatchState     = inbox.LoadWatchState
	saveInboxWatchState     = inbox.SaveWatchState
	inboxPendingRequests    = inbox.PendingRequests
	inboxMessageTitle       = inbox.MessageTitle
	inboxFileNames          = inbox.FileNames
	inboxPrompt             = inbox.Prompt
	inboxSummaryLine        = inbox.SummaryLine
	inboxLazyLine           = inbox.LazyLine
	inboxLazyMarkerPath     = inbox.LazyMarkerPath
	inboxLazyShouldInject   = inbox.LazyShouldInject
)

func init() {
	// Пакет не импортирует main — debug-логгер приходит швом.
	inbox.DebugLog = logDebug
}
