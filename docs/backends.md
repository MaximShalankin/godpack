# Backends и LiteLLM-шлюз

## Reference-конфиг и UX (E2)

- `examples/backends.example.json` — эталон multibackend-конфига без
  секретов: gateway-backend (через LiteLLM), direct-provider, локальный
  MLX; блок `proxies.litellm` с env-плейсхолдерами. Копируйте нужные
  блоки в `~/.godpack.json` (права 0600; секреты — только там или в env
  прокси, никогда в репозитории).
- **UX переключения:** `/backend <name>` в Telegram-топике сессии или
  `godpack backend` в CLI; шапка ответа показывает активный backend и
  peak-окна (`peak_windows` в конфиге; 🔴/🟢 в шапке).
- Проверка связки: `godpack doctor` (proxies/backends), затем `/context`
  в сессии — знаменатель окна должен соответствовать модели (см.
  `CLAUDE_CODE_MAX_CONTEXT_TOKENS` ниже).

## Градация «провайдер → модель»

У провайдера бывает несколько моделей (qwen → flash/max/qwen4). Вместо
копий бэкенда с дублированным токеном — блок `models` внутри бэкенда:

```json
"backends": {
  "qwen": {
    "ANTHROPIC_BASE_URL": "https://…", "ANTHROPIC_AUTH_TOKEN": "…",
    "ANTHROPIC_MODEL": "qwen3.7-plus",
    "models": {
      "flash": {"ANTHROPIC_MODEL": "qwen3.8-flash",
                "CLAUDE_CODE_MAX_CONTEXT_TOKENS": "240000"},
      "max":   {"ANTHROPIC_MODEL": "qwen3.8-max"},
      "qwen4": {"ANTHROPIC_MODEL": "qwen4"}
    }
  }
}
```

- `models.<alias>` — ТОЛЬКО оверрайды поверх env бэкенда (модель,
  HAIKU/SONNET-алиасы, лимиты `CLAUDE_CODE_*`); токен/base_url
  наследуются.
- Адресация: `/backend qwen/flash`, `session.backend = "qwen/flash"`,
  web UI (выбор в настройках/спавне/расписании). Голый `qwen` —
  дефолтная модель бэкенда, как раньше.
- Peak-окна остаются на уровне бэкенда и наследуются всеми моделями.
- Неизвестный alias — WARNING в лог загрузки (warn-only),
  не падает. Конфиги без `models` работают бит-в-бит как раньше.

## Env-ключи backend'а

- `ANTHROPIC_BASE_URL`/`ANTHROPIC_AUTH_TOKEN` — endpoint и ключ.
- `ANTHROPIC_MODEL` + `ANTHROPIC_DEFAULT_{HAIKU,SONNET,OPUS}_MODEL` —
  model-маппинг; недостающие ярусы дозаполняются из SONNET/HAIKU при
  спавне (`NormalizeAnthropicModels`) — одинаково на host и
  в контейнере.
- `CLAUDE_CODE_MAX_CONTEXT_TOKENS` — окно контекста для gateway-моделей,
  которых CLI не знает (`glm-5.1`, `k3` и т.п.): без него CLI пишет
  «doesn't recognize the model … assumes a context window of 200k»
  (chess_sim C4). Значение — реальное окно модели (напр. 204800 для
  GLM). Ключ проброшен в KnownAnthropicKeys — можно задавать и в env
  backend'а, и в пользовательском окружении.

## Режимы

- **gateway** — backend смотрит на локальный LiteLLM
  (`http://127.0.0.1:4000`); провайдер-ключи лежат в
  `~/.godpack.json` → `proxies.litellm.env`, а backend несёт только
  LiteLLM master key.
- **direct** — backend с прямым provider URL/токеном (как раньше).
  `proxy_direct_backends` — явный список direct-backend'ов (сейчас
  `["omlx"]`).
- **orphan** — backend с loopback URL, для которого нет прокси;
  `doctor` и preflight показывают ошибку, сессия не стартует молча.

Конфиг:

