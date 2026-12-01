# GODPACK instance contract v1

**Статус:** **trial v1.1 (2026-11-03)** — рабочий контракт
для тестирования; финальная версия определяется только на этапе
тестирования. Обязателен для каждого sub-harness-экземпляра и его родителя.
**Уточнения 2026-11-10:** прецедент `plans` — tracked
`.claude/settings.json`, untracked control paths и data-пути внешних MCP
(чек-лист пп. 7–9).

**v2 open реализован (2026-11-04):** дефолтный режим —
open full-write + harvest. Ребёнок правит любой harness/content, коллизии
решает git + тесты/QA; local-state изолирован, knowledge harvest’ится,
heavy исключён. Правила ниже — контракт `guarded` (v1), включаемый
`instance.mode=guarded`.

### v2 open: кратко

- `--zone` необязателен; claim advisory, не резервирует пути.
  **ВАЖНО (learn_to_ignore--i015 F3):** правила зон ниже (включая
  «неизвестный путь = запрет записи», §2.5) — про guarded-режим. В open
  зоны advisory: коммит вне write-зон проходит, это не дыра gate, а
  режим. Артефакты задания вне зон легальны; пересечения прав разруливают
  parent и merge-QA, а не claim.
- Light-sparse: весь код/доки/контент, кроме `video_maps/`,
  `deliverables/`, `node_modules/`, venv/кэшей,
  `projects/*/video/out|build` и tracked-файлов > 10 MB
  (`instance.heavy_max_mb`, `instance.heavy_exclude`). `--read PATH`
  возвращает путь, `--full` отключает sparse.
- Local-state (`inbox/tickets/memory/telegram_out/vault/PAPERCUTS.md`):
  не чекаутится; tracked-записи — `assume-unchanged` (после scaffold;
  `skip-worktree` в sparse-worktree сбрасывается), новые — per-worktree
  ignore; setup-коммита удаления нет. Исключение — `vault/`: project
  knowledge (schema, заметки) материализуется из base-коммита, иначе
  гейты и vault-MCP проекта видят пустую generic-схему v1;
  `STATE.md` переписывается на имя инстанса и реальную дату, новые
  заметки остаются local.
- Cross-session messaging (Claude Code `SendMessage`/`SendFile`):
  `instance.cross_session` = `off` (дефолт) | `inbound` | `on`; флаг
  `--cross-session` на создании. В `off` child не принимает и не
  отправляет, в `inbound` — только принимает; parent не ограничивается.
- Перед finish/delete: QA (`instance.qa_command`/авто), harvest-report +
  архив `harvest/<instance>/local-state/`, выборочный импорт
  vault/tickets с provenance. Duplicate audit в отчёте. Импорт — только `new`/`modified` относительно `claim.BaseCommit`:
  inherited-копии parent не дублируются; повторный импорт идемпотентен
  по provenance; импорт возможен только до удаления worktree
  (`finish --import vault,tickets|all`). Merge-review prompt перечисляет
  new/modified knowledge ребёнка.
- `guarded` сохраняет зоны, claim-коллизии, PreToolUse/commit/merge gates.

Контракт отвечает на один вопрос: **как несколько одновременно живых копий
проекта не мешают друг другу**. Изоляция worktree — необходимое, но не
достаточное условие: экземпляры делят refs/objects, remote-ресурсы и позже
сливаются. Поэтому каждый экземпляр обязан заявить зону работы до начала
работы, а проверки — не пускать запись вне зоны.

## 0. Предусловие: проект — git-репозиторий

Sub-harness строится на `git worktree`, поэтому мать обязана быть локальным
git-репозиторием. `git init` godpack не делает; проекты без
git остаются обычными сессиями, но sub-harness для них недоступен. `/instance`
и spawn-маркер проверяют это через `git rev-parse --show-toplevel`
(ошибки «не git-репозиторий» / «cwd не git-репозиторий»).

### Чек-лист перед первым `/instance`

1. **Корень и коммит.** От `path` сессии `git rev-parse --show-toplevel`
   должен вернуть корень, и должен существовать хотя бы один коммит:
   дефолтный `--ref HEAD`, на свежем `git init` без коммита — ошибка
   «ref \"HEAD\" не найден». Remote не нужен. Если проект — подкаталог
   большего репозитория, worktree и имя экземпляра будут от верхнего корня,
   а не от проекта; для sub-harness проект лучше держать отдельным репо.
