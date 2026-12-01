# Как написать аддон godpack

Аддон — опциональная фича поверх ядра: панели в web UI, свои данные,
своя логика. Ядро не зависит от аддонов: выключенный аддон — 404 на его
статике и отсутствующие панели, ничего больше не ломается.

Два вида аддонов:

- **Дисковый JS-аддон** (рекомендуемый путь «для себя») — каталог в
  `~/.godpack-addons/<id>/`, подхватывается без пересборки и рестарта.
  Каталог создавайте с правами 0700, файлы 0600
  (`install -d -m 700 ~/.godpack-addons/<id>`) — runtime-каталог, как
  остальные `~/.godpack-*`.
- **Встроенный Go-аддон** — пакет в `internal/addons/<id>/`, когда нужна
  серверная логика (свои данные, фоновые воркеры). Примеры: `tickets`,
  `waves`, `instances`. (mascot/fleetclock/city/runs/esllimits вынесены
  в дисковые аддоны)

## Дисковый аддон за 5 минут

```
~/.godpack-addons/
└── hello/
    ├── manifest.json
    └── panel.js
```

`manifest.json`:

```json
{
  "title": "Hello",
  "description": "Мой первый аддон",
  "version": "1",
  "panels": [
    { "slot": "overview", "title": "Hello", "entry": "panel.js" }
  ]
}
```

- `id` не нужен: имя каталога = id аддона (`^[a-z0-9][a-z0-9-]*$`).
- `panels` — список панелей. `slot`: `overview` (карточка на странице
  «Обзор»), `page` (полноэкранная вкладка), `inspector` (секция в
  инспекторе сессии), `hero`/`brand`
  (raw-зоны без обёртки — для декора, как у маскота). `entry` — путь
  ES-модуля внутри каталога аддона.
- **Манифест v2**: `pins`, `capabilities`, `settings`:

```json
{
  "title": "Hello",
  "pins": {
    "uses": ["in.sessions.snapshot", "in.agent.event", "out.notify.text"],
    "provides": ["out.hello.respond"]
  },
  "capabilities": ["panels", "http"],
  "settings": {
    "type": "object",
    "properties": { "greeting": { "type": "string" } }
  }
}
```

  - `pins.uses` — пины, на которые аддон подписан (`in.*`) или которые
    вызывает (`out.*`); `pins.provides` — пины, которые аддон поставляет:
    `out.*` (провайдер вызовов) и, с, `in.*` — advisory-пины
    состояния внешнего воркера. Домен пина обязан совпадать с id аддона и
    не может быть зарезервированным доменом ядра. Формат id проверяется
    при загрузке манифеста, наличие в каталоге — при вайринге; дубли —
    ошибка.
  - `capabilities` — объявленные возможности (kebab-case), advisory.
    Гранты (`pins.uses/provides` + capabilities) показываются в
    настройках аддона: у встроенных — как «ядро», у дисковых — как
    «дисковый» с подтверждением при включении (advisory).
  - `settings` — JSON-схема (тот же подмножество, что у пинов); из неё
    строятся формы настроек аддона. `type` должен быть `object`.
- Рядом можно класть ассеты: `.js/.css/.png/.jpg/.svg/.json/.md` —
  отдаются по `/addons/<id>/<файл>` (только GET, только из своего
  каталога, symlink наружу = 404).

`panel.js` — ES-модуль с конвенцией:

```js
'use strict';

// mount вызывается при монтировании панели; возвращённая функция —
// cleanup (вызывается при выключении аддона): снять интервалы, отписки.
export function mount(el, api) {
  el.textContent = 'Привет!';
  const timer = setInterval(() => { /* … */ }, 5000);
  return () => clearInterval(timer);
}
```

Готово: обнови страницу web UI — панель появится. Переключатель —
Настройки → Аддоны (хранится в `~/.godpack.json` → `addons.<id>.enabled`;
по умолчанию аддон включён). Удалил каталог → аддон исчез.

## JS API панели (`api`)

