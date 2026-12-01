# Pins bridge: внешний мост pins → Slack/Mattermost

`scripts/pins_bridge.py` — пример внешнего моста на чистом stdlib: подписывается на входной пин через HTTP+SSE и отправляет
каждое событие как `{"text": ...}` на incoming-webhook. Показывает, что
пины — полноценный контракт для процессов на другом языке.

## Быстрый старт

```bash
# self-test (без сети): разбор SSE, шаблон, неизвестные поля
python3 scripts/pins_bridge.py --self-test

# dry-run: печатать события в stdout
python3 scripts/pins_bridge.py --pin in.agent.event --dry-run --once

# реальный webhook (Slack/Mattermost incoming webhook)
python3 scripts/pins_bridge.py \
  --pin in.agent.event \
  --webhook https://hooks.slack.com/services/XXX/YYY/ZZZ
```

Токен — `~/.godpack/api-token` (при заданном `GODPACK_HOME` —
`$GODPACK_HOME/.godpack/api-token`; или `--token-file`). База API —
`http://127.0.0.1:8787` (`--base-url`). Шаблон — `--template`, поля:
`{pin}`, `{session}`, `{project}`, `{source}`, `{event}`, `{id}`;
неизвестное поле подставляется пустым и не роняет мост.

## Generic CLI как мост пинов

Мост можно запустить как generic-harness сессию: профиль
`harness.generic` с командой моста — сессия живёт в tmux, рестартует как
обычный generic, а события приходят из пинов.

```json
{
  "harness": {
    "generic": {
      "bin": "python3",
      "args": ["/path/to/godpack/scripts/pins_bridge.py",
               "--pin", "in.agent.event",
               "--webhook", "https://hooks.example/…"]
    }
  }
}
```

Профиль generic один на конфиг (`harness.generic`, именованных профилей
нет); `pins-bridge` в `/new gen:pins-bridge` — имя сессии.

Запуск: `/new gen:pins-bridge` (или `godpack start gen:pins-bridge`).
Мост — обычный процесс в панели: `/screen` показывает его вывод, `/esc`
останавливает. Для «тихого» моста без Telegram-шума используйте
`--dry-run` или отдельный топик.

## Демо для мастер-класса

1. В одном терминале: `godpack pins watch in.agent.event`.
2. Во втором: `python3 scripts/pins_bridge.py --pin in.agent.event --dry-run`.
3. Отправьте сообщение в любую живую сессию — в `pins watch` и в мосте
   появляется `turn_end`/`tool_end`; bridge печатает строку шаблона.
4. Покажите `GET /api/pins/events?pin=in.agent.event` — тот же поток
   доступен как durable replay после переподключения.

Без сети и секретов демо воспроизводится на `--dry-run`; webhook —
опционально.

## Ограничения

- Мост односторонний (in.* → webhook). Обратный поток — через
  `POST /api/pins/call/<out.pin>` (см. `scripts/pins_client.py`) или
  отдельный аддон.
- Это пример, а не продукт: нет очереди/ретраев; при обрыве SSE мост
  переподключается, но события, пропущенные за время обрыва, добирает
  только `GET /api/pins/events` (durable replay).
- Webhook — внешний сервис: не отправляйте туда секреты и личные данные.