2. **Нет абсолютных путей матери в конфигах.** `instanceIsolationHazards`
   читает **с диска** `.claude/settings.json`,
   `.claude/settings.local.json` и `.mcp.json` и блокирует создание, если
   встречает строку с корнем матери (ошибка «Экземпляр не создан: в
   tracked-конфигах есть absolute mother paths …»). `.gitignore` и
   untracked-статус не спасают — проверка не смотрит в индекс.
3. **Рецепт для MCP.** Обёртка в `~/bin`, которая берёт
   `${CLAUDE_PROJECT_DIR:-<mother>}` (Claude Code кладёт корень
   проекта/экземпляра в env MCP-сервера), а `.mcp.json` содержит только
   пути обёрток:

   ```json
   {"mcpServers": {"vault": {"command": "/home/user/bin/vault-mcp", "args": []}}}
   ```

4. **Судьба `.mcp.json`.** Если файл ignored, экземпляр его не получит —
   MCP в child не будет. Если MCP нужен и в child, tracked-версия должна
   быть обёрточной (без путей матери): тогда она чекаутится в worktree и
   обёртка разрешит `CLAUDE_PROJECT_DIR` в корень экземпляра. Заметь:
   godpack не управляет MCP-процессами — наличие `.mcp.json` в worktree
   не гарантирует, что серверы подняты (env/запуск — ответственность
   проекта/хоста; learn_to_ignore--i015 F5).
5. **`.venv` и тяжёлое.** `git worktree` чекаутит только tracked-файлы:
   ignored `.venv` в child отсутствует. Создание экземпляра не ставит
   зависимости — bootstrap-prompt велит выполнить `uv sync --locked` или
   `python3 -m venv .venv && .venv/bin/pip install -r requirements.txt`.
   До этого хуки/MCP, завязанные на `.venv/bin/python`, в child падают.
   Это РЕЦЕПТ ПО УМОЛЧАНИЮ, а не гарантия: версия Python/lock проекта могут
   не сойтись (Python 3.15 vs chromadb — learn_to_ignore--i015 F2).
   Падающий шаг — не чинить среду насильно: для read-only задачи
   зависимости обычно не нужны; пометить в отчёте и идти дальше. Канон
   env (пин версии, uv/pyenv) — в GODPACK.md проекта.
6. **Local-state.** `inbox/`, `tickets/`, `memory/`, `telegram_out/`,
   `PAPERCUTS.md` и `.mcp.json` изолируются автоматически (§21):
   унаследованные tracked-копии удаляются из worktree, новые не
   коммитятся. `vault/` — исключение в open-режиме: knowledge
   материализуется из base-коммита, `STATE.md` — экземплярный; generated
   `.index/`/`.kg/` не материализуются.
   **Чтение local-state матери** (learn_to_ignore--i015 F1/F6): worktree
   видит пустые/свои каталоги; актуальный снимок mother — из base-коммита
   создания: `git show <base>:tickets/…`, массово —
   `git archive <base> tickets vault | tar -x -C /tmp/…`. Снимок
   заморожен: правки mother после создания в него не попадают (риск
   статусного дрифта — сверяй `base_commit` из
   `.godpack-instance.json`; он же печатается в bootstrap brief).
7. **`.claude/settings.json` должен быть tracked, а не ignored.** Если
   файл в `.gitignore`, worktree его не получит: экземпляр стартует без
   хуков (auto-commit, gates) и выглядит «починенным», хотя harness
   сломан. Проверять `git ls-files .claude/settings.json` и исключение
   `!.claude/settings.json` в `.gitignore`; пути хуков — только через
   `$CLAUDE_PROJECT_DIR`.
