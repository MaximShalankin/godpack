// Package keyedlocks — единый helper пер-ключевых мьютексов (
// Р2.6, вынесен в пакет в Р1.1): вместо размножающихся «ферм»
// sync.Map→*sync.Mutex. Каждый владелец (sendLocks в tmuxx,
// automationRunLocks в automation) держит СВОЙ экземпляр — ключевые
// пространства не пересекаются.
package keyedlocks

import "sync"

// Locks — фабрика мьютексов по ключу: одноимённые ключи сериализуются,
// разные — идут параллельно. LoadOrStore делает получение идемпотентным.
type Locks struct {
	mus sync.Map // key -> *sync.Mutex
}

// Mutex возвращает (создавая при первом обращении) мьютекс ключа.
func (l *Locks) Mutex(key string) *sync.Mutex {
	m, _ := l.mus.LoadOrStore(key, &sync.Mutex{})
	return m.(*sync.Mutex)
}
