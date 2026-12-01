# LiteLLM pre-flight (P0)

**Status:** DONE — P0 evidence 2026-11-20; production — `docs/backends.md`.
**Полигон:** LiteLLM 1.110.2 в `~/.venvs/litellm`, scratch-конфиг
`$TMPDIR/godpack-litellm-preflight/config.yaml` (`scripts/litellm-preflight/run.sh`),
порт `127.0.0.1:4010`. На момент замеров живой `~/.godpack.json` и
listener не трогались; позже переезд выполнен отдельно. Секреты — только
в env процесса; в документе их нет.

## Что уже проверено

| # | Проверка | Результат |
|---|---|---|
| E1 | Старт, память, health, `/v1/models` | старт ~5 с; RSS ~433–438 MB; `/health/liveliness` = `"I'm alive!"`; `/v1/models` отдаёт все `model_name` |
| E2/E14 | Auth-матрица через echo-upstream | upstream получает **deployment key** при клиентских `Authorization: Bearer <master>`, `x-api-key: <master>`, обоих сразу, `x-litellm-api-key`; master key не форвардится |
| E3 | Маршрутизация/имена | `model` в теле не переписывается; `slash/model` работает; `api_base` с trailing `/` и `/v1` нормализуются в `/v1/messages`; `/anthropic` → `/anthropic/v1/messages`; неизвестная модель → HTTP 400 (fail-closed) |
| E3/E18 | `[1m]`-суффикс | реальный `claude -p --model 'k3[1m]'` через прокси: `is_error:false`, result `OK`, cache_read 1024 |
| E4 | Протокол | ds/glm/kimi (`k3`, `kimi-k2.6`)/qwen3.7-plus/lmstudio `qwen/qwen3.8-27b` — HTTP 200; ds отдаёт `thinking`-блок с `signature`; tool_use (`get_weather`) — glm/ds; streaming SSE — glm; usage с cache/thinking |
| E5 | `cache_control` | без `cache_control_ttl` upstream видит `{"type":"ephemeral"}`; с флагом — `{"type":"ephemeral","ttl":"1h"}` |
| E7 | Реальный Claude CLI | `claude -p` через прокси на `deepseek-flash`, `k3[1m]`, `qwen38-nvfp4` и lmstudio `qwen/qwen3.8-27b` — `is_error:false`, usage корректен; lmstudio ответил с лишним текстом (модель), но запрос/поток/usage в порядке |
| E4/E7 | gpu-туннель | после подъёма upstream: `/v1/messages` 200 (`qwen38-nvfp4`), thinking+text, tool_use `get_weather`, SSE streaming; реальный `claude -p` — `is_error:false`, result `OK` |
| — | omlx | **не трогаем** (решение владельца 2026-11-20): остаётся direct/вне миграции; lmstudio проверен и работает |

## Конфиг, на котором проверялось

```yaml
model_list:
  - model_name: deepseek-flash
    litellm_params:
      model: openai/deepseek-flash
      api_base: https://api.deepseek.com/anthropic
      api_key: os.environ/DS_API_KEY
    model_info:
      supported_endpoints: ["/v1/chat/completions", "/v1/messages"]
      cache_control_ttl: true

  - model_name: glm-5.1
    litellm_params:
      model: openai/glm-5.1
      api_base: https://api.z.ai/api/anthropic
      api_key: os.environ/GLM_API_KEY
    model_info:
      supported_endpoints: ["/v1/chat/completions", "/v1/messages"]
      cache_control_ttl: true

litellm_settings:
  callbacks: ["prometheus"]  # иначе /metrics 404; нужен prometheus_client

general_settings:
  master_key: os.environ/LITELLM_MASTER_KEY
  # Claude Code шлёт anthropic-beta; без флага LiteLLM его теряет.
  forward_client_headers_to_llm_api: true
```

Ключи провайдеров передаются только через env (`os.environ/...`).
Для native passthrough deployment'ы объявляются как `openai/<model>` с
`api_base` провайдерского Anthropic-endpoint и
`model_info.supported_endpoints: ["/v1/messages"]`.

## Что показал echo-upstream (E14)