8. **Generated control paths не tracked.** Preflight
   `ValidateNoTrackedControlPaths` смотрит **HEAD**, а не рабочий индекс:
   `git ls-files vault/.index vault/.kg .godpack .tgtmux` должен быть пуст.
   `.gitignore` сам по себе уже tracked-файлы не убирает. Лечение в матери:
   ```bash
   git rm -r --cached vault/.index vault/.kg   # рабочие файлы остаются
   printf 'vault/.index/\nvault/.kg/\n' >> .gitignore
   git commit -m "untrack generated control paths"
   ```
   Иначе preflight отвечает «tracked control path … in HEAD;
   untrack/ignore in mother first». Проверять `git ls-tree -r
   HEAD -- vault/.kg`, а не `git status`.
9. **Внешние MCP-инструменты: data-пути от `CLAUDE_PROJECT_DIR`.**
   Проверка absolute mother paths ловит строки корня матери, но не
   абсолютные пути *других* проектов/данных. Обёртка MCP должна брать
   `ROOT="${CLAUDE_PROJECT_DIR:-$PWD}"`, делать `cd "$ROOT"` (поле `cwd` в
   `.mcp.json` не интерполируется) и передавать env-пути данных от `$ROOT`
   (например, `GANT_FILE="$ROOT/gant/board.json"`). Иначе child читает или
   пишет данные матери. Handshake MCP может нормализовать и переписать
   live-файл — приёмочные тесты запускать на копии.

**Прецедент `plans` (2026-11-10).** После починки absolute mother paths
создание упало на tracked `vault/.kg/graph.sqlite3`: в `.gitignore` был
`.index/`, но не `.kg/`. Исправление — `git rm --cached
vault/.kg/graph.sqlite3`, `vault/.kg/` в `.gitignore`, коммит в mother;
после этого `plans--i003` создан, `git ls-files vault/.kg` в child = 0.
В том же разборе подтвердились пп. 7 и 9: `.claude/settings.json` должен
быть tracked, а data-пути внешних MCP-серверов — от `CLAUDE_PROJECT_DIR`.

### Пробуждение inbox (режим force)

Watcher в listener'е будит **idle**-сессию в `force` любым новым файлом
(request/info/receipt): поллинг 10 с, cooldown 60 с, доставка в tmux как
обычный prompt (8–35 с после записи файла). В `queue` будит только
`kind: request`; `lazy`/`off` не будят. Merge-review — отдельный flow
(`godpack instance merge` шлёт parent prompt, а не полагается на квитанцию).

Bootstrap экземпляра учит child явно: всё, что требует действия parent
(merge-review, следующее задание, деплой, вопрос), — файл в `inbox/`
родителя с `kind: request`/`status: actual`; `receipt`/`info` —
подтверждение/информация, не запрос действия (но в force они тоже будят).
Merge-review также можно инициировать через `/instance merge` (parent
получает отдельный prompt).

Крайние случаи:
- при первом включении `force` существующие непрочитанные помечаются
  `seen` (baseline) и не будятся;
- если request пришёл до первого тика watcher'а по только что созданной
  сессии, он тоже может попасть в baseline — известный edge, проверять
  через `/inbox`;
- если Claude busy, prompt встаёт в очередь и обрабатывается после текущего
  хода (текущий ход не прерывается).

## 1. Термины

- **Instance** — worktree `project--iNNN` на ветке `inst/iNNN`.
- **Claim** — запись `[project, instance]` в общем git-ref:
  `refs/godpack/claims:.godpack/claims/<project>--<iNNN>.json`.
- **Zone** — путь-префикс относительно корня репо (v1: без globs):
  `projects/073/`, `src/`, `assets/073/`.
- **Write zone** — зона, которую экземпляр меняет. Эксклюзивна.
- **Read zone** — зона, которую экземпляр читает. Может пересекаться.
- **Parent** — mother-сессия `project` (не экземпляр).

## 2. Обязательные правила

1. **Claim before work.** Экземпляр не начинает работу, пока его claim не
   записан в `refs/godpack/claims` и не прошёл валидацию.
2. **Один писатель на зону.** Два активных claim’а не могут иметь
   пересекающиеся write-зоны. Пересечение = коллизия, второй claim
   отклоняется.
3. **Зоны — префиксы путей (v1).** `projects/073/` покрывает поддерево;
   `projects/073/context.md` — файл. Glob-паттерны в v1 не поддерживаются:
   пересечение должно быть вычислимо детерминированно.
4. **Read можно делить, write — нет.** Read-зоны пересекаются свободно;
   write-зоны — только у одного активного экземпляра.