```json
"backends": {
  "kimi": {
    "ANTHROPIC_BASE_URL": "http://127.0.0.1:4000",
    "ANTHROPIC_AUTH_TOKEN": "<LITELLM_MASTER_KEY>",
    "ANTHROPIC_MODEL": "k3[1m]",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL": "kimi-k2.6"
  }
},
"proxies": {
  "litellm": {
    "command": "~/.venvs/litellm/bin/litellm",
    "args": ["--config", "~/.godpack-services/litellm.yaml",
             "--host", "127.0.0.1", "--port", "4000"],
    "env": {
      "LITELLM_MASTER_KEY": "<master>",
      "DS_API_KEY": "<provider key>",
      "KIMI_API_KEY": "<provider key>",
      "GLM_API_KEY": "<provider key>",
      "QWEN_API_KEY": "<provider key>",
      "GPU_API_KEY": "<provider key>",
      "LMSTUDIO_API_KEY": "<provider key>"
    },
    "health_url": "http://127.0.0.1:4000/health/liveliness",
    "start": "manual"
  }
},
"proxy_direct_backends": ["omlx"]
```

## Production-шлюз

`~/.godpack-services/litellm.yaml` — каталог моделей. Обязательные
настройки:

- `model_info.supported_endpoints: ["/v1/chat/completions", "/v1/messages"]`
  — native passthrough без трансляции;
- `model_info.cache_control_ttl: true` — сохраняет 1h-кэш;
- `general_settings.forward_client_headers_to_llm_api: true` — иначе
  Claude Code теряет `anthropic-beta`;
- `litellm_settings.callbacks: ["prometheus"]` + `prometheus_client` —
  `/metrics/` (Bearer);
- провайдер-ключи — только `os.environ/...`, значения в
  `proxies.litellm.env`.

Живой состав: gateway `ds`, `glm`, `google`, `kimi`, `qwen`, `gpu`,
`lmstudio`; direct `omlx`. Claude-сессии получают backend env через
`--settings`, поэтому `/backend` показывает `via litellm: …`.

## Процесс и launchd

- LaunchAgent `com.godpack.litellm` (`RunAtLoad`/`KeepAlive`) запускает
  `~/bin/godpack proxy run litellm` — foreground-wrapper, который пишет
  state `managed_by=launchd` и `exec`'ит LiteLLM. Секретов в plist нет.
- `proxies.litellm.start=manual`: listener не спавнит дубль, а adopt'ит
  launchd-процесс; надзор за ним — launchd.
- `proxy stop litellm` отказывается — используйте
  `godpack platform ensure-job com.godpack.litellm --restart`
  (или `launchctl kickstart -k gui/$(id -u)/com.godpack.litellm`).
- **Единый владелец launchd-хирургии:** все скрипты
  (deploy.sh, litellm-*, deploy_mini.sh) рестартуют job'ы через
  `godpack platform ensure-job <label> [--plist P] [--restart]
  [--domain gui|system] [--sudo]` — bootout → ожидание домена →
  bootstrap с ретраями → kickstart внутри `internal/platform.EnsureJob`.
  Гейт деплоя: `godpack platform check-proxy-jobs` (job'ы в домене +
  health-порты launchd-managed proxy); те же проверки — в `doctor`.
- Логи: `~/.godpack-logs/litellm-launchd.log` (launchd),
  `~/.godpack-logs/proxies/litellm.log` (state/CLI).

## Глобальный Claude

`~/.claude/settings.json` переведён на шлюз: base `127.0.0.1:4000`,
master key, `glm-5.1` (haiku `kimi-k2.6`). Это покрывает one-shot в
личке и внешний `claude`; снимок —
`~/.godpack-logs/canary-guard/settings.pre-litellm.json`.

## Google (Gemini)

Ключ — только `GEMINI_API_KEY` в `proxies.litellm.env` (live: ключ
владельца из `.env_tmp`, файл 0600 и в `.gitignore`); в YAML —
`os.environ/GEMINI_API_KEY`. Модель `gemini-4-carbon` идёт через
LiteLLM **переводом** Anthropic Messages ↔ Gemini (не native
passthrough), поэтому `supported_endpoints` для неё не нужен.

```bash
GEMINI_API_KEY=... scripts/litellm-add-google.sh
# скрипт добавит backends.google, proxies.env.GEMINI_API_KEY,
# deployment в litellm.yaml и kickstart launchd (--no-restart для scratch)
~/bin/godpack proxy status litellm
curl -s -H "Authorization: Bearer $MASTER" http://127.0.0.1:4000/v1/models
```

Слоты `backends.google` — все `gemini-4-carbon`; `DISABLE_PROMPT_CACHING=1`.
Проверка после ключа: `/v1/messages`, tool_use, streaming, thinking,
scratch Claude-сессия `google`. Ключ не печатать; backup YAML/конфига
создаётся скриптом.

## Эксплуатация

```bash
~/bin/godpack proxy list
~/bin/godpack proxy status litellm
~/bin/godpack proxy logs litellm --tail 100
~/bin/godpack doctor | grep proxies
launchctl print gui/$(id -u)/com.godpack.litellm
```

