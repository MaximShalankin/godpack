package main

// Шим-слой над internal/interp: конфиг-дефолты и триггеры,
// очередь, накопление статистики, JSONL-аналитика и клиент ollama живут в
// пакете; воркер, keep-alive и отправка сообщений (currentConfig/
// sendMessage/appendSessionEvent) остаются в main до волн hooks/actions.

import "github.com/MaximShalankin/godpack/internal/interp"

type (
	interpItem       = interp.Item
	interpStats      = interp.Stats
	interpStatRecord = interp.StatRecord
)

const (
	interpQueuePath        = interp.QueuePath
	interpQueueBusy        = interp.QueueBusyPath
	interpStaleAfter       = interp.StaleAfter
	interpLogRetentionDays = interp.LogRetentionDays
	interpPayloadMaxLen    = interp.PayloadMaxLen
	interpPromptID         = interp.PromptID
)

var (
	effectiveInterpreterConfig = interp.EffectiveConfig
	interpTriggerForItem       = interp.TriggerForItem
	interpTriggerEnabled       = interp.TriggerEnabled
	interpreterWarnings        = interp.Warnings
	enqueueInterp              = interp.Enqueue
	drainInterpQueue           = interp.Drain
	interpLogDir               = interp.LogDir
	appendInterpStatTo         = interp.AppendStatTo
	cleanupInterpLogs          = interp.CleanupLogs
	interpNoteFile             = interp.NoteFile
	prependInterpNote          = interp.PrependNote
	interpretHook              = interp.Interpret
)
