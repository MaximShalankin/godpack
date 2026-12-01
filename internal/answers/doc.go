// Package answers — единый контракт решений (/ P1c, эпик
// multi-chat): объект вопроса/ответа {kind, object_id,
// choice, actor, transport, message_ref}, kind ∈
// permission|ask|gate|park|schedule.
//
// Один resolver на все каналы: TG-колбэки, web-маршруты и текстовые
// fallback'и сходятся сюда; first-answer-wins, stale-повторы и
// cross-channel close — семантика internal/permissions/pending,
// обобщённая с permission на все kind. object_id — opaque 14 байт,
// без имени сессии.
//
// Сторы telegram.QuestionData/MultiSelectState ликвидируются в пользу
// этого пакета; форматы TG callback data меняются только аддитивно
// (старые карточки деградируют в graceful stale).
package answers