| Метод | Что делает |
|---|---|
| `api.get(path)` / `api.post(path, body)` | запрос к `/api/*` ядра (токен подставляется сам) |
| `api.sessions()` | алиас `api.state('in.sessions.snapshot')`: rich-строки сессий (state, метрики, last_result…); `feed`/`now` из HTTP `/api/feed` |
| `api.selectedSession()` | sid выбранной сессии или `null` |
| `api.onSessionSelect(cb)` | подписка на смену выбора → возвращает unsubscribe |
| `api.subscribe(sid, cb, opts)` | события сессии из event log; `opts`: `{intervalMs=2000, types=[], limit=50}`; `cb(events, {lastSeq, more, gap})` → возвращает unsubscribe |
| `api.act(sid, action, args)` | вызов action (`last`, `pwd`, `context`, …) с догоном job'а до `done` → `{ok, status, messages, error, audio_url}` |
| `api.on(pin, cb, opts)` | подписка на входной пин через `GET /api/pins/stream` (SSE поверх fetch, токен в заголовке); `cb(data, {type, id})`, `type`: `ready`/`snapshot`/`delta`/`event`/`gap`; переподключение с backoff; → unsubscribe |
| `api.call(pin, payload)` | вызов выходного пина (`POST /api/pins/call/<pin>`) → результат шины `{ok, results, error…}` |
| `api.state(pin, cb?)` | снимок state-пина: без `cb` — Promise с первым `snapshot` (таймаут 5 с); с `cb` — живая подписка на `snapshot`/`delta` → unsubscribe. `cb`/Promise получают **payload** события (конверт шины разворачивается: `snap.sessions`, а не `ev.payload.sessions`) |
| `api.settings(id)` | `{schema, values}` — схема из манифеста и сохранённые значения |
| `api.settings(id, values)` | сохранить значения (валидация схемой на сервере) → `{ok, values}` |

Правила хорошего тона:

- **Не `innerHTML` для чужих данных** (события, тексты ответов) —
  строй DOM через `createElement`/`textContent` (модель безопасности —
  docs/webui-security.md).
- Всегда возвращай cleanup: `clearInterval`, unsubscribe — иначе
  выключение аддона оставит тикающие таймеры.
- Панель живёт внутри карточки ядра (слоты overview/inspector) — стили
  ядра доступны (`tiny`, `muted`, `small`, `btn`, …), свои — inline
  или через `.css`-файл аддона (`<link>` создать нельзя — CSP
  `style-src 'self' 'unsafe-inline'` разрешает inline-стили и `<style>`).
- Помни про `document.hidden` при тяжёлом polling (встроенный
  `api.subscribe` уже встаёт на паузу).
- Данные ядра предпочитай пинам: `api.state('in.sessions.snapshot', cb)`
  вместо HTTP-поллинга — шина сама присылает `snapshot`/`delta`, а
  переподключение и токен берёт на себя `api.on`.
- Подписки панелей мультиплексируются: несколько `api.on`/`api.state`
  на один пин делят одно SSE-соединение — браузерный лимит
  6 соединений на хост не выбирается.
- **Пины — сигналы, не read-API**:
  `in.sessions.snapshot` несёт индекс флота (state, метрики,
  current_activity, preview) и объявлен UI-projection (beta); путь
  сессии в пин не отдаётся, rich-строки строятся только при внешних
  подписчиках. Полные данные (карточка сессии, доска инстансов/тикетов)
  — HTTP-ручки ядра (`/api/sessions/<sid>`, `/api/instances`, …) по
  требованию.
- **Лёгкий первый кадр:** пока подписчиков нет, снапшот эмитится
  лёгким индексом (session/topic_id/state/since/backend/peak). Если
  `api.state` без cb подключился сразу после такого тика, он вернёт
  лёгкий кадр; rich (с метриками/preview) придёт следующим тиком writer'а
  (≤5 с). Для живой rich-формы подписывайся с cb.

## Отладка

- Панель не появилась → консоль браузера: ошибка `import()` видна там;
  для слотов overview/inspector дублируется текстом в панели.
- Аддон не в списке → `curl -H "X-Godpack-Token: …" localhost:8080/api/addons`;
  причина отказа — в `~/.godpack.log` (`.godpack-addons/<id>: rejected: …`).
- Манифест битый/перекрывает встроенный id → аддон молча пропускается
  (лог выше), ядро не затрагивается.

## Встроенный Go-аддон (когда JS недостаточно)

Если аддону нужна серверная часть (свои данные, фоновая работа):

1. Пакет `internal/addons/<id>/`: `init()` вызывает
   `addons.Register(manifest)` + `addons.RegisterHandler(ID, handler)`
   (handler получает путь относительно корня аддона).
2. Blank-import в `cmd/godpack/webui_shim.go` + строка в
   `scripts/lint_imports.sh` (`addons/<id>) echo "addons" ;;`).
