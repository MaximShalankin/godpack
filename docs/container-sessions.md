# Docker-сессии

**Статус:** P0–P3 приняты (live 2026-11-12…13, merge `c29433e`;). Hardening — tickets 151 (umbrella), 152 (гвард+лимиты,
DONE), 153 (git в child, DONE), 154 (эти доки), 155 (tmux-bridge lstat),
156 (bot-токен убран из контейнера: pins call-мост).

## Идея

Сессия godpack, как обычно, живёт в tmux-панели **на хосте**, но сама
команда панели — `docker exec -it -w <workdir> godpack-<session>
/usr/local/bin/godpack run`. Агент-CLI (claude и любой harness по
контракту `internal/harness`) и все его инструменты работают **внутри
контейнера**; отправка/получение сообщений (Telegram, web UI,
send-keys/capture-pane, детект готовности pane) — обычные, без изменений.
Старое поведение не меняется: контейнер — opt-in на сессию.

```
host tmux pane ──docker exec -it──▶ контейнер: godpack run → claude
                                         │
                     Linux-godpack (ro) ─┴─ хуки → event log на хосте
```

Почему так: tmux-транспорт остаётся хостовым, поэтому готовность pane,
busy/draft-детект, `/screen`, console и kill работают без переписывания.
Вариант «tmux внутри контейнера» отложен (фаза 4): он требует exec-раннера
для каждого вызова tmuxx.

## Конфиг

```json
{
  "container": {
    "image": "godpack-agent:latest",
    "limits": { "memory": "768m", "cpus": "2", "pids": 512 }
  },
  "sessions": {
    "proj": { "path": "/Users/me/proj", "container": true },
    "big":  { "path": "/Users/me/big",  "container": "agent-big" }
  }
}
```

- `sessions.<name>.container` — `true` | `false` | `"profile"`.
  Отсутствие поля = host-сессия (JSON старых сессий не меняется).
  Канон — поле конфига; sugar: `/new docker:NAME` (в т.ч.
  `docker:gen:NAME`, `docker:oc:NAME` — oc отклоняется) и
  `godpack start --docker <name> <dir> <prompt> [harness]`. При
  недоступном Docker sugar-команда падает **до** создания
  топика/сессии.
- `container.image` — тег образа по умолчанию; пусто =
  `godpack-agent:latest` (`internal/container.DefaultImage`).
- `container.limits` — ресурсные лимиты; пустые поля =
  дефолты `internal/container` (`DefaultMemory` 768m, `DefaultCPUs` 2,
  `DefaultPidsLimit` 512). Применяются при создании контейнера;
  существующий контейнер лимиты не меняет (EnsureRunning не
  пересоздаёт).

## Образ агента

`images/agent/Dockerfile` — `node:22-bookworm-slim` + pinned
`@anthropic-ai/claude-code`, git/ripgrep/jq/curl, non-root `node`,
`DISABLE_AUTOUPDATER=1` (npm-prefix у non-root не writable; root CLI
запрещает `--dangerously-skip-permissions`).

```bash
godpack image build                       # тег по умолчанию
godpack image build --tag x --no-cache    # явно
```

Пин версии CLI: `internal/container.ClaudeCLIVersion` +
`ARG CLAUDE_CLI_VERSION` в Dockerfile — держать синхронно. Образ НЕ
пересобирается на каждый коммит godpack: код монтируется отдельно.

## Linux-бинарь и handshake

`scripts/deploy.sh` собирает `CGO_ENABLED=0 GOOS=linux GOARCH=<arch>` из
того же коммита, кладёт `~/bin/godpack-linux-<arch>` и рядом пишет
sidecar `godpack-linux-<arch>.build` с build hash. На spawn бинарь
монтируется ro в `/usr/local/bin/godpack`, а также в
`$HOME/bin/godpack` (commit-хуки инстансов вызывают именно
`$HOME/bin/godpack` — скрипт общий для host и контейнера).

Host-side ELF **не запускается** (на macOS это Linux-бинарь): проверка
`container.CheckBinary(path, buildHash)` смотрит существование,
exec-bit и sidecar; расхождение → отказ spawn с понятной ошибкой.
Проверка «бинарь реально стартует» — только внутри контейнера
(`docker run --rm image godpack --version`), отдельным шагом.

## Данные и безопасность