5. **Неизвестный путь = запрет записи.** Запись вне своих write-зон
   отклоняется. Чтобы получить право на путь, экземпляр сначала обновляет
   claim; обновление валидируется на пересечение.
6. **Harness read-only по умолчанию.** `src/`, `.claude/`, `stylebooks/`,
   `styles/`, `templates/`, `tests/`, `AGENTS.md`/`CLAUDE.md` и т.п. входят в read-зоны.
   Запись в harness — только явная write-зона и только если никто другой её
   не держит.
7. **Коммиты подчиняются зонам.** Коммит на `inst/iNNN` (включая
   `auto_commit`) не может содержать пути вне write-зон экземпляра.
   Нарушение — deny на pre-commit (сначала audit, затем blocking).
8. **Claim пишется атомарно.** Обновление — CAS-коммит в
   `refs/godpack/claims`; при гонке retry. Claim с невалидной схемой или
   пересечением не применяется, старый остаётся.
9. **Первый валидный claim выигрывает.** Автоматического вытеснения нет.
   Конфликт решает parent/владелец явно: отозвать (retire) или переназначить
   зону. Решение фиксируется в истории claim’а.
10. **Stale claim не переиспользуется молча.** Нужен heartbeat/TTL и явный
    reclaim от parent/владельца; иначе экземпляр может ещё работать.
11. **Видимость.** При старте экземпляр получает контракт и список активных
    claim’ов (свой и чужие зоны). Sparse-checkout экземпляра = read + write
    зоны; тяжёлое вне зон не чекаутится.

### Ожидание завершения (`godpack instance wait`)

Parent-агенту не нужно поллить вручную:

```
godpack instance wait <id> [--until finish|failed|merged|deleted]
                          [--timeout 30m] [--project P] [--cwd DIR] [--json]
```

- `finish` = `merged|deleted|finish_state=finished`; `failed` =
  `status=failed|finish_state=failed`.
- Источник — реестр экземпляров (`instances.Service`), опрос 1 с.
- Exit-коды: `0` — достигнуто (запись экземпляра в JSON), `2` —
  таймаут, `1` — ошибка (нет проекта/экземпляра).
12. **Anchor обязателен.** Write-зона должна существовать в git как
    закоммиченный путь (например, `projects/073/context.md` или
    `.keep`). Новая дека сначала получает anchor в parent, затем claim.
13. **Lifecycle.** Claim: `requested → active → finishing → merged/deleted`.
    Только `active` резервирует зоны; retired/deleted остаются историей.
14. **Ресурсы — отдельно.** Файловые зоны не заменяют §12: GPU, порты,
    remote roots — `leased`/`namespaced`, а не file claim.
15. **Контракт — не текст, а проверка.** Схема claim’а версионируется
    (`contract_version: 1`), валидируется кодом; PreToolUse и commit-гейт
    — обязательные enforcement-точки.
16. **Разделяемые изменяемые артефакты — не в git.** Индексы/БД/локи/кэши
    (например, `vault/.index/`, `.godpack/`) — `not_in_git` или
    per-instance. Tracked shared mutable artifact — дефект mother: экземпляр
    не обязан его трогать и не должен выбирать между нарушением зоны и
    отсутствием коммитов. Миграция: `gitignore` + `git rm --cached` в
    mother; `skip-worktree` — только временный обход.
17. **Bash-записи.** PreToolUse v1.1 блокирует Write/Edit/MultiEdit/
    NotebookEdit; Bash-запись на исполнении не блокируется. Её ловит
    commit-гейт, а на finish обязателен аудит worktree. Контракт не
    обещает Bash-prevention в v1.
18. **Sparse-checkout включён.** Экземпляр получает cone sparse из
    read+write зон (+ `DefaultReadPaths` harness); local/inbox/tickets/
    memory/vault и тяжёлое вне зон не чекаутятся. Legacy manual create без
    зон остаётся full-checkout. §2.11 — цель, теперь реализовано.
19. **Коммиты сериализуются.** Параллельные `git add`/`git commit` в одном
    worktree — ошибка (index.lock). Auto-commit/агент обязан брать
    per-worktree lock или retry; иначе коммит молча пропускается.
