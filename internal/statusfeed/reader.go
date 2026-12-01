package statusfeed

// Читательский контракт status feed (F4, правила читателей —
// docs/status-feed-v1.md). Единая точка чтения для консоли (F5) и города
// (F7): оба рендера обязаны читать фиду через ReadSnapshot, чтобы правила
// деградации («данные устарели», «фида недоступна») жили в одном месте.

import (
	"fmt"
	"os"
	"time"
)

// Пороги возраста снимка (контракт, раздел «Правила читателей»).
const (
	// StaleAfter — снимок старше этого возраста рендерится с плашкой
	// «данные устарели (N с)» поверх последнего валидного кадра.
	StaleAfter = 30 * time.Second
	// DeadAfter — снимок старше этого возраста не рендерится вообще,
	// только плашка (writer, скорее всего, мёртв).
	DeadAfter = 5 * time.Minute
)

// ReadStatus — итог чтения фиды.
type ReadStatus int

const (
	// ReadOK — снимок валиден и свежий.
	ReadOK ReadStatus = iota
	// ReadStale — снимок валиден, но старше StaleAfter: рендерить с плашкой.
	ReadStale
	// ReadDead — снимок валиден, но старше DeadAfter: только плашка.
	ReadDead
	// ReadInvalid — файла нет, JSON битый или контракт нарушен: Snapshot
	// равен nil, рендерить нечего, показывать причину.
	ReadInvalid
)

func (s ReadStatus) String() string {
	switch s {
	case ReadOK:
		return "ok"
	case ReadStale:
		return "stale"
	case ReadDead:
		return "dead"
	case ReadInvalid:
		return "invalid"
	}
	return "unknown"
}

// ReadResult — результат ReadSnapshot.
type ReadResult struct {
	Snapshot *Snapshot // nil при ReadInvalid
	Status   ReadStatus
	Age      time.Duration // возраст generated_at (0 при ReadInvalid)
	Reason   string        // причина при ReadInvalid
	// Replay заполняется только источником записи (F8): кадр пришёл из
	// recording-файла, а не из live-фиды. ReplayEnded — запись доиграна,
	// показан последний кадр. ReplayPos — позиция в записи (с учётом speed).
	Replay      bool
	ReplayEnded bool
	ReplayPos   time.Duration
}

// ReadSnapshot читает и оценивает фиду. now — параметр (тестируемость);
// вызывающий передаёт time.Now().
//
// Рестарт listener'а этим вызовом не определяется: читатель, следящий за
// этим, сравнивает Snapshot.Writer.ListenerStartedAt с прошлым кадром сам
// (контракт — строка в отладке).
func ReadSnapshot(path string, now time.Time) ReadResult {
	data, err := os.ReadFile(path)
	if err != nil {
		return ReadResult{Status: ReadInvalid, Reason: fmt.Sprintf("фида недоступна: %v", err)}
	}
	snap, err := ValidateSnapshot(data)
	if err != nil {
		return ReadResult{Status: ReadInvalid, Reason: fmt.Sprintf("фида невалидна: %v", err)}
	}
	age := now.Sub(snap.GeneratedAt)
	if age < 0 {
		age = 0 // часы читателя спешат — не штрафуем
	}
	res := ReadResult{Snapshot: snap, Age: age}
	switch {
	case age > DeadAfter:
		res.Status = ReadDead
	case age > StaleAfter:
		res.Status = ReadStale
	default:
		res.Status = ReadOK
	}
	return res
}