## Откат/dead hand

- `scripts/litellm-prepare-direct-rollback.sh` — **до переезда** снимает
  direct-снимок `godpack.direct-rollback.json`; после переезда скрипт
  откажется (снимок надо иметь заранее).
- `scripts/litellm-canary-guard.sh snapshot|arm <ttl>|commit|restore` —
  во время конфиг-канарейки: health-fail/TTL → восстановление конфига
  и `kickstart` listener.
- `scripts/litellm-rollback-direct.sh` — аварийный возврат на прямые
  backend'ы: `install-litellm-launchd.sh uninstall` (снимает plist,
  иначе KeepAlive вернёт шлюз), восстановление `settings.pre-litellm.json`
  и direct-снимка, `kickstart` listener. Если dedicated-снимок не снят
  (забыли prepare) — фолбэк на canary-бэкап `godpack.json.bak`, но только
  если он direct (без `proxies`); gateway-бэкап отклоняется.
- `scripts/tests/litellm-rollback-e2e.sh` — воспроизводимый scratch-тест
  prepare → switch-global → canary snapshot/arm/commit/restore →
  rollback-direct: temp HOME/GODPACK_HOME, фейковые launchctl/plist,
  живой конфиг и launchd не трогаются.
- `scripts/deploy.sh --rollback` — откат бинаря.

## Fallback и пул ключей

Шлюз живёт с одним deployment на модель — кончилась квота/ключ
провайдера, сессия падает. Включается идемпотентно:

```bash
scripts/litellm-fallback-apply.sh            # backup + router_settings + рестарт
scripts/litellm-fallback-apply.sh --dry-run  # показать/провалидировать без записи
scripts/litellm-fallback-apply.sh --rollback # вернуть последний .bak.fallback-*
```

После рестарта launchd-агента скрипт ждёт `/health/liveliness`
(`GODPACK_LITELLM_HEALTH`, таймаут `GODPACK_FALLBACK_HEALTH_TIMEOUT=60`);
если шлюз не поднялся — dead-hand возвращает backup и рестартует, exit 1
(`--no-guard` отключает; при `--no-restart` guard не запускается). Для
live-переезда поверх этого — обычный `litellm-canary-guard.sh` (конфиг
godpack) + `--rollback` YAML.

Политика (`router_settings.fallbacks`, ацикличная):
`k3 / kimi-k2.6 / qwen* → glm-5.1 → deepseek-flash`, `glm-4.7-flash →
deepseek-flash`. Плюс `num_retries: 1`, `retry_after: 1`, `timeout: 600`,
`allowed_fails: 3`, `cooldown_time: 60`. Блок ограничен маркерами
`# >>> godpack fallback` — правьте через скрипт, иначе
apply откажется перезаписывать чужой `router_settings`.

**Возможности.** Каждый deployment аннотируется
`model_info.godpack_capabilities` (`["text","tools"]`, у Gemini +
`"vision"`). Валидатор `scripts/litellm-fallback-validate.py` (PyYAML из
LiteLLM venv) проверяет: цели существуют, в пуле одинаковые возможности,
fallback **не понижает** возможности (vision-модель не падает в
text-only) и граф без циклов. Vision-модели задаются через
`GODPACK_VISION_MODELS` (по умолчанию `gemini-4-carbon`).

**Пул ключей.** Duplicate deployment с тем же `model_name` и другим
`os.environ/...`:

```bash
# ключ уже в ~/.godpack.json -> proxies.litellm.env
scripts/litellm-pool-add.sh --model k3 --key-env KIMI_API_KEY_2
```

Скрипт дублирует deployment, проверяет наличие ключа в proxies.env,
валидирует и рестартит; повторный запуск — no-op.

**Наблюдаемость.** `internal/proxy` поллит `/metrics/` (Bearer master
key) и диффит `litellm_deployment_{successful,failed}_fallbacks_total`
(счётчики Prometheus-клиента получают суффикс `_total`). Дельта →
eventlog-сессия `gateway` (`~/.godpack-logs/events/<sid>.jsonl`):
`gateway fallback: k3 → glm-5.1`, meta `requested_model`/
`fallback_model`/`outcome`/`count`. Baseline —
`~/.godpack-logs/gateway/fallback-counters.json`; рестарт LiteLLM
(счётчики уменьшились) сбрасывает baseline без фиктивных событий.

