package main

// Шим-слой над internal/automation: состояние, чистые
// due-check'и, warn-only валидация, busy-маркер, карточки/правки расписания и
// JSON-импорт живут в пакете; тик воркера, действия (spawn/inject/headless) и
// уведомления остаются в main (currentConfig/sendNotify/withConfigUpdate).

import "github.com/MaximShalankin/godpack/internal/automation"

const (
	defaultHeadlessMaxTurns = automation.DefaultHeadlessMaxTurns

	automationOutcomeExecuted     = automation.OutcomeExecuted
	automationOutcomeSkippedLate  = automation.OutcomeSkippedLate
	automationOutcomeSkippedPeak  = automation.OutcomeSkippedPeak
	automationOutcomeDeferredBusy = automation.OutcomeDeferredBusy
	automationOutcomeDeferredPeak = automation.OutcomeDeferredPeak
	automationOutcomeError        = automation.OutcomeError
)

var (
	loadAutomationState    = automation.LoadState
	saveAutomationState    = automation.SaveState
	maxLate                = automation.MaxLate
	automationDueNow       = automation.DueNow
	automationMissedWindow = automation.MissedWindow

	busyMarkerPath           = automation.BusyMarkerPath
	markSessionBusy          = automation.MarkBusy
	touchSessionBusyIfExists = automation.TouchBusyIfExists
	clearSessionBusy         = automation.ClearBusy
	isClaudeBusy             = automation.IsBusy
	paneHasDraft             = automation.PaneHasDraft

	findAutomation           = automation.Find
	parseAutomationsJSON     = automation.ParseJSON
	scheduleEditAutomation   = automation.EditField
	nextAutomationRun        = automation.NextRun
	formatAutomationSchedule = automation.FormatSchedule
	formatAutomationCard     = automation.FormatCard
)