3. Ассеты — `//go:embed assets` внутри пакета.
4. **Фоновый воркер и свои пины**: из того же `init()` —
   `addons.RegisterPins(id, дескрипторы)` (домен пина = id аддона),
   `addons.RegisterOutProvider(id, pin, providerID, fn)` для out-пинов
   (провайдер обязан существовать при сборке шины — контракт каталога;
   маршрутизируйте вызовы в живой воркер) и `addons.RegisterWorker(id,
   fn)` — слушатель стартует их в `startBackgroundWorkers`. Воркер сам
   проверяет `addons.<id>.enabled` на каждом цикле (хот-тоггл).

Полный пример встроенного аддона — `internal/addons/tickets/` (канбан:
панель слота page + авторазметка бесшапочных тикетов). Контрольный аддон
механизма fleetclock (панель «Флот-часы» в обзоре + «Пульс сессии» в
инспекторе с subscribe/act) вынесен в дисковый. Пример
Go-движка в ядре с дисковой панелью —
`internal/addons/waves/` (панель вынесена в дисковый аддон,
анализ транскрипта остаётся в core). Пример фонового сбора данных вне
ядра — внешний Go-воркер esllimits (раздел ниже, docs/esllimits.md).

## Установка из git

Аддоны и рецепто-паки ставятся из git-репозиториев одной командой. Ядро не
создаёт своих хранилищ токенов: аутентификация — на пользователе (SSH-ключ
или credential helper). Для HTTP(S)-URL env `GODPACK_GIT_TOKEN=<token>`
подставляется как `https://<token>@host/...` (только если в
URL ещё нет `@`).

### Аддоны

```
godpack addons install <git-url> [--name <id>]
godpack addons remove <id>
godpack addons list [--json]
```

- **install** — клон во временный каталог → валидация `manifest.json` →
  проверка `min_core_version` → перенос в `~/.godpack-addons/<id>/`.
  Подхват без рестарта (п.5.1): listener перечитывает каталог
  на каждый `/api/addons`.
- **id** — `--name` > `manifest.id` > имя репозитория из URL
  (приводится к kebab-case).
- **фильтр файлов**: копируются только `.json/.js/.css/.png/.jpg/.jpeg/.svg/
  .md/.txt`; каталоги `.git/.github/.gitignore` и файлы с недопустимыми
  расширениями (бинарники, скрипты) молча пропускаются.
- **отказы**: битый манифест, `min_core_version` выше текущей версии ядра,
  коллизия `<id>` (встроенный аддон или уже установлен), недоступный URL —
  каждый с понятным сообщением.

### Манифест: `min_core_version`

Опциональное семвер-поле `manifest.json`:

```json
{
  "title": "My addon",
  "version": "1.0.0",
  "min_core_version": "0.2.0"
}
```

При install сравнивается с версией бинаря (`godpack --version`).
Несовместимо → отказ: `аддон "X": требуется core ≥0.2.0, текущий 0.1.0`.
Поле пустое — проверки нет. Семвер — своя минимальная функция
(`internal/semver`): `major.minor.patch` + опциональный prerelease
(`-alpha.1`, `-rc.2`); build metadata (`+build.123`) игнорируется;
внешних go-зависимостей нет. В `addons list` колонка `MIN_CORE`
показывает требование (`-` = нет).

### Рецепты: `min_core_version`

То же поле в `recipes/<name>.json`:

```json
{
  "name": "bookworm",
  "min_core_version": "0.2.0",
  "trigger": { "type": "manual" },
  "stages": [...]
}
```

Проверяется при `godpack run start <name>`; несовместимо → отказ до
спавна сессии.

## Глобальные рецепто-паки

```
godpack run install <git-url> [--name <pkg>]
```

- Клон → валидация всех `*.json` → проверка `min_core_version` каждого →
  перенос в `~/.godpack-recipes/<pkg>/`. Пакет может содержать несколько
  рецептов и README/скиллы.
- **Резолв имён**: `<project>/recipes/<name>.json` (project) выигрывает у
  `~/.godpack-recipes/<name>/<name>.json` (global). Коллизия = project
  приоритет.
- **`godpack run list`** — список доступных рецептов с пометкой источника
  (`project`/`global`) и путём. `godpack run list --runs` — legacy-листинг
  активных прогонов.
- **`godpack run start`** печатает `(используется global-рецепт ...)` при
  падении в global-источник.

