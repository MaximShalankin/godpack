# Как добавить новый harness (agent-CLI) в godpack

godpack = multiharness management: tmux-транспорт + CLI-агент. Ядро оперирует контрактом `internal/harness`; вся специфика агента
живёт в `internal/harness/<name>/`. Этот playbook — по двум живым
реализациям: **claudecode** (tmux-pane + хуки + файловые транскрипты) и
**opencode** (server + REST + SSE).

## 0. Ярусы интеграции (T0/T1/T2)

| Ярус | Что даёт | Зависит от |
|---|---|---|
| **T0 транспорт** | сессия существует, ввод доходит, ответ читаем | универсально |
| **T1 жизненный цикл** | start/stop/interrupt, детект готовности, восстановление после рестартов | per-harness quirks |
| **T2 наблюдаемость** | события → event log → фида/web/Telegram, метрики токенов | что экспонирует агент (хуки/API/SSE/логи) |

Минимум для продакшен-интеграции godpack — T1+T2: без наблюдаемости
сессия «глухая» (ответы не доезжают в Telegram).

## 1. Контракт (internal/harness/types.go)

```go
Harness: Name() / Detect() / Health() / TranscriptDir(projectPath)
Session: Start() / Send(text) / Stop() / Interrupt() /
         TranscriptSource() / ContextInfo()
```

- `Detect` — путь к бинарю (`exec.LookPath`), "" = не установлен.
- `TranscriptDir`/`TranscriptSource` — для файловых транскриптов; у
  server-агентов "" (транскрипт через API) — см. opencode.
- События — НЕ часть интерфейса: ядро читает event log (Subscribe,
  Р4.3). Источник событий harness'а (хуки, SSE, поллинг) пишет туда же.

## 1.1. Generic CLI (T0/T1)

Один профиль в конфиге запускает любой TUI-CLI в tmux:

```json
"harness": {
  "generic": {
    "bin": "codex",
    "args": ["--oss", "-m", "qwen3:4b-instruct-2507-q4_K_M"],
    "ready_regex": "Ctrl\\+T transcript",
    "startup_regex": "Press Enter to continue",
    "startup_keys": ["Enter"],
    "transcript_dir": "~/.codex/sessions"
  }
}
```

Создать сессию: `/new gen:<name>` в Telegram или
`godpack start <name> <workdir> "<prompt>" generic`. Что умеет:

- запуск `bin args` в workdir, ожидание `ready_regex` (таймаут 30 с);
- закрытие стартового диалога (`startup_regex` → `startup_keys`);
- отправка текста тем же tmux-путём, что Claude (bracketed paste);
- `/screen` — последние 40 строк панели в чат;
- doctor-проверка профиля (bin + regex), если `harness.generic.bin` задан.

Чего нет: хуков, event log, permissions, транскриптов, метрик и
автоматических ответов в Telegram. Это честный generic beta: ответы
смотри через `/screen`. Первый пример — Codex в OSS-режиме с локальной
Ollama-моделью (multi-backend без внешнего логина).

