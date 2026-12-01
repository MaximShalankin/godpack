package main

// Шим-слой над internal/sessions: реестр сессий,
// резолвинг бэкендов, метрики и транскрипт-хелперы живут в пакете.
// Скаффолд проекта и startSession/startDetached остаются в main.

import "github.com/MaximShalankin/godpack/internal/sessions"

type sessionMetrics = sessions.Metrics

var (
	sessionName               = sessions.Name
	getSessionByTopic         = sessions.ByTopic
	findSession               = sessions.Find
	sessionExists             = sessions.Exists
	shortNameOf               = sessions.ShortName
	findSessionByCwd          = sessions.FindByCwd
	resolveSessionPath        = sessions.ResolvePath
	getSessionInfo            = sessions.Info
	resolveBackendEnv         = sessions.ResolveBackendEnv
	resolveBackendEnvForCwd   = sessions.ResolveBackendEnvForCwd
	describeBackend           = sessions.DescribeBackend
	encodeProjectPath         = sessions.EncodeProjectPath
	getSessionMetrics         = sessions.GetMetrics
	currentActivityFromEvents = sessions.CurrentActivityFromEvents
	listProjectTranscripts    = sessions.ListProjectTranscripts
	listProjectTranscriptsFor = sessions.ListProjectTranscriptsFor
	parseTranscriptTime       = sessions.ParseTranscriptTime
)
