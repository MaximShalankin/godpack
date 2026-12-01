// Package transport — транспорт-нейтральная нормализация входящих
// сообщений (/ P1b, эпик multi-chat).
//
// Контракт заморожен parent'ом (tickets/.md):
//
// - Message — единая модель входящего: транспорт, адрес ChannelRef
// , отправитель-строка, kind (text|attachment|callback),
// текст, колбэк, вложения.
// - Dispatcher — один на все транспорты: self-filter → policy-гейт
// (config.ResolvePrincipal, вердикты) → route (реестр
// команд + доставка в сессию по sessions.ByAddress) → observe-аудит.
// - TG и MM — только адаптеры; второй путь доставки запрещён
// , telegram-импортов вне шва нет.
//
// Типы Message/Attachment/Callback и dispatcher завозит реализация
// ; эта документация — якорь пакета и граница контракта.
package transport