**Тесты:** `bash scripts/tests/litellm-fallback-validate.sh` (фикстуры:
vision-mismatch, цикл, пул с разными возможностями, missing target,
apply/idempotency/rollback) и `bash scripts/tests/litellm-fallback-e2e.sh`
(scratch LiteLLM + echo upstream: primary 401 → fallback 200, метрика
`successful_fallbacks`, 2 deployment одного `model_name` в `/model/info`,
пул с одним мёртвым ключом — все запросы 200 за счёт retry на живой
deployment).

## Виртуальные ключи per-backend

Общий master key в `backends.*.ANTHROPIC_AUTH_TOKEN` давал любому
носителю filtered config (контейнерная сессия) доступ ко ВСЕМ моделям
шлюза — кросс-модельная квота. Фикс: виртуальный ключ LiteLLM на
backend с allowlist его моделей; master остаётся только в
`proxies.litellm.env` (управление шлюзом, host).

**БД ключей.** Виртуальные ключи требуют БД (prisma, postgresql-only):
контейнер `godpack-litellm-db` (postgres:16-alpine, порт 127.0.0.1:5432,
volume `~/.godpack-services/litellm-db` 0700, пароль
`~/.godpack-services/litellm-db.pass` 0600 — генерится при первом
ensure). Lifecycle — godpack: `proxy.PreSpawn` (internal/proxy) делает
`container.EnsureLitellmDB` fail-closed перед любым (пере)спавном
шлюза, **если в `proxies.litellm.env` есть `DATABASE_URL`** — без неё
ничего не поднимается (текущий прод). Health — строка `litellm-db` в
`godpack doctor` (секция proxies). Смена спеки (образ/порт/volume) =
пересоздание контейнера по fingerprint-label, данные в volume
переживают recreate. Потеря volume = потеря ключей → перевыпуск:
`litellm-keys.sh generate --all` (alias занят → revoke+regenerate) +
`migrate`.

**Tooling — `scripts/litellm-keys.sh`:**

```bash
scripts/litellm-keys.sh generate --all [--strict] [--dry-run]
scripts/litellm-keys.sh list
scripts/litellm-keys.sh revoke <backend|--all> [--dry-run]
scripts/litellm-keys.sh migrate [--dry-run]     # backends → per-backend ключи
scripts/litellm-keys.sh migrate --rollback      # вернуть последний backup
```

- Allowlist backend'а = его `ANTHROPIC_*MODEL*`/`SUBAGENT_MODEL` env
  (суффикс `[1m]` отрезается) ∩ `model_list` шлюза **+ fallback-цепочка**
  из `router_settings` (иначе fallback'и для scoped-ключа
  отказывают 403 — проверено на spike; `--strict` отключает).
- Backend'и не на этом шлюзе (omlx → :8001) пропускаются.
- Идемпотентно по alias `godpack-backend-<name>`: LiteLLM значение
  ключа не отдаёт (token хэширован), поэтому сгенерированные ключи
  лежат в state `~/.godpack-services/litellm-keys.json` (0600) —
  источник для migrate. Alias есть, а state нет → revoke+regenerate.
- `migrate` — 0600 backup `~/.godpack.json.bak.keys-<ts>`, откат =
  `--rollback`. Filtered config контейнеров копирует env backend'а как
  есть (writeContainerConfig) — код контейнеров не меняется.

**Заметки по миграции прода (ручной шаг):**

1. В venv шлюза нужен пакет `prisma` (`pip install prisma` +
   `prisma generate --schema …/litellm/proxy/schema.prisma`) — иначе
   при наличии `database_url` шлюз не стартует («prisma CLI neither on
   PATH nor importable», «run 'prisma generate' first»).
2. `litellm.yaml`: `general_settings.database_url: os.environ/DATABASE_URL`;
   `proxies.litellm.env.DATABASE_URL` — из `container.LitellmDBSpec.DatabaseURL()`
   (пароль из passfile). Первый старт с БД — дольше обычного
   (prisma migrate deploy, на spike ~30-60с).
3. Master key продолжает работать параллельно (сосуществование
   проверено) — миграция backend'ов не блокирует host-сессии.
4. После migrate: `grep` master'а по filtered config контейнеров не
   должен находиться; откат = `migrate --rollback`.

## Ограничения

- Hot reload LiteLLM нет: правка `litellm.yaml` требует рестарта
  `launchctl kickstart -k …`.
- Container-сессии с gateway-backend пока не поддерживаются (P3);
  host.docker.internal проверен на Docker Desktop 28.0.4.
- Прямая правка `~/.godpack.json` при живом listener может быть
  перезаписана config store — останавливайте listener на время правки.
