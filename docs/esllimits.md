# esllimits — лимиты подписок на e-paper

Внешний аддон godpack с собственным Go-воркером (→; запрос `base_hardware` 2026-11-20): раз в `interval_s` (по умолчанию
300 с) собирает остатки лимитов подписок **GLM** (z.ai coding plan) и
**Kimi** (kimi.com/coding), отправляет карточку на e-paper ценник
**PANDA / ETAG-525000502E** через CLI `base_hardware` и показывает
панель в web UI («Обзор»).

С в бинаре godpack кода аддона нет:

- **дисковый аддон** `~/.godpack-addons/esllimits/` — манифест
  (capabilities `worker`+`panels`, пины, схема настроек) и `panel.js`;
- **внешний воркер** — отдельный бинарник (репо-заготовка
  `godpack-addon-esllimits`, модуль `worker/` со своим `go.mod`, только
  stdlib): цикл сбора, вызов e-paper, обмен с ядром по REST+SSE
  (рецепт — docs/addons.md «Внешний Go-воркер»).

Контракт пинов и e-paper-флоу сохранены 1:1 с внутренней версией.

## Установка

```bash
# 1. аддон (manifest + панель)
godpack addons install <git-url godpack-addon-esllimits>
#    или вручную: скопировать manifest.json и panel.js в
#    ~/.godpack-addons/esllimits/

# 2. воркер: собрать и поставить LaunchAgent
cd godpack-addon-esllimits/worker && go build -o esllimits-worker .
godpack addons services install esllimits --bin "$PWD/esllimits-worker"

# headless-хост (mac mini без графического логина):
# пользовательские домены launchd там не работают — ставим LaunchDaemon
# (нужен sudo -n; лог — /var/log/godpack-addon-esllimits.log)
godpack addons services install esllimits --bin "$PWD/esllimits-worker" --system
```

