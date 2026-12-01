# godpack

**Один интерфейс. Много кодовых агентов.**

godpack — локальный self-hosted пульт для CLI-агентов. Он держит агентов в
постоянных tmux-сессиях, позволяет управлять ими из Telegram-топиков или из
локального web UI, даёт долговременную память проекта и позволяет одному
агенту порождать изолированные подсессии в git-worktree, которые родитель
ревьюит и мержит.

[![Go](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat&logo=go)](https://go.dev)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Status](https://img.shields.io/badge/status-v0.1.0%20pre--release-orange.svg)](#статус)

> **Статус:** pre-release. Первый публичный релиз (v0.1.0) запланирован на
> **30.11.2026**. Матрица ниже — то, что обещает v0.1; всё остальное —
> roadmap.

## Зачем godpack

- **Один интерфейс для многих агентов.** Claude Code и OpenCode — first-class
  уже сейчас; любой TUI-CLI можно запустить через generic tmux-адаптер.
  Остальные first-class адаптеры — в roadmap.
- **Управление с телефона.** Каждая сессия может быть Telegram-топиком:
  прислали сообщение — получили ответ, пришло уведомление о завершении
  долгой задачи.
- **Параллельная работа без конфликтов.** `instance new` создаёт git-worktree
  и ветку, запускает там агента, а родительская сессия ревьюит и мержит
  результат — с QA-гейтом и импортом знаний.
- **Память шире окна чата.** Заметки vault, тикеты, журнал событий,
  транскрипты и опциональная RAG/MCP-индексация сохраняют контекст между
  сессиями и harness'ами.
- **Наблюдаемость.** Метрики сессий, счётчики токенов/контекста, read-only
  журнал событий и локальный web UI.
- **Локально по умолчанию.** Web UI слушает `127.0.0.1`, Telegram-бот — ваш,
  телеметрии нет.

## Что входит в v0.1

| Область | Статус | Что работает |
|---|---|---|
| **Harness'ы** | Claude Code **stable**, OpenCode **beta**, generic tmux **beta** | Запуск, ввод, определение готовности, хуки/события, транскрипты и метрики (Claude Code); server-режим с SSE (OpenCode); send/wait/screen (generic) |
| **Backend'ы** | stable | Любой Anthropic-совместимый API или локальный сервер как именованный backend в конфиге; `/backend` для переключения |
| **Telegram** | stable | Топик на сессию, текст и one-shot запросы, фото/файлы/видео, кнопки `AskUserQuestion`, уведомления |
| **Web UI** | stable (localhost) | Обзор, сессии, инспектор, настройки, расписание, аддоны, подробные метрики |
| **Sub-harness** | stable | Worktree-экземпляры, write/read-claims, QA-гейт, merge review родителем, импорт vault/tickets, reconcile |
| **Inbox** | stable | Протокол harness↔harness между проектами: `request` / `info` / `receipt`, статусы, архив |
| **Память** | stable | Заметки vault со схемой, тикеты, `STATE.md`, журнал событий, транскрипты; опциональная интеграция `vault-agents` (RAG/MCP/KG) |
| **Контроль токенов** | MVP | Метрики токенов/контекста по сессии в web UI и статус-фиде |
| **Платформы** | macOS **stable**, Linux **stable**, WSL2 **supported** | Нативный Windows — backlog: модель сессий godpack построена на tmux |

Любой CLI можно *запустить* через generic-адаптер. First-class интеграции
сегодня: **Claude Code**, **OpenCode**. Остальные буквы акростиха GODPACK
(Gemini CLI, Goose, OpenHands, DeepSeek, Pi, Aider, Amp, Codex, Kilo, Kiro) —
roadmap, а не обещание v0.1.

## Скриншоты

| | |
|---|---|
| ![Обзор](docs/screenshots/overview.png) | ![Сессии](docs/screenshots/sessions.png) |
| Обзор — статус флота, маскот, метрики | Сессии — инспектор, действия, метрики |
| ![Город](docs/screenshots/city.png) | ![Тикеты](docs/screenshots/tickets.png) |
| Город — флот одним взглядом | Тикеты — канбан-доска |
| ![Пины](docs/screenshots/pins.png) | ![Сценарии](docs/screenshots/runs.png) |
| Пины — каталог и провода | Сценарии — прогоны и гейты |

Скриншоты воспроизводимы (инструмент мейнтейнера, в публичный срез
не входит): `simulator/.venv/bin/python -I
simulator/scripts/shoot_webui_screenshots.py` — scratch-listener,
демо-фикстуры, без приватных данных.

## Требования

- **macOS 13+** (stable), **Linux** (stable) или **Windows через WSL2**
- **[tmux](https://github.com/tmux/tmux) 3.x**
- **[Claude Code](https://claude.ai/claude-code)** (рекомендуется) и/или
  **OpenCode**; любой другой TUI-CLI — через generic-адаптер
- **Go 1.24+** — только для сборки из исходников
- **Telegram-бот** для удалённого интерфейса (локальный CLI работает и без
  него)
- Опционально: [`vault-agents`](https://github.com/MaximShalankin/vault-agents)
  для RAG/MCP/KG-индексации и контрактов tickets/inbox. Без него godpack
  деградирует, но работает.

## Установка

### Из исходников

```bash
git clone https://github.com/MaximShalankin/godpack.git
cd godpack
make install          # сборка, подпись на macOS, установка в ~/bin/godpack
```

Или напрямую через Go:

```bash
go install github.com/MaximShalankin/godpack/cmd/godpack@latest
```

### Проверка

```bash
godpack --version
godpack doctor
```

`godpack doctor` проверяет tmux, бинари harness'ов, конфиг, хуки, сервис и
опциональные интеграции.

### Оффлайн-установка (Linux)

Для машин без доступа в сеть есть самодостаточный бандл (бинарь godpack,
systemd user unit, нативный Claude CLI; tmux остаётся пакетом ОС):

```bash
make offline-bundle   # → out/offline/godpack-offline-<ver>-linux-{amd64,arm64}.tar.gz
tar xzf godpack-offline-*-linux-$(uname -m).tar.gz && cd godpack-offline-*
./install.sh          # сеть не нужна; в конце — godpack doctor
```

Бандл проверен e2e на чистой Ubuntu без сети
(`scripts/tests/offline-linux-stand.sh`).

> **macOS:** если бинарник убивается при запуске (exit 137), нужна подпись:
> `codesign -s - ~/bin/godpack`. `make install` подписывает ad-hoc
> автоматически. Если вы часто пересобираете и используете TCC-защищённые
> возможности, используйте стабильную signing identity, чтобы разрешения
> переживали пересборки.

## Быстрый старт — около 10 минут

### 1. Создайте Telegram-бота

Откройте [@BotFather](https://t.me/botfather), отправьте `/newbot` и сохраните
токен (`123456789:ABC...`).

### 2. Настройте godpack

```bash
godpack setup 123456789:ABC...
```

Мастер проверит токен, подключится к вашему личному чату, опционально
привяжет forum-группу с топиками, установит хуки Claude Code и поставит
фоновый сервис.

> Для топиков нужна Telegram-группа с включёнными **Topics** и бот в роли
> администратора. Привязать группу позже можно командой `godpack setgroup`.

### 3. Запустите сессию

Из Telegram:

```
/new myproject
```

Команда создаёт каталог проекта в `projects_dir`, Telegram-топик и tmux-сессию
с Claude Code.

Или из терминала:

```bash
cd ~/projects/myproject
godpack
```

`godpack` подключается к сессии для этого каталога, запуская её при
необходимости. Отцепиться — `Ctrl+b`, затем `d`; агент продолжит работать.

### 4. Опционально: локальный web UI

Включите в `~/.godpack.json`:

```json
{ "ui": { "enabled": true, "port": 8787 } }
```

Затем:

```bash
godpack ui        # откроет http://127.0.0.1:8787
```

Web UI доступен только локально и никогда не выходит за пределы `127.0.0.1`.

## Ключевые понятия

- **harness** — CLI-агент (Claude Code, OpenCode, …).
- **сессия** — один процесс harness'а в tmux, привязанный к каталогу проекта
  и, опционально, к Telegram-топику.
- **sub-harness экземпляр** — дочерняя сессия в собственном git-worktree и
  ветке (`<project>--iNNN`, `inst/iNNN`), созданная родительской сессией.
  Родитель ревьюит diff и мержит; знания можно импортировать обратно.
- **inbox** — файловый протокол между проектами: `request` → accepted →
  resolved, с квитанциями и архивом.
- **vault** — markdown-заметки со схемой, плюс тикеты и `STATE.md`.
  Опциональная RAG/MCP-индексация через `vault-agents`.
- **журнал событий / фид** — append-only JSONL на сессию; на нём работают
  web UI, консоль и метрики.

## CLI

| Команда | Описание |
|---|---|
| `godpack` | Запустить или подключиться к сессии в текущем каталоге |
| `godpack -c` | Продолжить предыдущий разговор Claude Code |
| `godpack <message>` | Отправить уведомление (если включён away-режим) |
| `godpack setup <token>` | Первичная настройка: бот, группа, хуки, сервис |
| `godpack doctor` | Диагностика зависимостей и конфигурации |
| `godpack config` | Показать или задать настройки |
| `godpack ui` | Открыть локальный web UI |
| `godpack console` | Read-only консоль оператора для статус-фида |
| `godpack listen` | Запустить Telegram-listener на переднем плане |
| `godpack instance …` | Sub-harness control plane (`new`, `list`, `claims`, `release`, `finish`, `delete`, `reconcile`, `guard`) |
| `godpack inbox send …` | Сгенерировать interproj-сообщение |
| `godpack outbox status` | Очередь и failed-сообщения Telegram |
| `godpack install` / `uninstall` | Установить или удалить хуки, скиллы и сервис |
| `godpack migrate` | Перенести legacy-состояние (`~/.tgtmux*`) в пути godpack |

## Команды Telegram

| Команда | Описание |
|---|---|
| `/new <name>` | Создать сессию и топик (или перезапустить сессию текущего топика) |
| `/backend [name]` | Показать или переключить backend модели |
| `/compact` | Сжать разговор, чтобы уменьшить контекст |
| `/context` | Показать использование контекстного окна |
| `/last` | Переотправить последний ответ ассистента |
| `/esc`, `/enter` | Отправить Escape или Enter в tmux-сессию |
| `/photo <path> [caption]` | Отправить изображение с машины |
| `/file <path> [caption]` | Отправить любой файл до 50 МБ (MP4/MOV — инлайн) |
| `/instance …` | `create`, `list`, `claims`, `merge`, `finish`, `delete`, `reconcile`, `release`, `qa`, `harvest` |
| `/inbox off\|lazy\|force\|queue` | Реакция сессии на новые входящие inbox |
| `/schedule …` | Автоматизации по расписанию |
| `/interp on\|off` | LLM-интерпретация действий агента |
| `/stats` | Системная статистика |
| `/toggle` | Включить или выключить исходящие сообщения Telegram |
| `/help` | Сгенерированный список всех команд |

`/help` — авторитетный список, генерируемый из реестра. В личном чате любой
текст запускает one-shot запрос к агенту.

## Sub-harness за 30 секунд

```bash
# Из родительской сессии или из Telegram:
/instance create parser --zone src/parser

# Ребёнок работает в своём worktree (ветка inst/i001) и отчитывается.
/instance list
/instance claims

# Родитель ревьюит diff и решает:
/instance merge parser--i001

# После мержа экземпляр закрывается, знания импортируются:
/instance finish parser--i001 --import vault,tickets
```

Родитель получает merge-review prompt с контекстом diff и решает, что делать:
мержить, cherry-pick или отказаться. Автоматический мерж — opt-in (`--auto`
или `instance.merge_mode = "auto"`).

## Inbox: harness ↔ harness

```bash
godpack inbox send \
  --to analytics \
  --kind request \
  --title "Перезапустить бенчмарк на новом корпусе" \
  --body "Токенизатор изменился; результаты в 50_Results устарели."
```

Получатель находит сообщение в `inbox/`, выполняет задачу и пишет квитанцию в
свой `inbox/archive/`. Хуки следят за протоколом: имена файлов, slug'и,
статусы и квитанции валидируются. Сам контракт принадлежит проекту
`vault-agents`.

## Слои памяти

| Слой | Где | Область |
|---|---|---|
| Заметки vault | `vault/10_Notes`, `50_Results`, `60_Insights` | Проект |
| Тикеты и состояние | `tickets/`, `vault/00_System/STATE.md` | Проект |
| Журнал событий | `~/.godpack-logs/events/*.jsonl` | Сессия |
| Транскрипты | Зависит от harness'а | Сессия |
| RAG / MCP / KG (опционально) | `vault-agents` | Проект |

Sub-harness экземпляры наследуют vault проекта; их собственные заметки
импортируются обратно в родителя при завершении экземпляра.

## Конфигурация

Конфиг лежит в `~/.godpack.json` с правами `0600`. Минимальный пример:

```json
{
  "bot_token": "123456789:ABC...",
  "chat_id": 123456789,
  "group_id": -1001234567890,
  "projects_dir": "~/projects",
  "default_backend": "anthropic",
  "backends": {
    "anthropic": { "ANTHROPIC_API_KEY": "sk-..." },
    "local": {
      "ANTHROPIC_BASE_URL": "http://127.0.0.1:8000",
      "ANTHROPIC_AUTH_TOKEN": "local"
    }
  },
  "ui": { "enabled": false, "port": 8787 },
  "instance": { "mode": "open", "merge_mode": "parent" }
}
```

| Поле | Описание |
|---|---|
| `bot_token` | Токен Telegram-бота |
| `chat_id` | Ваш Telegram user ID; единственный чат, которому бот отвечает |
| `group_id` | Forum-группа с топиками для сессий |
| `sessions` | Реестр сессий: топик, путь, backend, harness |
| `projects_dir` | Базовый каталог для `/new` (по умолчанию `~`) |
| `backends` | Именованные Anthropic-совместимые backend'ы (карты env-переменных) |
| `ui` | Локальный web UI: `enabled`, `port` |
| `instance` | Режим sub-harness, QA-команда, merge-политика, cross-session-политика |
| `interpreter` | Опциональная локальная LLM-интерпретация hook-событий |
| `automations` | Агентские запуски по расписанию (`/schedule`) |

Если вы переезжаете со старого имени, `godpack migrate` переносит состояние
`~/.tgtmux*` в пути godpack.

## Как это работает

```
 Telegram-топики ──┐
                   ├──▶ godpack listen ──▶ tmux-сессия ──▶ harness CLI
 Web UI (127.0.0.1)┘          │                  │
                              │                  ├── хуки ──▶ журнал / метрики
                              │                  └── файлы ──▶ telegram_out/
                              └── реестр сессий (~/.godpack.json)
```

1. `godpack listen` работает фоновым сервисом и опрашивает Telegram.
2. Сообщение в топике маршрутизируется в tmux-pane этой сессии.
3. Harness работает внутри tmux; его хуки пишут события в журнал и отправляют
   ответы, вопросы и файлы обратно в топик.
4. К той же сессии можно подключиться из терминала командой `godpack`.
5. Web UI читает журнал событий и реестр сессий; в интернет он не ходит.

## Платформы

| Платформа | v0.1 |
|---|---|
| macOS | **stable** — launchd-сервис, подпись кода |
| Linux | **stable** — systemd user unit, оффлайн-бандл (`make offline-bundle`, e2e на чистой Ubuntu без сети) |
| Windows через WSL2 | **supported** — Linux-бинарь внутри WSL; web UI через localhost forwarding |
| Windows native | backlog — нужен session-backend без tmux |

## Приватность и безопасность

- **Локально по умолчанию.** Внешних серверов, аналитики и телеметрии нет.
  Web UI слушает только `127.0.0.1`.
- **Ваши каналы.** Бот принимает сообщения только из настроенного `chat_id`.
  Конфиг создаётся с правами `0600`.
- **Исходящий трафик.** Только Telegram (ваш бот) и то, с чем общается ваш
  harness (настроенный провайдер модели).
- **Хуки и гейты.** Pre/PostToolUse-хуки следят за протоколами inbox, vault и
  тикетов и могут предупреждать или запрещать вызовы инструментов.
- **Разрешения.** `AskUserQuestion` и permission-запросы приходят в Telegram
  с кнопками; ответы возвращаются в сессию. Часть автоматизаций использует
  `--dangerously-skip-permissions` — понимайте, что это значит, прежде чем
  включать их.

Модель доверия web UI — [docs/webui-security.md](docs/webui-security.md).
О найденной уязвимости сообщайте приватно — порядок описан в
[SECURITY.md](SECURITY.md).

## Диагностика

**Сначала запустите диагностику:**

```bash
godpack doctor
```

| Симптом | Что проверить |
|---|---|
| Бот не отвечает | `ps aux \| grep "godpack listen"`; `~/.godpack.log`; токен в `~/.godpack.json` |
| Сессия не стартует | `which tmux`, `which claude`, `godpack doctor` |
| Сообщения не доходят до агента | Правильный ли топик? Реестр сессий; `/new` для перезапуска |
| Файлы не доставляются | `godpack outbox status` — очередь и failed с причинами |
| Бинарник убивается на macOS | `codesign -s - ~/bin/godpack` |
| Legacy-конфиг | `godpack migrate --dry-run` |

## Документация

- [Модульная поставка: core + репо аддонов/рецептов](docs/delivery.md)

- [Как добавить harness-адаптер](docs/harness.md)
- [Контракт sub-harness экземпляра](docs/instance-contract.md)
- [Модель безопасности web UI](docs/webui-security.md)
- [Аддоны](docs/addons.md)
- [Golden recipes](docs/golden-recipes.md)
- [Status feed v1](docs/status-feed-v1.md)
- [Записи фида](docs/feed-recordings.md)

## Участие

Контрибуции приветствуются. Начните с [CONTRIBUTING.md](CONTRIBUTING.md); участвуя,
вы соглашаетесь с [Кодексом поведения](CODE_OF_CONDUCT.md). Перед pull request'ом
прогоните локальный гейт:

```bash
./scripts/check.sh
```

Он проверяет форматирование, vet, импорты, сборку и тесты. Для существенных
изменений сначала откройте issue, чтобы согласовать подход.

## Лицензия

[MIT](LICENSE) © Godpack Authors