20. **Нет общей памяти и inbox.** Parent и child не разделяют
    inbox/tickets/memory; ребёнок стартует с пустыми per-instance
    каталогами. Общение — только через Telegram-топик (bootstrap/итог/
    parent prompt). Файлы в write-зоне — артефакты задачи, не канал связи.
    Наследование tracked-истории inbox/tickets/memory — дефект.
21. **Instance-local state.** `inbox/`, `tickets/`, `memory/`,
    `telegram_out/`, `PAPERCUTS.md` — `zones.local` claim’а. Ребёнок
    получает их пустыми; писать в них можно только в своём worktree; они
    никогда не промотируются и не мержатся в mother. Для нового
    экземпляра `createInstance` удаляет унаследованные tracked-копии и
    создаёт пустые per-instance каталоги; родительские файлы не
    трогаются. **Исключение — `vault/` (open-режим):** project knowledge
    (`00_System`, `10_Notes`, `50_Results`, `60_Insights`) материализуется
    из base-коммита, иначе проектные гейты ждут schema v2 и
    заметки, которых в worktree нет; `STATE.md` переписывается на имя
    инстанса и реальную дату; generated `vault/.index/` и `vault/.kg/` не
    материализуются; новые заметки ребёнка остаются local и не мержатся.
    В guarded (v1) vault по-прежнему удаляется setup-коммитом — это
    отдельное решение.
22. **Mother не мержит `inst/*` целиком.** Только change units (patch +
    repro/тест + provenance). Merge commit с parent `inst/*` — нарушение; `reconcile` аудитит такие merge’и. Finish/delete не мержат
    ветку; merge — отдельное явное действие по change units.
    В open-режиме (v2) whole-branch merge разрешён, но меняет дефолт: решение принимает parent-агент, а не
    автоматика.
23. **Parent review по умолчанию.** `/instance merge` из
    topic ребёнка не запускает `git merge`; godpack отправляет parent-сессии
    prompt с branch/merge-base/коммитами/`--stat`/состоянием worktree.
    Parent изучает diff и решает: всё, часть (cherry-pick/перенос файлов)
    или ничего. После решения parent закрывает child через
    `godpack instance finish iNNN --cwd <parent>`; QA для merged-экземпляра
    выполняется в parent. Автоматический merge — opt-in:
    `instance.merge_mode: "auto"` или `/instance merge --auto`.

## 3. Матрица коллизий

| Ситуация | Решение |
|---|---|
| Одинаковые write-зоны | второй claim отклонён |
| Вложенные write-зоны (`projects/073/` и `projects/073/slides/`) | пересечение → второй отклонён |
| Read vs write | разрешено: читатель видит закоммиченное состояние |
| Две read-зоны | разрешено |
| Два экземпляра пишут в harness | только один active writer; второй ждёт/переназначается |
| Запись вне write-зоны | deny; сначала обновить claim |
| Stale claim | reclaim только parent/владельцем, с записью в историю |
| Parent пишет в зону активного ребёнка | запрещено; parent может только retire/revoke |
| Новая дека без anchor | claim отклонён; parent создаёт anchor и коммитит |
| GPU/порт/remote root | §12 lease, не file claim |
| Два проекта конкурируют за хост | §12: namespaced/leased, первый lease выигрывает |

## 4. Enforcement

1. **Создание/обновление claim** — валидация схемы, anchor, пересечений;
   CAS-запись в coordination ref.
2. **SessionStart** — печать контракта (кратко) и активных claim’ов; свой
   claim и чужие зоны.
3. **PreToolUse Write/Edit** — deny вне write/local зон; deny в чужой
   active write-зоне. Bash-записи этим гейтом не покрываются (v1.1).
4. **Pre-commit** — staged-пути против claim (write или local);
   auto-commit включён. Режим первый: audit/warn; после стабилизации —
   deny. Local-пути никогда не промотируются.
5. **Post-commit / finish audit** — проверка commit-диффа и worktree:
   Bash-записи вне зоны фиксируются; нарушение в claim/event log.
6. **Control paths** — `vault/.index/`, `.godpack/` и иные generated
   артефакты не входят в зоны; mother обязана их untrack/ignore, экземпляр
   их не коммитит.