Фильтр файлов: `.json/.md/.txt/.sh`; исключены `.git/.github/.gitignore/
.venv/node_modules/__pycache__` и любые другие расширения.

## Core vs External

**Core (встроенные)** — `internal/addons/<id>/`, вайринг через `init()` +
blank-import; доверенный код ядра, гранты пинов выполняются.

**External (дисковые)** — `~/.godpack-addons/<id>/`, подхват без пересборки;
гранты пинов advisory: ядро декларирует намерения, но
не гарантирует, что аддон их реально слушает/поставляет. В `addons list`
отмечены `external`. Встроенный и внешний с одинаковым id не могут
сосуществовать — внешний отбрасывается.

## Внешний Go-воркер на REST+SSE

Аддон с серверной логикой (фоновый сбор данных, интеграция с внешним API,
свои зависимости) живёт **вне бинаря godpack** как отдельный процесс.
Ядро не компилируется с кодом аддона и не импортирует его: весь обмен —
HTTP/SSE локального web UI с UI-токеном. Референсная реализация —
репо-заготовка `godpack-addon-esllimits` (лимиты GLM/Kimi на e-paper,
docs/esllimits.md): модуль `worker/` со своим `go.mod`, только stdlib,
без импортов `internal/*` godpack.

### Декларация в `manifest.json`

```json
{
  "title": "Мой аддон",
  "version": "1",
  "min_core_version": "0.1.0",
  "capabilities": ["worker", "panels"],
  "pins": {
    "uses":     ["in.sessions.snapshot"],
    "provides": ["in.myaddon.snap", "out.myaddon.refresh"]
  },
  "worker": { "binary": "worker/myaddon-worker", "args": [] },
  "panels": [{ "slot": "overview", "title": "Мой аддон", "entry": "panel.js" }]
}
```

- `capabilities: ["worker"]` — маркер «у аддона свой процесс»: ядро
  открывает воркеру ручку очереди вызовов (без неё — 404) и ставит
  реле-провайдера на его `out.*`-пины.
- `pins.provides` — advisory-гранты, регистрируются в
  шине при скане `~/.godpack-addons` (подхват без рестарта):
  `in.<id>.*` — state-пин без схемы (формат payload — контракт аддона,
  воркер наполняет его через emit), `out.<id>.*` — call-пин с
  реле-провайдером. Домен = id аддона.
- `worker.binary` — путь к бинарнику: абсолютный, с `~` или
  относительно каталога аддона. Инсталлер дисковых аддонов бинарники
  **не копирует** (whitelist расширений), поэтому на практике воркер
  собирают отдельно и передают абсолютный путь через `--bin`.
- Панель (`panel.js`) получает данные только через пины:
  `api.state('in.myaddon.snap', cb)` / `api.on(...)` и кнопки —
  `api.call('out.myaddon.refresh', {...})`.

### Сокеты ядра (что доступно воркеру)

База — `http://127.0.0.1:<ui-port>`, заголовок `X-Godpack-Token` с
UI-токеном из `~/.godpack/api-token` (при заданном `GODPACK_HOME` —
`$GODPACK_HOME/.godpack/api-token`; тот же, что у браузера; owner-
principal проходит `authorizePins`). Порт — флаг/env `GODPACK_UI_PORT`
(LaunchAgent получает его автоматически).

| Endpoint | Зачем |
|---|---|
| `GET /api/health` | прогрев: воркер ретраит старт, пока listener не поднимется |
| `POST /api/pins/emit/in.<id>.snap` | публикация снапшота состояния (тело `{"source":"<id>","payload":{...}}`) — подписчики шины и SSE получают его как обычный state-пин |
| `GET /api/pins/stream?pin=…` | SSE-подписка на `in.*`-пины ядра (например, `in.sessions.snapshot`) |
| `GET /api/addons/<id>/worker/calls?wait=25` | long-poll очереди вызовов своих `out.*`-пинов (owner-only) |
| `GET /api/addons`, `GET /api/addons/<id>/settings` | состояние/настройки аддона — хот-тоггл `addons.<id>.enabled` и значения формы настроек без перезапуска воркера |
| `GET /api/sessions` | пути/состояния сессий (например, где лежит проект для внешней команды) |

### Реле out-пинов (fire-and-forget)

У advisory `out.*`-пина дискового аддона нет in-process провайдера,
поэтому ядро ставит реле (`internal/addons/worker_bridge.go`):