Модель изоляции — **файловая** (mount'ы), не сетевая. Контейнер —
песочница от ошибок и случайных доступов, а не от целенаправленного
агента: сеть даёт ему осознанные выходы наружу (ниже). Bot-токена в
контейнере с нет — Telegram-доступ сведён к своему топику
через pins call-мост.

### Mount'ы (реальные, проверено live 2026-11-22)

| Путь | Режим | Зачем |
|---|---|---|
| `<workdir>` (проект/worktree) | **rw** | работа агента; cwd-резолв хуков, транскрипты, ссылки — по тому же абсолютному пути, что на хосте |
| `~/.godpack-containers/<name>/gp-home` → `GODPACK_HOME` | **rw** | per-session состояние: фильтрованный `.godpack.json`, event log, tmux-bridge. Агент **может писать** сюда (и править свой filtered config — он не security-граница, граница — что в него попало) |
| `~/.godpack-containers/<name>/home` → `HOME` | **rw** | `.claude`, `.claude.json`, кэши; per-session |
| `~/bin/godpack-linux-<arch>` → `/usr/local/bin/godpack` и `<home>/bin/godpack` | **ro** | хуки; build-hash handshake |
| mother `.git` (только для worktree-детей) | см. ниже | git в контейнере |

**НЕ монтируются:** хостовый `~/.godpack.json` (со всеми токенами),
`~/.ssh`, `~/.config`, чужие gp-home/home, docker socket, mother
`.git/hooks` и `.git/worktrees/*` (чужие gitdir'ы).

### Фильтрованный конфиг

Пишется хостом в `gp-home/.godpack.json` (0600) до старта: **только эта
сессия, её backend (env целиком, включая токен backend'а), chat/group
id** (идентичность/адресация), permissions своего проекта. Чужих сессий,
чужих backend'ов и их токенов нет. **`bot_token` с не
попадает в контейнер** — Telegram-доставка идёт через pins call-мост
(ниже). Файл лежит в rw-mount — агент может его переписать; изоляция в
том, что изначально туда попало, а не в неизменности файла.

**Loopback backend'ы.** URL вида `127.0.0.1`/`localhost`
в env backend'а при записи фильтрованного конфига переписываются на
`host.docker.internal` (`rewriteLoopbackEnv`) — иначе панель молча
мёртвая. Gateway-backend'ы (LiteLLM) при spawn поднимаются через
`proxyEnsureSession`; orphan (loopback без прокси и без direct-маркера)
— понятный отказ.

### Сеть (egress)

Два режима (`~/.godpack.json` → `container.egress`, дефолт **`off`**):

**Режим `off` (дефолт, поведение до).** Default bridge + Docker
Desktop: из контейнера **`host.docker.internal` достигает любого host
loopback-сервиса** (проверено live: LiteLLM на `127.0.0.1:4000` отвечает
из контейнера 200), egress в интернет открыт, LAN частично достижима.
Сетевой границы нет — осознанно (иначе не достучаться до
gateway/backend'ов), но держим в голове: prompt-injection внутри
контейнера имеет выход наружу.

**Режим `proxy` — egress-прокси (вариант B).** Сетевая граница есть:

- Контейнеры агентов живут во внутренней сети **`godpack-agents`**
  (`--internal`): прямого egress в интернет/LAN нет в принципе,
  `host.docker.internal` напрямую не резолвится (проверено P0).
- **`godpack-egress`** — squid-прокси (образ `images/egress`, пин
  `container.EgressSquidTag`), подключён к `godpack-agents` + дефолтному
  `bridge`; единственная точка выхода. Контейнерам проставляется
  proxy-env в обоих регистрах (`http_proxy`/`https_proxy`/`all_proxy` ×
  lower/UPPER) + `NO_PROXY=localhost,127.0.0.1,::1`.
- **ACL** (порядок важен): `allow` `host.docker.internal:4000`
  (gateway LiteLLM) → `deny` RFC1918/127.0.0.0/8/link-local/`::1`/
  `fc00::/7` → per-session правила по уровням → `deny all`.
  Конфиг не зашит в образ: генерируется reconciler'ом из уровней сессий
  (см. §Уровни egress). Внешние DNS-имена клиент не резолвит — hostname
  уходит в прокси (CONNECT/absolute-URI), DNS-утечки нет.
- **Fail-closed**: на spawn `EnsureEgress` поднимает сеть+прокси и
  проверяет health (`squid -k check`); нездоров → spawn отказан с
  понятной ошибкой (агент без прокси = агент без сети, молчаливой
  деградации нет). Спека прокси хранится fingerprint-label'ом — смена
  image/port/logdir пересоздаёт контейнер.
- **Наблюдаемость**: `access.log` монтируется на хост в
  `~/.godpack-logs/egress/`; deny-хиты (TCP_DENIED) воркер listener'а
  шлёт троттленным (1/мин) пином `in.egress.denied` в шину; doctor
  показывает статус прокси и счётчик deny.

**Включение:**

```bash
godpack image build-egress          # собрать godpack-egress:latest
# ~/.godpack.json: "container": {"egress": "proxy"}
# новые спавны поднимут сеть/прокси сами (fail-closed)
godpack doctor                      # секция egress: статус + deny-счётчик
```

### Уровни egress

С egress — не бинарный «весь интернет/ничего», а лестница
уровней **per-session** (режим `proxy`):

| Уровень | Доступ |
|---|---|
| `none` | только gateway LiteLLM (`host.docker.internal:4000`) — LLM-шлюз, не web-proxy; внешний интернет deny |
| `locked` | gateway + curated allowlist (`api.telegram.org`, `github.com`, `*.githubusercontent.com`, `registry.npmjs.org`, `pypi.org`, `files.pythonhosted.org`) на портах 80/443 |
| `open` | весь интернет через прокси (поведение, **дефолт**) |

```json
{
  "container": {
    "egress": "proxy",
    "egress_level": "open",                  // дефолт для всех (пусто = open)
    "egress_allow": ["example.com"]          // расширение locked-allowlist (глобально)
  },
  "sessions": {
    "bot": { "path": "/bot", "container": true,
             "egress_level": "locked",        // override per-session
             "egress_allow": ["example.org"] } // + per-session доп.домены
  }
}
```

- **Строгий enum:** неизвестное значение `egress_level` — ошибка загрузки
  конфига (не молчаливый off/open): опечатка не должна тихо менять
  сетевую границу сессии.
- **Топология:** один squid; `squid.conf` образа — include
  `/etc/squid/godpack/policy.conf`, который генерирует reconciler
  (`internal/container/egress_policy.go`) и монтирует ro каталогом
  (`~/.godpack-logs/egress/conf`). Per-session ACL-группы по src-IP;
  неизвестный src-IP (и сессии уровня `none`) — implicit `deny all`.
- **Reconciler** (`egress_reconcile.go`): конвергенция при старте
  listener'а, каждом spawn'е, set-level и ticker'ом 45с (IP контейнера
  меняется при recreate). No-op по hash конфига — squid без изменений не
  дёргается. Применение: временный файл → `squid -k parse` в контейнере →
  атомарная подмена → `squid -k reconfigure` (живые CONNECT не рвутся,
  P0) → last-good при ошибке.
- **Spawn-гейт** (расширение fail-closed): прокси здоров И
  уровень сессии применён, иначе spawn отказан с понятной ошибкой.
- **Управление — пин `out.egress.set-level`** (Dangerous, owner-only по
  модели): `{session?|"default", level}` → конфиг → reconcile
  → событие `in.egress.policy-changed` (провод → карточка в TG-топик).
  Отказы не-owner — в аудит шины. Состояние — state-пин `in.egress.state`
  (applied/config_hash/levels/ips/error), doctor показывает уровни.
  Deny-пин `in.egress.denied` обогащён `session`/`level` по снимку
  reconciler'а.
- **Миграция:** у сессий без `egress_level` действует дефолт `open` —
  поведение не меняется; режим `off` вне лестницы, уровни в
  нём игнорируются. Временные гранты (ttl) — не в v1 (заданный ttl
  отклоняется понятной ошибкой).

**После ребута (B4).** У прокси и агентов
`--restart=unless-stopped`: docker поднимает их сам, мимо godpack-гейта,
и `EnsureRunning` для уже Running контейнера сеть/egress не
перепроверяет. Если прокси после ребута не healthy, спавны блокируются
(fail-closed), а поднятые ребутом агенты сидят без сети. Авто-ремедиации
нет: после ребута проверьте `godpack doctor` (секция egress) до рестарта
сессий.

**Миграция живых контейнеров.** `EnsureRunning` не пересоздаёт запущенный
контейнер: сессия, созданная до включения proxy, остаётся на старом
bridge с открытым egress'ом. doctor предупреждает (`⚠️ контейнер <s> не
в сети godpack-agents (миграция)`); пересоздание ручное:

```bash
docker rm -f godpack-<session>     # состояние — в mount'ах, не в контейнере
# затем обычный restart сессии (spawn поднимет на godpack-agents)
```

Клиентская совместимость в режиме proxy (git ssh-лимит, WebFetch и пр.)
— в следующей секции.

### Клиентская совместимость в режиме egress=proxy

Проверено живьём на internal-сети + squid-прокси (2026-11-23,
образ godpack-agent с proxy-env обоих регистров):

| Клиент | Статус | Примечание |
|---|---|---|
| `curl` | ✅ | читает lowercase `http_proxy`/`https_proxy` (UPPERCASE `HTTP_PROXY` игнорирует — поэтому env ставятся в обоих регистрах) |
| `npm` | ✅ | `npm view` через прокси |
| `git` по https | ✅ | `git ls-remote https://github.com/...` через прокси |
| **WebFetch** (claude) | ✅ | идёт через прокси: в access.log виден `CONNECT <host>:443 → TCP_TUNNEL/200`; страх «undici минует прокси» из P0 не подтвердился для самого инструмента (raw `fetch()` в node действительно игнорирует proxy-env, но падает в `EAI_AGAIN` — fail-safe без утечки) |
| API-трафик claude | ✅ | через прокси к gateway `host.docker.internal:4000` (P0) |
| `git` по **ssh** | ❌ | ssh не ходит через HTTP-прокси (и ssh-клиента в образе нет) — см. ниже |
| `python3` | n/a | в agent-образе (node-based) отсутствует |

**git ssh-лимит.** `git@github.com:...` в контейнере не работает: SSH —
не HTTP, через CONNECT-прокси сам не идёт. Обход — переписать remote на
https **точечно для проекта** (не глобально: внутренние remote могут быть
ssh-only, и глобальный insteadOf сломал бы их молча):

```bash
# внутри контейнера, в нужном репозитории:
git config url."https://github.com/".insteadOf "git@github.com:"
```

Приватные https-remote требуют токен (GitHub PAT как password либо
`https://x-access-token:<PAT>@github.com/...`) — секреты в контейнер не
кладутся без необходимости (см. §bot-токен).

### bot-токен — нет в контейнере

До фильтрованный конфиг содержал боевой `bot_token` группы:
контейнерный агент мог читать/писать **любой топик группы** через Bot
API. Теперь токена в контейнере нет — вся Telegram-доставка идёт через
**pins call-мост** (`container_pins_bridge.go`):

1. Хук в контейнере кладёт `pins-call-<id>.json {pin,target,payload}` в
   per-session run-dir (`gp-home/.godpack-run`, смонтирован) и поллит
   `<id>.resp` (таймаут 10 с; медиа — 5 мин).
2. Host-воркер (тот же 300 мс цикл, что spool/tmux-bridge) забирает
   запрос, форсит `Caller=hook:<сессия каталога>` и вызывает
   `pinsBus.Call` — настоящие провайдеры с боевым токеном на хосте.
3. Результат (`pins.Result`, включая `Detail.message_id` — правка
   🔧-сообщений и снятие клавиатур работают) пишется в `<id>.resp`.

**ACL моста:** разрешены только пины `out.notify.*`; `session/chat_id/
thread_id` в payload форсятся в топик сессии-каталога, явный чужой
thread/chat → reject + запись в аудит (`pins.jsonl`). Run-dir и файлы
запросов проходят lstat/symlink-проверки. Через мост
идут: текст (outbox), правки, медиа (telegram_out), 🔧-сообщения,
permission/AskUser-карточки. Typing-индикатор в контейнере просто
пропускается (пина для него нет).

**Ownership message_id:** `out.notify.edit` через мост правит
только сообщения, отправленные этой же сессией через мост: send-пины
пишут `message_id` в host-only реестр
(`~/.godpack-logs/notify-messages.jsonl`), edit с чужим/неизвестным id
→ reject. Без этого контейнер перебором правил любые сообщения бота в
супергруппе (id сквозные), включая human-гейты с кнопками ✅/❌.

**Поверхность LiteLLM:** squid пропускает gateway
(host.docker.internal:4000) только по путям `^/v1/` (ACL
`gateway_paths urlpath_regex`) — управляющая поверхность шлюза (/ui,
/key*, /model*, /sso, /routes, /openapi.json) контейнеру закрыта (403).
Виртуальные ключи backend'ов дополнительно сужены `allowed_routes` до
инференс-роутов (`scripts/litellm-keys.sh`, lockdown in place без
ротации) — защита работает и в обход прокси. UI шлюза —
`ui_access_mode: admin`.

msgID/cache/note 🔧-сообщений лежат в per-session run-dir
(`godpack-msgid-*`, `godpack-cache-*`, `godpack-note-*`; D3) —
host-интерпретатор правит 🔧-сообщения контейнера через тот же
смонтированный каталог.

Сетевая граница зависит от режима egress (выше): при `off` агент с
открытым egress'ом может стучаться куда угодно, при `proxy` — только
через squid-ACL; Telegram-доступ в обоих режимах ограничен своим топиком.

### Чему контейнеру можно доверять, а чему — нет (аудит isoplay, 2026-11-23)

По итогам security-аудита изолированной сессии
(`user_attachments/2026-11-23_152845_security-audit-isoplay.md`,
перепроверено parent'ом):

**Границы держатся (проверено живьём):** capabilities 0 (CapBnd=0),
root-запись/su бесполезны, docker.sock отсутствует, /sys и /proc/sys ro,
нет host-ФС секретов (~/.godpack.json, ~/.ssh), нет bot-токена,
чужие gp-home невидимы, сеть — только прокси с ACL.

**Осознанные открытые поверхности:**

- **Gateway-токен = все модели шлюза.** Filtered config содержит
  `ANTHROPIC_AUTH_TOKEN` backend'а — пока это общий LiteLLM master
  key → контейнер может тратить квоту на ЛЮБОЙ модели шлюза
  (`/model/info` отдаёт весь список). Чужие промпты при этом НЕ
  доступны (БД у шлюза нет: `/spend/logs` 500, `/key/info` 500,
  admin-surface обрезана). Лечение (виртуальные ключи
  per-backend с allowlist моделей, postgres-контейнер под godpack):
  реализовано и проверено на staging, миграция прода — ручной шаг
  (docs/backends.md §Виртуальные ключи). После миграции контейнер
  получает scoped-ключ: чужие модели → 403, master в filtered config
  отсутствует.
- **Event log неаутентичен изнутри.** gp-home смонтирован rw —
  контейнер может писать произвольные события в свой event log
  (любой source/role) и править свой filtered config/транскрипт.
  Читателям (фида, web UI, parent) стоит трактовать container-исходящие
  события как self-reported, а не как доказательство. Переписать
  чужое — нельзя (per-session каталоги).
- **Telegram-метаданные** (`chat_id`, `group_id`, `topic_id`) — не
  секреты: без токена бесполезны.
- **host.docker.internal** — через прокси открыт ровно один endpoint
  (gateway :4000; ACL конъюнктивен по домену И порту), остальные
  host loopback — deny. При egress=off — открыт весь host loopback
  (см. §egress).
- **Открытый egress больше не безусловный.** С уровень
  `open` — осознанный выбор per-session, а не общая дыра: дефолт можно
  опустить до `locked`/`none` (`container.egress_level`), доверенным
  сессиям оставив `open`. Locked-allowlist — curated + точечные
  расширения; попытки обхода видны в `in.egress.denied` с именем сессии.
  Управление уровнями — только владельцу (`out.egress.set-level`,
  Dangerous); контейнер сам себе уровень поднять не может (политика
  монтируется ro, пин owner-only, config прокси вне контейнера).

### git в контейнере (сужение)

- **Plain-репозиторий** (`.git` — каталог внутри проекта): работает
  через mount проекта, ничего дополнительного не нужно.
- **Worktree-ребёнок** (`.git` — gitfile на
  `<mother>/.git/worktrees/<child>`): на spawn резолвятся и монтируются
  по тем же абсолютным путям:

| Путь mother `.git` | Режим | Зачем |
|---|---|---|
| `worktrees/<child>` | **rw** | index, HEAD, config.worktree — свой gitdir |
| `objects/` | **rw** | commit пишет объекты; content-addressed store, разделяемый с mother (осознанный tradeoff — refs/hooks/config защищены, объекты append-by-design) |
| `refs/heads/inst/` (каталог своей ветки) | **rw** | update своей ветки: commit делает lock+rename внутри каталога (single-file mount не подходит — rename на mountpoint запрещён) |
| `logs/refs/heads/inst/<child>` (файл) | **rw** | reflog своей ветки (append без rename — файлового mount достаточно) |
| `refs/heads/inst/<sibling>` | **ro маска** | symref-файл `ref: refs/godpack-masked/x` поверх sibling ref: enumeration молча пропускает, `git show` падает, удаление/перезапись упираются в mountpoint (EBUSY) |
| `HEAD`, `config`, `info/` | **ro** | чтение; правка → Permission denied |
| `godpack-hooks/<child>/` | **ro** | commit-гейт (`$HOME/bin/godpack hook-commit`) — агент не может его подменить |
| `refs/` дерево, `logs/` дерево, `packed-refs`, `hooks/`, `worktrees/*` (кроме своего) | — | **не монтируются**: чужие ветки/tags/reflog'и невидимы |

`packed-refs`: **не монтируется** — может содержать чужие
refs. Поведение при его наличии: запакованные refs невидимы в контейнере;
своя ветка на spawn **ре-лоосится** (прямая запись loose-файла — `git
update-ref` тем же значением no-op и loose-файл не создаёт). Если mother
позже запакует свою ветку живого контейнера (`git pack-refs --all`,
maintenance), контейнер её потеряет до respawn'а — как и любое внешнее
изменение схемы mount'ов.

Известные границы (осознанные): sibling, созданный ПОСЛЕ
spawn'а контейнера, loose и без маски — виден до respawn'а (маски
пересоздаются на каждом спавне); вложенные префиксы веток (`inst/a/b`)
не маскируются (instanceNameRE таких не даёт). Дочерний `git checkout -b
inst/x` блокируется ro-правами на каталог reflog'ов, а не mount'ами.

Крайние случаи: detached HEAD → rw-каталога нет, commit упадёт явно.
Ошибка резолва git-mount'ов не блокирует spawn
(warning в лог; контейнер живёт как до — без git).

**Обратная сторона — host-side git в репо контейнера:**
репозиторий container-сессии пишется контейнером вместе с `.git`, а
`git worktree add`/`checkout`/`status`/`merge` на хосте исполняют
`.git/hooks/*`, `filter.*` и `core.fsmonitor` из этого каталога → был
прямой RCE-вектор контейнер→host. Теперь все host-side git вызовы идут
через `gitOutput` с автоматическим sandbox'ом (`instance_git_safe.go`):
для путей внутри container-контура (repo root сессии + sibling
`instances/`) подставляется host-owned `core.hooksPath`
(`~/.godpack-containers/<name>/git-hooks/<leaf>`), выключается
`core.fsmonitor`, а каждый `filter.<name>` из конфига репо перекрывается
безобидным значением (smudge/clean=`cat`, process/required off).
Перечисление фильтров — на каждый вызов (кэш был бы TOCTOU-окном).
Прямой `exec.Command("git", …)` по container-путям запрещён — только
`gitOutput`.

### Лимиты и привилегии

`docker run`: `--cap-drop=ALL`, `--security-opt no-new-privileges:true`,
`--memory`/`--cpus`/`--pids-limit` (дефолты 768m/2/512 — измеренный минимум полноценной работы,;
`container.limits`). `--restart=unless-stopped`: после ребута Docker
контейнер поднимется сам, без listener'а — такие orphans видны в
`godpack doctor` (сверка containers ↔ конфиг). User — из образа
(`node`, uid 1000), не root.

## `/instance` в контейнере

Переиспользуется существующая механика: агент пишет маркер
`.godpack/spawn.request.json` → PostToolUse-хук (Linux-godpack в
контейнере) → `instance.requested` в общем outbox под `GODPACK_HOME` →
**host**-listener создаёт worktree и поднимает child. Merge/finish/claims
остаются host-side. Container-only каталоги (без bind-mount) в v1 не
поддерживаются: host-listener не смог бы делать worktree/merge.

**P3:** `/instance` по-прежнему только из claudecode-родителя
(generic/opencode отклоняются); generic-сессия в контейнере
поддерживается, но generic-родитель детей не создаёт.

**P2.3:** child **наследует container-профиль** parent'а по умолчанию
(глубокая копия; явно заданный профиль ребёнка не перетирается) — изоляция
mother не обходится ребёнком на хосте. Container-child получает свой
контейнер `godpack-<child>`, свой gp-home/HOME, хуки, filtered config
(включая permissions: своя политика ребёнка приоритетна, иначе
наследуется политика mother-проекта `<base>--iNNN` → `base`, с pins и
session-override — gated не превращается в bypass), event log/метрики
(P2.1), permission/AskUserQuestion (P2.2) и git-mount'ы.
`finish`/`delete` гасят контейнер ребёнка вместе с tmux; doctor видит
его как обычную container-сессию (orphan/missing). `/instance`
поддерживает только **claudecode**-родителя: generic/opencode
отклоняются понятной ошибкой (generic в контейнере — отдельная порция
P3; opencode server-режим требует портов — v2).

## Наблюдаемость (P2.1)

GODPACK_HOME контейнерной сессии — per-session, но host-listener читает и
пишет те же файлы через резолверы: event log (`SessionDirResolver` в
`internal/eventlog`), last-ответ и pending-source (`sessionLogsRoot` в
`eventlog_glue`), usage-очередь (usage worker добирает per-session
`usage/queue.jsonl`), транскрипты/метрики (`sessions.ClaudeHomeForSession`,
`ListProjectTranscriptsFor`). Путь смонтирован в контейнер по тому же
абсолютному пути, поэтому O_EXCL-лок eventlog координирует host и
контейнер, а web UI/фида/`/last`/`/context` видят сессию. Внутри
контейнера резолверы молчат — там GODPACK_HOME уже per-session, изоляция
не нарушается. Вне P2.1: интерпретатор/answering-маркеры пока в общем
`/tmp` (ждут переноса путей Q4).

## generic harness в контейнере (P3)

`container:true` + `harness:generic`: pane — `docker exec -it -w <workdir>
<ctr> <bin> <args…>` (`tmuxx.CreateContainerCommandSession`), где `bin` —
**путь внутри образа** (generic-профиль `harness.generic.bin/args`).
Live-панель, `ready_regex`, startup-клавиши и `/screen` работают как на
хосте; хуков/event log/транскриптов у generic нет (T0/T1). godpack-бинарь
в такой контейнер не монтируется (не используется). opencode в
контейнере не поддерживается (server-режим требует портов — v2).
`/instance` — только из claudecode-родителя; generic-ребёнок не
поддерживается (child всегда claudecode).

## AskUserQuestion / клавиши в pane (P2.2)

В контейнере tmux нет, поэтому хук не может ни проверить tmux-сессию, ни
отправить клавиши. Используется файловый мост: хук пишет
`tmux-bridge-*.json` (`exists`/`send_keys`) в свой
`gp-home/.godpack-run`, host-listener (воркер 300 мс) исполняет запрос в
хостовом tmux и кладёт `.resp`. Принимаются только запросы к tmux-сессии
этой же сессии (короткое имя или имя от cwd); host tmux-socket в
контейнер не монтируется. Таймаут `exists` — fail-open (wait-loop не
обрывается и не чистит состояние). Host-сессии ходят в tmux напрямую.
Debug-лог контейнерного хука — `gp-home/.godpack-run/hook-debug.log`.
Run-dir бриджа проверяется на симлинк.

## Lifecycle

- Stop: `tmux kill-session` + `docker rm -f` — процесс внутри
  контейнера переживает смерть exec-клиента (проверено в P0).
- Перезапуск listener'а сессию не убивает; doctor показывает контейнеры
  без сессии и сессии без контейнера.
- Docker недоступен → понятная ошибка только для container-сессии;
  host-сессии не затронуты.

## Ссылки

- `tickets/.md` — дизайн, P0-отчёт (spike), порции P1.
- tickets 151–156 — hardening изоляции (гвард/лимиты, git, доки,
  tmux-bridge, pins call-мост).
- `internal/container/` — контракт образа/бинаря/handshake, Spec
  (mount'ы, лимиты, GitMounts).
- `internal/eventlog/` — writer-лок O_EXCL (flock не работает через
  bind-mount Docker Desktop).