Маленький stdlib HTTP-сервер принимал `/v1/messages`, писал
заголовки/тело в JSONL и возвращал валидный Anthropic-ответ. Для
клиентских вариантов (Bearer master, `x-api-key`, оба,
`x-litellm-api-key`) upstream **во всех случаях** видел
`Authorization: Bearer <deployment key>`, а не master. Это закрывает
главный blocker V1 ревью v3 на проверенной версии. E14 остаётся
регресс-тестом при апгрейде LiteLLM.

## Batch 2 (E14–E23, 2026-11-20)

| # | Проверка | Результат |
|---|---|---|
| E14 | real `claude -p` против echo-upstream | result `echo`; upstream получил deployment key, master key отсутствует; `anthropic-version` есть |
| E15 | usage-паритет direct vs proxy | ds/glm/qwen/lmstudio/gpu — `input_tokens` совпадает; kimi — второй (proxy) вызов попал в prompt cache: `input_tokens=0 + cache_read=91` против direct `91+0`, сумма та же; output-токены недетерминированы (температура) |
| E16 | thinking/signature round-trip | ds: turn1 возвращает thinking+signature; turn2 с этим блоком — HTTP 200, ответ `DONE`, signature принята |
| E17 | parallel tools / MCP-подобные схемы | ds/glm: два `tool_use` в одном ответе (`get_weather`, `get_time`), `stop_reason=tool_use` |
| E18 | `anthropic-beta` | **без `general_settings.forward_client_headers_to_llm_api: true` beta-заголовки теряются**; с флагом `anthropic-beta` доходит до upstream; `anthropic-version` остаётся 2023-06-01 (для другого — `x-pass-anthropic-version`) |
| E12 | `/metrics` | без callback — 404; с `litellm_settings.callbacks: ["prometheus"]` и `prometheus_client==0.20.0` — `/metrics/` 307→200 с Bearer; есть request/latency/tokens/spend/cache-метрики |
| E8/E22 | restart/in-flight | SIGTERM — graceful drain: стрим завершился с `message_stop`, простой после drain; SIGKILL — стрим оборвался (`curl: (52)`, 0 байт), после рестарта запрос 200 |
| E9 | контейнеры | Docker Desktop 28.0.4: `host.docker.internal:4010` из alpine достигает прокси, слушающего **127.0.0.1**; LAN-прослушивания нет |
| E21 | конкурентность | 8 параллельных `/v1/messages` через echo — все 200 |
| E23 | redaction | значения master/provider-ключей не найдены в preflight-логах/out/err/json/metrics (counts=0) |
| E10 | opencode serve/API | **green через `opencode serve` + `/session/{id}/prompt_async`**: provider в **глобальном** `~/.config/opencode/opencode.json`, `baseURL=http://127.0.0.1:4010/v1` (SDK добавляет `/messages`), model ref `{providerID, modelID}` в 1.19.3 (godpack client `id` исправлен на `modelID`). Assistant `OK`, tokens/cache, прокси получил `POST /v1/messages` 200. `opencode run` CLI зависает на init — не путь godpack (serve/attach — путь) |

## Batch 3 (E6/E19/E20, 2026-11-20)

| # | Проверка | Результат |
|---|---|---|
| E6 image | 1×1 red PNG, direct vs proxy | оба HTTP 200, text `Red` — image-блок проходит без изменений |
| E6 PDF | minimal PDF `document` block | direct и proxy 400 с одинаковым сообщением: DeepSeek требует Files API (`file`/`text` source), base64 PDF не поддержан — это ограничение провайдера, не шлюза |
| E6 long context | 112 523 символа в ds | direct input 25 036; proxy input 204 + cache_read 24 832 = 25 036, HTTP 200 — паритет и pass-through |
| E19 slots | все модельные env gateway-backend'ов | все значения (после снятия `[1m]`) присутствуют в `/v1/models`: ds, glm-5.1, glm-4.7-flash, k3, kimi-k2.6, qwen3.7-plus, qwen/qwen3.8-27b, qwen38-nvfp4 |
| E19 glm-4.7-flash | реальный запрос через прокси | HTTP 429: «GLM Coding Plan package has expired» — аккаунт/план, не LiteLLM; остальные слоты проверены |
| E20 401 | upstream echo-401 | клиент 401, **1** upstream-вызов, тело ошибки прокинуто (обёрнуто LiteLLM) |
| E20 429 | upstream echo-429 | клиент 429, **3** upstream-вызова — LiteLLM по умолчанию ретраит 429 дважды |
| E20 500 | upstream echo-500 | клиент 500, **3** upstream-вызова — те же 2 ретрая; тело ошибки прокинуто |

