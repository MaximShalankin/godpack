package main

// keyed_locks.go (шим с Р1.1): helper переехал в
// internal/keyedlocks. Каждый владелец (sendLocks в tmuxx,
// automationRunLocks в automation) держит СВОЙ экземпляр.
//
// sessionMetricsStore (session_metrics.go) фермой не является: это стор
// данных, где каждая запись (*metricsEntry) сама владеет своим mu —
// паттерн «владеющей структуры» уже соблюдён.

import "github.com/MaximShalankin/godpack/internal/keyedlocks"

type keyedLocks = keyedlocks.Locks