LaunchAgent `com.godpack.addon.esllimits` (RunAtLoad + KeepAlive)
получает env `GODPACK_UI_PORT` из конфига ядра; лог воркера —
`~/.godpack-addon-esllimits.log`. С `--system` — LaunchDaemon в
`/Library/LaunchDaemons` (root:wheel 644, system-домен, `GODPACK_HOME`
в env обязателен — демон звётся от root), лог —
`/var/log/godpack-addon-esllimits.log`. Снятие —
`godpack addons services remove esllimits` (домен угадывается по
наличию plist'ов). Флаги воркера: `-ui`
(адрес ядра, перекрывает env), `-token-file`, `-config` (путь к
`~/.godpack.json` — только за ключами провайдеров), `-no-display`
(опрос без e-paper), `-once` (один цикл и выход — отладка).

## Источники данных

Куки и скрейпинг дашбордов не нужны — оба провайдера отдают квоту по
ключу API (проверено живыми ключами 2026-11-20):

| Провайдер | Endpoint | Ответ |
|-----------|----------|-------|
| GLM | `GET https://api.z.ai/api/monitor/usage/quota/limit` | `data.limits[]`: окна `(unit=3,number=5)` = 5ч и `(unit=6,number=1)` = 30д; `percentage` — **использовано**; `nextResetTime` — epoch ms |
| Kimi | `GET https://api.kimi.com/coding/v1/usages` | `usages.limit_5h` / `limit_7d` c `used_ratio` и `reset_time`; легаси-агрегат `usage{limit,remaining}` — фолбэк |

Токены (не логируются) воркер читает из `~/.godpack.json` **на каждом
цикле** (ротация ключа подхватывается без рестарта):

- **Gateway (штатный режим после):** backend привязан к
  LiteLLM → provider-ключ берётся из `proxies.<name>.env`:
  `KIMI_API_KEY` / `GLM_API_KEY`. Токен в `backends.*` там — LiteLLM
  master key, провайдеру его отдавать нельзя; при отсутствии ключа
  источник показывает явную ошибку, а не молчаливый прочерк.
- **Direct (без шлюза):** **Kimi** — `backends.kimi.ANTHROPIC_AUTH_TOKEN`;
  **GLM** — `backends.glm.ANTHROPIC_AUTH_TOKEN`, иначе активный глобальный
  бэкенд `~/.claude/settings.json` → `env.ANTHROPIC_AUTH_TOKEN`, но
  только при `env.ANTHROPIC_BASE_URL` на `api.z.ai` — иначе там токен
  другого провайдера.

URL обоих источников оверрайдится настройками `glm_url` / `kimi_url`
(смена формата ответа — уже правка парсера, `worker/sources.go`).

## Контракт с base_hardware (send-limits)

```
<base>/.venv/bin/python <base>/scripts/esl_ctl.py send-limits --json -
```

- `<base>` — путь сессии `base_hardware` из реестра ядра (имя
  настраивается); воркер берёт его из `GET /api/sessions` (кэш +
  обновление по SSE `in.sessions.snapshot`), а не читает конфиг напрямую.
- Нет venv → `python3`. Таймаут — `send_timeout_s` (кадр ~20–30 с).
- JSON на stdin (рендер карточки делает base_hardware):

```json
{
  "updated": "20.11 10:30",
  "providers": [
    {"name": "GLM 5h",  "left_pct": 90, "detail": "reset 14:00"},
    {"name": "GLM 30d", "left_pct": 22, "detail": "reset 23.11"},
    {"name": "KIMI 5h", "left_pct": 96, "detail": "reset 12:42"},
    {"name": "KIMI 7d", "left_pct": 39, "detail": "reset 24.11"}
  ],
  "footer": "godpack"
}
```

Окно с ошибкой источника идёт как `{"name": "KIMI", "error": "…"}` —
на экране красный блок `ERR` с пустым баром. `left_pct` — сколько
**осталось**, 0–100.

Сколько строк реально видно на экране (рендер base_hardware, дизайн
028 / baseline A, 2026-11-20): CLI принимает **до 3 провайдеров**
(большее — ошибка валидации), воркер шлёт самые критичные (по
возрастанию остатка, прочерки ошибок — в конце). Рендер дальше
**свёртывает окна одного провайдера до худшего** (`min left_pct`, имя
сохраняет окно: `GLM 30d`), `detail` не отрисовывается (9 px не
читаются) — поле можно слать, оно игнорируется. Фактически на экране
2 строки с иконками GLM/KIMI; все окна видны в панели web UI.

## Когда уходит кадр (батарея CR2450)

- данные изменились (хэш только `providers`, минутная метка `updated`
  в сравнении не участвует);
- раз в `force_cycles` циклов даже без изменений (по умолчанию 12 ≈ раз
  в час при 300 с; `0` — отключить);
- ручной refresh из панели (`out.esllimits.refresh`, payload
  `{"display": true}` — по умолчанию).

Кадры сериализованы (BLE-подключение одно): если отправитель занят,
новый кадр не копится — состояние `busy-skip` видно в панели, следующий
цикл решит сам.

## Пины

| Пин | Kind/Mode | Смысл |
|-----|-----------|-------|
| `in.esllimits.snapshot` | in/state | Снапшот воркера: `rows` (provider/window/left_pct/detail/error), `sources` (ok/error + время), `display` (state/last_ok/last_error/frames/target), `updated`, `at`, `cycle`. Формат payload не изменился с внутренней версии |
| `out.esllimits.refresh` | out/call | Ручной цикл: реле ядра ставит вызов в очередь воркера и отвечает квитанцией `{"queued":true,"call_id":…}` после pickup; свежий снапшот приходит emit'ом `in.esllimits.snapshot` (SSE). Воркер не подключён → ошибка «воркер аддона esllimits не подключён» в пределах `timeout_ms` |

Пинов у ядра нет в коде: оба регистрируются как advisory-гранты из
`pins.provides` дискового манифеста при скане `~/.godpack-addons`
(домен = id аддона). Панель получает данные только через
`api.state('in.esllimits.snapshot', cb)` — HTTP-поллинга нет.

## Настройки (`addons.esllimits.settings`, форма в «Аддоны»)

| Ключ | Тип | Дефолт | Смысл |
|------|-----|--------|-------|
| `interval_s` | int | 300 | период опроса, 60–86400 |
| `force_cycles` | int | 12 | периодический кадр каждые N циклов; 0 = только по изменению |
| `send_timeout_s` | int | 180 | таймаут CLI экрана |
| `base_hardware_session` | string | `base_hardware` | имя сессии в реестре |
| `glm_enabled` / `kimi_enabled` | bool | true | отключение провайдера |
| `glm_url` / `kimi_url` | string | — | оверрайд endpoint'ов |
| `esl_address` | string | — | адрес целевого экрана (base_hardware): при парке >1 устройства обязателен — автопоиск падает («несколько устройств») или бьёт в чужой экран; адрес последнего кадра виден в `display.target`. **macOS:** это CoreBluetooth UUID из `esl_ctl.py discover` (не MAC — bleak под macOS MAC не показывает); Linux — MAC |

Воркер перечитывает настройки и переключатель `addons.esllimits.enabled`
через `GET /api/addons/<id>/settings` каждый цикл — хот-тоггл без
рестарта (выключенный аддон не опрашивает провайдеров; latency
переключения ≤1 мин). Выключенный провайдер исчезает из панели и
карточки.

## Отказоустойчивость

- Listener не поднят при старте воркера → ретраи `GET /api/health`
  (2 с) до готовности; вызовы ядра за это время не теряются (реле
  отвечает «не подключён» только после своего таймаута).
- Источник недоступен/битый/нет токена → строка-прочерк + состояние в
  панели; остальные источники и кадр живут.
- Экран/CLI недоступен (BLE, нет сессии, таймаут, падение скрипта) →
  `display.state=error`, stderr (хвост) в `last_error`; опрос
  продолжается, шторма повторов нет (кадр не чаще цикла).
- Воркер упал → KeepAlive LaunchAgent перезапускает; очередь вызовов
  ядра at-most-once (вызов, забранный упавшим воркером, теряется —
  панель покажет следующий снапшот по расписанию).
- Токены не логируются и не попадают в снапшот/ошибки.

## BLE на macOS

Экран пишется subprocess'ом **воркера** (отдельный LaunchAgent), а не
listener'а. CoreBluetooth может спросить разрешение Bluetooth у
процесса-воркера — бинарник воркера стоит подписать стабильной
codesign-identity (как godpack, `GODPACK_SIGN_ID`), тогда грант
переживает пересборки; без подписи macOS может переспрашивать после
каждой замены бинаря. Если из демона BLE не поднимется — диагностика
придёт в `display.last_error` из stderr `esl_ctl.py` (разбирает
base_hardware), обход — запуск воркера (или самого CLI) из
пользовательской сессии.

## Отладка

```bash
godpack addons list                                     # external + capabilities
godpack pins list --offline --domain esllimits          # advisory-пины из манифеста
godpack pins call out.esllimits.refresh '{}'            # ручной цикл (через реле)
tail -f ~/.godpack-addon-esllimits.log                  # лог воркера (LaunchAgent)
launchctl print gui/$(id -u)/com.godpack.addon.esllimits
esllimits-worker -once -no-display                      # один цикл без e-paper
```

Панель — «Обзор» → «Лимиты подписок» (живой снапшот через SSE).
