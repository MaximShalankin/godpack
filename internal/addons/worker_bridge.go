package addons

// Мост внешних воркеров. Advisory out.*-пины дисковых
// аддонов не имеют in-process провайдера: работу делает отдельный
// бинарник-воркер вне listener'а. Чтобы вызов панели/ядра не падал в
// «нет провайдера», core регистрирует реле-провайдер: вызов ставится в
// очередь аддона, воркер забирает её long-poll'ом
// GET /api/addons/<id>/worker/calls, а реле отвечает {queued:true}, как
// только вызов забран (или ошибкой «воркер не подключён» по таймауту).
//
// Мост fire-and-forget: результат воркер возвращает через собственный
// in.*-пин (POST /api/pins/emit/…), которым подписчики пользуют как
// состоянием. Подписка шины на out.* невозможна (только in.*), поэтому
// очередь воркера — часть HTTP-поверхности ядра, а не шины.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
)

// RelayPickupTimeout — сколько реле ждёт, пока внешний воркер заберёт
// вызов, прежде чем ответить «воркер не подключён».
const RelayPickupTimeout = 5 * time.Second

// WorkerCall — вызов, поставленный в очередь внешнему воркеру аддона.
type WorkerCall struct {
	ID       string         `json:"id"`
	Pin      string         `json:"pin"`
	Payload  map[string]any `json:"payload,omitempty"`
	Caller   string         `json:"caller,omitempty"`
	Session  string         `json:"session,omitempty"`
	Project  string         `json:"project,omitempty"`
	Enqueued time.Time      `json:"enqueued_at"`
}

// WorkerBridge — очереди вызовов по аддонам + отметки «забрано».
// Потокобезопасен; long-poll реализуется generation-каналом: Enqueue
// закрывает текущий канал ожидающих, Poll/WaitForPickup перевыставляют
// ожидание после каждой проверки состояния.
type WorkerBridge struct {
	mu     sync.Mutex
	queues map[string][]WorkerCall
	picked map[string]bool
	notify map[string]chan struct{}
	seq    int64
}

// NewWorkerBridge создаёт пустой мост.
func NewWorkerBridge() *WorkerBridge {
	return &WorkerBridge{
		queues: map[string][]WorkerCall{},
		picked: map[string]bool{},
		notify: map[string]chan struct{}{},
	}
}

// WorkerCalls — общепроцессный мост по умолчанию: его разделяют реле-
// провайдеры шины и HTTP-ручка воркера в webui.
var WorkerCalls = NewWorkerBridge()

// signal — разбудить ожидающих аддона (вызывается под mu).
func (b *WorkerBridge) signal(addonID string) {
	if ch, ok := b.notify[addonID]; ok {
		close(ch)
		delete(b.notify, addonID)
	}
}

// waitCh — канал текущего поколения ожидания (вызывается под mu).
func (b *WorkerBridge) waitCh(addonID string) chan struct{} {
	ch, ok := b.notify[addonID]
	if !ok {
		ch = make(chan struct{})
		b.notify[addonID] = ch
	}
	return ch
}

// Enqueue ставит вызов в очередь аддона и возвращает его id (генерируется,
// если не задан). Возврат id нужен реле, чтобы дождаться именно своего
// вызова.
func (b *WorkerBridge) Enqueue(addonID string, c WorkerCall) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.ID == "" {
		b.seq++
		c.ID = fmt.Sprintf("wc-%d-%d", time.Now().UnixNano(), b.seq)
	}
	if c.Enqueued.IsZero() {
		c.Enqueued = time.Now()
	}
	b.queues[addonID] = append(b.queues[addonID], c)
	// Отметки «забрано» живут только пока реле ждёт свой вызов; на всякий
	// случай ограничиваем карту (заброшенные отметки от таймаутов).
	if len(b.picked) > 4096 {
		b.picked = map[string]bool{}
	}
	b.signal(addonID)
	return c.ID
}

// Poll — long-poll воркера: забирает ВСЮ очередь аддона (вызовы
// помечаются доставленными); если очередь пуста — ждёт до wait или ctx.
// Забранные вызовы не возвращаются повторно (at-most-once: воркер
// умер с вызовом в руках — вызов потерян, как и при in-process
// провайдере с упавшим обработчиком).
func (b *WorkerBridge) Poll(addonID string, wait time.Duration, ctx context.Context) []WorkerCall {
	deadline := time.Now().Add(wait)
	for {
		b.mu.Lock()
		if q := b.queues[addonID]; len(q) > 0 {
			delete(b.queues, addonID)
			for _, c := range q {
				b.picked[c.ID] = true
			}
			// Отметка «забрано» — тоже состояние: будим реле, ждущее
			// WaitForPickup (сигнал общий с Enqueue, generation-канал).
			b.signal(addonID)
			b.mu.Unlock()
			return q
		}
		ch := b.waitCh(addonID)
		b.mu.Unlock()
		remain := time.Until(deadline)
		if remain <= 0 {
			return nil
		}
		t := time.NewTimer(remain)
		select {
		case <-ch:
			t.Stop()
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
			return nil
		}
	}
}

// WaitForPickup — ждёт, пока вызов callID заберёт воркер (ответ реле-
// провайдера). true = вызов доставлен воркеру.
func (b *WorkerBridge) WaitForPickup(addonID, callID string, timeout time.Duration, ctx context.Context) bool {
	deadline := time.Now().Add(timeout)
	for {
		b.mu.Lock()
		if b.picked[callID] {
			delete(b.picked, callID)
			b.mu.Unlock()
			return true
		}
		ch := b.waitCh(addonID)
		b.mu.Unlock()
		remain := time.Until(deadline)
		if remain <= 0 {
			return false
		}
		t := time.NewTimer(remain)
		select {
		case <-ch:
			t.Stop()
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
			return false
		}
	}
}

// Pending — сколько вызовов стоит в очереди аддона (doctor, тесты).
func (b *WorkerBridge) Pending(addonID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.queues[addonID])
}

// RelayProvider — pins.ProviderFunc для advisory out.*-пина дискового
// аддона с внешним воркером: ставит вызов в очередь и ждёт pickup.
// Ожидание ограничено RelayPickupTimeout и бюджетом самого вызова
// (дедлайн ctx шины), чтобы ответ панели не упирался в таймаут пина.
func RelayProvider(addonID string) pins.ProviderFunc {
	return func(ctx context.Context, c pins.Call) (pins.ProviderResult, error) {
		id := WorkerCalls.Enqueue(addonID, WorkerCall{
			Pin:     c.Pin,
			Payload: c.PayloadMap(),
			Caller:  c.Caller.String(),
			Session: c.Session,
			Project: c.Project,
		})
		start := time.Now()
		pickup := RelayPickupTimeout
		if dl, ok := ctx.Deadline(); ok {
			// Оставляем шине запас на оформление ответа.
			if remain := time.Until(dl) - 500*time.Millisecond; remain < pickup {
				pickup = remain
			}
		}
		if pickup > 0 && WorkerCalls.WaitForPickup(addonID, id, pickup, ctx) {
			return pins.ProviderResult{
				Provider:  addonID,
				OK:        true,
				LatencyMS: time.Since(start).Milliseconds(),
				Detail:    map[string]any{"queued": true, "call_id": id},
			}, nil
		}
		return pins.ProviderResult{}, fmt.Errorf("воркер аддона %s не подключён (вызов %s не забран)", addonID, id)
	}
}