7. **finish/delete** — `retired/deleted`, зоны освобождаются; история
   остаётся в coordination ref.

## 5. Что считается корректной работой

- Экземпляр читает harness/общие зоны, пишет только в свою write-зону.
- Коммиты на `inst/iNNN` не выходят за write-зону.
- Новая дека: parent создаёт anchor + claim, затем экземпляр работает.
- Конфликт зон: остановиться, сообщить parent, дождаться решения; не
  «продавливать» запись.
- Завершение: итог в topic, claim → retired/merged, worktree удаляется
  после merge/архива.

## 6. Открытые параметры v1

- Транспорт claim: `refs/godpack/claims` (принято).
- Политика первых проверок: audit/warn → deny (переход по мере
  стабилизации).
- Формат зон: префиксы (принято для v1); globs — только если появится
  реальная потребность.
- Sparse-checkout: **включён** (cone) из read+write зон +
  `DefaultReadPaths`; local и тяжёлое вне зон исключены; anchor обязателен.
- Bash-записи: v1.1 — commit/finish audit, не pre-execution deny.
- Shared mutable generated artifacts: untrack/ignore в mother; экземпляр
  их не трогает.
- **Отложенный backlog** (не реализуем сейчас): `instance promote` change
  units, retention/topic close, shared read-only env, extended reconcile,
  project manifest read/local zones, claim backup
- **v2 direction** (open full-write + harvest, light sparse, advisory
  claims) §15; v1 — режим `guarded`.

### Ручки ребёнка (`delegate v1`)

`godpack instance new|request` принимает `--backend B`, `--harness H`,
`--max-tokens N` — заявка (`instances.Request`) сохраняет их в записи и
воркер передаёт в `instanceCreateOptions`. Пусто/0 = наследование
parent. Правило «один уровень» и права ≤ parent сохраняются; авто-merge
по-прежнему запрещён.

`instance new --wait [--wait-timeout 60m]` — после создания блокирующе
ждёт завершения или провала ребёнка (exit 0 — завершён, 2 — таймаут,
1 — ошибка); `--json` отдаёт финальную запись. Для `instance request`
ожидание делается отдельной командой `godpack instance wait <id>`.

### Handoff родитель → ребёнок

Передача задачи свежесозданному инстансу — явная, а не «по счастливой
случайности» через рукописный inbox-файл:

- **`instance new --task <FILE|TEXT>`** (repeatable; файл определяется
  по читаемости пути, иначе — literal-текст, порции склеиваются):
  задача попадает в bootstrap-промпт ребёнка («Задача: …» — первый
  промпт сессии) И записывается как interproj-сообщение
  `inbox/<дата>_from-<проект>_task-<id>.md` (kind=request, status=actual,
  проходит `inbox.Validate` через общий путь `godpack inbox send`).
  Без `--task` `new` печатает предупреждение «задача не передана».
- **Политика cross-session** печатается в выводе `new` строкой
  `cross-session: <off|inbound|on>` с подсказкой. Дефолт не менялся
  (`off`): смена дефолта молча меняет поведение существующих спавнов.
- **`instance policy <id> --cross-session <off|inbound|on>`** —
  перезапись поля в registry (событие `instance.policy`, replay-стойкое);
  без горячего применения — подхватится при следующем старте сессии.
- **`instance send <id> "текст"`** — interproj-сообщение (kind=info) в
  inbox ребёнка независимо от cross-session; при живом tmux —
  дополнительно прямая доставка в панель (недоступный канал — не ошибка,
  сообщение остаётся в inbox).
- **`instance list`** — счётчики `inbox: N unread / M in_progress` по
  frontmatter-статусам (actual/без статуса → unread;
  accepted/in_progress → in_progress; терминальные и archive не считаются).

### Лимит детей (`instance.max_active`)

```json
{"instance": {"max_active": 8}}
```

- не задано (поле отсутствует) — дефолт **8**;
- `0` — создание детей **запрещено**;
- `-1` — **без лимита**;
- `N > 0` — не более N «активных» (requested|creating|active) в проекте.

Проверяется при заявке (CLI/pins/web) и повторно воркером (заявка сама
себя не считает). Завершённые/merged/deleted не считаются.