1. `POST /api/pins/call/out.<id>.refresh` (панель, automation, CLI) →
   вызов ложится в очередь аддона.
2. Воркер забирает очередь long-poll'ом `worker/calls` (at-most-once:
   забрал — значит доставлено; воркер умер с вызовом в руках — вызов
   потерян, как и при упавшем in-process обработчике).
3. Реле отвечает вызывающему квитанцией `{"queued":true,"call_id":…}`
   сразу после pickup; если воркер не забрал вызов за 5 с (или истёк
   `timeout_ms` вызова) — ошибка «воркер аддона <id> не подключён».
4. Результат работы воркер возвращает **собственным emit** своего
   `in.*`-пина — панель видит его по SSE. Отдельного канала ответов нет.

### Lifecycle: LaunchAgent/LaunchDaemon одной командой

```
godpack addons services install <id> [--bin /abs/path/worker] [--system]
godpack addons services remove <id>
```

- `install` пишет `~/Library/LaunchAgents/com.godpack.addon.<id>.plist`
  (`RunAtLoad` + `KeepAlive`, env `GODPACK_UI_PORT` из конфига и
  `GODPACK_HOME` при изолированном контуре, stdout/stderr →
  `~/.godpack-addon-<id>.log`) и грузит job через `internal/platform`
  (ensure-job паттерн: bootout → bootstrap с ретраями →
  kickstart). Повторный install — рестарт с новым binary/env.
- `install --system` — для headless-хостов (mac mini без
  Aqua-сессии): пользовательские домены launchd `gui/<uid>` и `user/<uid>`
  там не принимают job'ы вовсе (финал), единственный путь —
  системный домен. Plist пишется в
  `/Library/LaunchDaemons/com.godpack.addon.<id>.plist` с каноническими
  владельцем и правами root:wheel 644 (`sudo -n install` — выполните
  `sudo -v` заранее или запускайте команду из-под sudo), хирургия —
  `EnsureOptions{Domain:"system", Sudo:true}`. Демон звётся от root,
  поэтому: лог воркера — `/var/log/godpack-addon-<id>.log` (root-owned
  файлы не засоряют user-HOME), а `GODPACK_HOME` попадает в env plist'а
  **всегда** (root не может угадать data-root пользователя — воркер ищет
  там конфиг и UI-токен).
- `remove` — bootout + удаление plist; домен угадывается по наличию
  plist'ов: LaunchAgent (user-домен) как раньше + LaunchDaemon
  (system-домен), если существует daemon-plist. Повторный remove — no-op.
- Отказы с понятной причиной: аддон не установлен как дисковый, нет
  capability `worker`, binary не найден (подсказка: собрать и передать
  `--bin`), изолированный прогон без мока launchctl. Для
  `--system` в изолированном прогоне или при подменённом launchctl
  обязателен `GODPACK_LAUNCH_DAEMONS=<каталог>` — настоящий
  `/Library/LaunchDaemons` тестам и scratch-прогонам закрыт (та же-семантика, что у `GODPACK_LAUNCHCTL`).
- Вне macOS воркер стартуется любым супервизором вручную (systemd-unit,
  cron @reboot, tmux) — контракт один: процесс с UI-токеном против
  `http://127.0.0.1:<ui-port>`.

### Каркас воркера (Go, только stdlib)

```go
func main() {
    ui := resolveUI()                        // -ui > GODPACK_UI_PORT > :8080
    token := readTokenFile()                 // ~/.godpack/api-token
    cl := &Client{Base: ui, Token: token}
    cl.WaitHealthy(ctx)                      // listener может ещё вставать
    go callsLoop(ctx, cl)                    // long-poll worker/calls → очередь
    go sessionsWatcher(ctx, cl)              // SSE in.sessions.snapshot → кэш путей
    for {                                    // основной цикл
        set := readSettings(ctx, cl)         // enabled/настройки каждый тик
        if !set.Enabled { sleep(1 * time.Minute); continue }
        snap := collect(set)                 // своя логика сбора
        cl.Emit(ctx, "in.myaddon.snap", snap)
        sleep(set.Interval)                  // или ctx.Done / сигнал callsLoop
    }
}
```

Полный код с тестами — `godpack-addon-esllimits/worker/` (клиент
REST+SSE, sources, display, worker-цикл); тесты мокают и внешние API, и
e-paper-устройство — живое железо из тестов не вызывается.