## Критические настройки LiteLLM

- `general_settings.forward_client_headers_to_llm_api: true` — иначе
  `anthropic-beta` от Claude Code не доходит до провайдера.
- `litellm_settings.callbacks: ["prometheus"]` + пакет
  `prometheus_client==0.20.0` — иначе `/metrics` 404; эндпоинт требует
  Bearer (307 на `/metrics/`).
- `model_info.supported_endpoints: ["/v1/chat/completions",
  "/v1/messages"]` — включает native passthrough.
- `model_info.cache_control_ttl: true` — сохраняет 1h-кэш.
- LiteLLM слушает `127.0.0.1`; на Docker Desktop 28.0.4
  `host.docker.internal` до него доходит, LAN-порт не открывается.
- opencode: provider нужен в **глобальном** config (serve не читает
  project `.opencode/opencode.json`); `baseURL` — с `/v1`; model ref —
  `{providerID, modelID}`; `opencode run` CLI не использовать, путь —
  `serve` + API (как у godpack).

## Закрыто после preflight

- **E13** — выполнено в P2: provider-ключи в `proxies.env`, esllimits
  dual-read, rollback снимки/скрипты; live canary kimi/ds/glm/qwen/gpu/
  lmstudio зелёный.
- **E11/P5** — launchd `com.godpack.litellm` + global settings, внешний
  `claude -p` проверен.
- E6/E19/E20 закрыты в batch 3; glm-4.7-flash ждёт продления плана
  z.ai (HTTP 429 — аккаунт, не шлюз).

## Выводы на сейчас

1. Native passthrough пригоден для всех проверенных Anthropic-
   совместимых провайдеров; протокол (tools/thinking/streaming/cache)
   сохраняется.
2. Master key не уходит upstream на 1.110.2; версия пинится.
3. `model` не переписывается: имена `model_name` должны совпадать с
   upstream; `[1m]` срезает Claude CLI; слэши и trailing slash
   обрабатываются.
4. `cache_control_ttl: true` обязателен, если нужен 1h-кэш.
5. Цена: ~438 MB RSS и 5 с cold start; при global settings (D2) нужен
   launchd-managed прокси, иначе окно недоступности.
6. gpu-туннель проверен после подъёма upstream (tools/stream/CLI);
   omlx по решению владельца не трогаем — остаётся direct.
7. **Beta-заголовки требуют `forward_client_headers_to_llm_api: true`** —
   иначе Claude Code теряет context-1m/interleaved-thinking; это
   обязательная настройка P2.
8. **Метрики требуют Prometheus callback** и `prometheus_client`; без
   них `/metrics` 404.
9. **Контейнеры:** на Docker Desktop 28.0.4 loopback-прокси доступен
   через `host.docker.internal` без bind 0.0.0.0; зафиксировать версию
   и fallback direct для других окружений.
10. **Рестарт:** SIGTERM дренирует in-flight, SIGKILL рвёт стрим;
    после рестарта запросы проходят. Для config-изменений — ручной
    restart (F20).
11. **opencode** работает через `serve`/API: provider в глобальном
    config, `baseURL` с `/v1`, model ref `{providerID, modelID}`;
    `opencode run` CLI зависает на init — это не путь godpack.
12. **Image/длинный контекст** — pass-through; PDF — ограничение
    провайдера (Files API), direct/proxy ведут себя одинаково.
13. **Ретраи LiteLLM:** 429/500 по умолчанию дают 3 upstream-вызова
    (2 ретрая); 401 — один. Нужна политика `num_retries` в P2.