**Instance-дети на generic (п4).** Автоматизация
`type=instance` умеет явные ручки `action.backend` (фолбэк — backend
parent'а) и `action.harness`: `generic` — ребёнок стартует generic-CLI
в своей панели (готовность — по `ready_regex`, bootstrap доезжает в
панель), `opencode` для instance-детей пока не поддерживается
(server-режим без панели). Ограничение честно: non-claude ребёнок —
T0/T1 без хуков/eventlog, merge/QA-механика parent'а рассчитана на
Claude-панели, поэтому такой ребёнок помечается в bootstrap-промпте
«наблюдение через /screen».

## 2. Два эталона

### claudecode: pane + hooks (agent без сервера)

- **T1**: tmux-pane с `godpack run` (exec claude + settings-инъекция
  бэкендов); готовность — детект промпта в pane; trust-диалоги гасятся
  `MarkTrusted` (~/.claude.json) — иначе сессия мертва с рождения.
- **T2**: Claude Code хуки (Stop/PreToolUse/…) — one-shot процессы
  `godpack hook*` на каждое событие; пишут в event log, шлют в Telegram.
  Транскрипт — JSONL в ~/.claude/projects/<enc>/ (гонки чтения во время
  Stop, см. waitFreshFinalMessage).
- Ловушки: транскрипт пишется ПОСЛЕ Stop-хука (retry+ts-guard); stdin
  глотается диалогами; kill-and-wait перед пересозданием pane.

### opencode: server + REST + SSE (агент с API)

- **T1**: `opencode serve --port 0` на проект (реестр по workdir, порт из
  строки listening, health-poll); adopt по сохранённому порту после
  рестарта listener'а (сироты не плодятся); Stop = kill процесса;
  Interrupt = POST /session/{id}/abort. Trust-диалогов нет вообще.
- **T2**: SSE `GET /event` (session.idle = «Stop», message.part.delta =
  стриминг) → мост в event log (`cmd/godpack/opencode_bridge.go`);
  транскрипт и токены — GET /session/{id}/message. Сессия переживает
  рестарт сервера (SQLite) — AgentSessionID в конфиге.
- Ловушки: сервер привязан к cwd (по серверу на проект); ответ может
  прийти до поднятия моста → сверка пропущенных при старте моста
  (дедуп-затравка из eventlog); дедуп session.idle.

## 3. Чек-лист «harness X» (порядок работ)

1. **Spike руками** (не по докам): как стартует (TUI/CLI/server?), есть
   ли API/события, где сессии/транскрипты, как прервать, есть ли
   trust/onboarding-диалоги, как выбрать модель/бэкенд. Отчёт — в тикет
   (как §8). Проверить живьём: создать сессию → промпт →
   ответ → прерывание.
2. **Пакет** `internal/harness/<x>/`: клиент/процесс-менеджер +
   `Harness` + `Session` (compile-time: `var _ harness.Session = …`).
   Тесты на фейке (httptest/fake-exec), live-тест за env-флагом.
   Lint-карта: `scripts/lint_imports.sh` → `harness/<x>) echo "harness …"`.
3. **События → event log**: источник (hooks/SSE/poll) с emit-швом; в
   ядре — маппинг в типы (user/assistant_message/system), busy-маркеры
   для фиды (automation.MarkBusy/ClearBusy), дедуп.
4. **Вайринг ядра** (cmd/godpack): ветки по `SessionInfo.Harness` в
   deliverUserText / stopSession / start*; создание (`/new x:<name>`
   префикс или флаг CLI); восстановление после рестарта listener'а.
5. **Acceptance**: живой цикл Telegram → ответ в топике; веб UI
   (таймлайн из event log бесплатен); деплой через scripts/deploy.sh.

## 4. Типовые ловушки (по bug-истории)

- **Trust/onboarding-диалог** при первом запуске в новой папке —
  сессия мертва с рождения, ввод уходит в шелл. Лечить
  заранее (конфиг/флаг), не реагировать постфактум.
- **Транскрипт/событие отстаёт от сигнала завершения** (Stop-хук раньше
  записи) — retry с свежестью по timestamp'ам.
- **Гонка kill→recreate** процесса/pane — kill-and-wait.
- **Сироты после рестарта listener'а** — adopt по сохранённому порту/
  pid, иначе процессы плодятся.
- **Дубли ответов** — дедуп по последнему отправленному (eventlog —
  источник истины, in-memory кэш только ускоритель).
- **Ответ до поднятия моста** — сверка при старте моста.

## 5. Кандидаты (GODPACK)

Codex · Aider · Amp · OpenCode ✅ · OpenHands · Gemini CLI · Goose ·
DeepSeek harness · Pi · Kilo Code · Kiro CLI. Не-терминальные агенты
(OpenHands-подобные) — режим адаптера (headless/API) вместо pane.

## 6. Enforcement-матрица политик

Политики godpack действуют НЕ везде одинаково: точка enforcement зависит
от harness'а сессии. Эта матрица — единственный источник правды «что где
применяется» (решения владельца 2026-11-26). **Док-гейт:** тикет, который
обещает enforcement вне этих ячеек (например, tool policy на OpenCode),
обязан сначала добавить соответствующий код и обновить матрицу — ссылка
на hook-механику для harness'а без hook-слоя недопустима.

| Политика | claudecode | opencode | generic (T0/T1) | proxy-gateway |
|---|---|---|---|---|
| Tool policy MCP-tools | ✅ PreToolUse-пайплайн (`tool_gate.go`): deny = exit 2 с причиной агенту, warn → топик (если есть) + аудит; работает без топика | ❌ не покрыто | ❌ | ❌ (полный L7 — отдельная L-задача) |
| Бюджеты токенов | ⚠️ post-hoc: usage-воркер → `internal/budget` → warn / degrade через /backend (196A); жёсткий block — 196B, ПАРК | ❌ расход не считается (usage = Claude-транскрипты; в /tokens — сноска) | ❌ | ❌ gateway-счётчики — 196B (парк); direct-режим минует шлюз |
| Inbox-гейт | ✅ PreToolUse (`inbox_gate.go`) | ❌ | ❌ | n/a |
| Vault-гейт | ✅ PreToolUse deny/warn + PostToolUse-реиндекс (`vault_gate.go`) | ❌ | ❌ | n/a |
| Tickets-гейт | ✅ PreToolUse (`tickets_gate.go`) | ❌ | ❌ | n/a |
| Instance-zone | ✅ PreToolUse (`instance_zone.go`) + merge-гард (`cmd_instance.go` → git-hook `pre-merge-commit`) | ❌ | ❌ | n/a |

### Границы enforcement

- **Без топика**: deny-вердикты исполняются и без
  Telegram-топика — exit 2, причина уходит агенту; warn пишется в аудит,
  уведомление — только если топик есть. «Нет топика» ≠ «нет
  enforcement».
- **resolve=miss**: если сессия не резолвится
  по pane/cwd (симлинк, смена path, docker-mount), политики ПРОЕКТА
  применяются через cwd-fallback `policyProjectForCwd`
  (`internal/harness/claudecode/hooks/resolve.go`) — и для PreToolUse
  (deny возможен), и для PostToolUse (inbox-переходы/напоминание о
  квитанции + vault-реиндекс). Когда cwd вне всех проектов реестра,
  enforcement не применялся — след фиксируется аудитом `resolve=miss`
  (пишется для обоих событий: Post может промахнуться независимо от Pre).
  Fallback — policy-only: топик и маршрутизация событий при этом не
  подменяются, notice'ы без топика молча пропадают (их след — в аудите).
- **OpenCode — честно «не покрыто»**: hook-слоя нет
  (`internal/harness/opencode/client.go:5-7`), поэтому ВСЕ hook-гейты к
  OpenCode-сессиям не применяются. Адаптер на SSE/REST сознательно НЕ
  написан — до появления реальных OpenCode-сессий в контуре (решение
  владельца 2026-11-26). Расход OpenCode не попадает в usage и /tokens.
- **Generic CLI** — то же по контракту (T0/T1): нет хуков,
  event log и транскриптов → гейты и usage-учёт не действуют.

Порядок гейтов в PreToolUse-пайплайне claudecode:
tool policy → instance-zone → inbox → tickets → vault
(`internal/harness/claudecode/hooks/pretool_pipeline.go`).
