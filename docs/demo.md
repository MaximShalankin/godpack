# Демо для мастер-класса (черновик)

Цель: за ~20 минут показать полный цикл — Telegram → агент →
sub-harness → review/merge → токены, плюс второй harness и web UI.

## Подготовка

```bash
cp -R examples/demo-project /tmp/godpack-demo
cd /tmp/godpack-demo
git init -q && git add . && git commit -qm "demo: seeded bug"
go test ./...        # должен упасть
```

Зарегистрировать проект и тему (пример):

```bash
godpack start godpack-demo /tmp/godpack-demo ""
```

Для второго harness — профиль Codex OSS в `~/.godpack.json`
(`harness.generic`; см. `docs/harness.md`). Демо идёт с локальной
Ollama-моделью, без внешнего логина.

## Сценарий (10 шагов)

1. **0:00–2:00. Проект и тема.** Показать тему `godpack-demo` в
   Telegram и `go test` с падением.
2. **2:00–5:00. Родитель.** В теме: «Найди причину падения тестов и
   предложи минимальную правку». Показать ответ с шапкой backend.
3. **5:00–7:00. Web UI.** Обзор: сессии, инспектор, события, метрики.
   Быстро показать city/маскот как визуализацию активности.
4. **7:00–9:00. Автоматизация/расписание.** `/schedule` — карточка
   автоматики проекта, run/on/off; объяснить область project/personal.
5. **9:00–11:00. Child.** `/instance new fix-sum` → worktree
   `godpack-demo--iNNN`, отдельная тема, ветка `inst/iNNN`.
6. **11:00–14:00. Работа child.** В теме child: починить `Sum`,
   прогнать `go test ./...`, показать зелёный тест.
7. **14:00–16:00. Merge review.** В parent: diff/резюме, решение
   merge/cherry-pick/ничего; затем `finish` и при необходимости
   import заметки.
8. **16:00–17:30. Токены.** `/tokens today` (и `7d`): строки
   project × backend, cache_read. Показать, что child учитывается.
9. **17:30–19:00. Второй harness.** `/new gen:demo-oss` → Codex OSS,
   `/screen` — ответ в панели; подчеркнуть: generic T0/T1, без хуков.
10. **19:00–20:00. H2H inbox.** Отправить `info`/`request` соседнему
    проекту, показать квитанцию/архив; закрыть демо.

## Что подчеркнуть

- Один path = одна сессия; child — отдельный worktree, не «второе имя»
  того же проекта.
- Parent review — дефолт; auto/discard — осознанный выбор.
- Generic — честный beta: транспорт/ввод/`/screen`, без метрик.
- Web UI только localhost, без телеметрии.
- Всё, что видно в Telegram, видно и в web UI (event log/фида).

## Fallback

Если сеть/Ollama подводит — replay-запись консоли и заранее
подготовленный child; сценарий не должен зависеть от одного провайдера.
