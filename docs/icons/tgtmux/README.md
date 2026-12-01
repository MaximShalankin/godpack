# tgtmux pixel icons — light + dark, bronze

Набор пиксельных иконок 32×32 для web UI tgtmux (backend/harness бейджи).
Запрос: `tgtmux--i005`. Сделано по (design).

## Состав

11 знаков × 2 темы × 2 размера = 44 PNG:

`codex`, `claude`, `deepseek`, `opencode`, `qwen`, `kimi`, `glm`,
`lmstudio`, `omlx`, `gpu`, `generic` (optional).

Файлы: `<sign>_<theme>_<size>.png`, `theme ∈ {light, dark}`,
`size ∈ {32, 64}`. 64 = ровно ×2 NEAREST от 32; фон прозрачный
(RGBA, альфа 0/255); палитра точная, без сглаживания.

## Темы

| Тема | Фон UI | Палитра (flat) | Контраст к фону |
|---|---|---|---|
| light | `#ffffff` | `#B97F45 / #8B5A2B / #4E3117` | 3.40 / 5.84 / 11.83 |
| dark | `#161b22` | `#E9C08C / #C9955C / #8B5A2B` | 9.8 / 6.0 / 2.96 |

У `opencode` — отдельная 9-тоновая бронзовая палитра на тему (см.
`manifest.json → themes.*.tile_palette`). Light-рампа намеренно
темнее: светлая бронза на белом не добирает контраст; black gold не
понадобился.

## Интеграция

```html
<img class="icon theme-light-only" src="/icons/qwen_light_32.png"
     width="32" height="32" alt="Qwen" title="Qwen">
<img class="icon theme-dark-only"  src="/icons/qwen_dark_32.png"
     width="32" height="32" alt="Qwen" title="Qwen">
```

Для 64 (DPR 2) — те же имена с `_64.png` и `width/height=32`;
браузер сам выберет по `srcset`, если нужно. CSS: `image-rendering:
pixelated`; hover/active — opacity/filter, отдельных спрайтов нет.

## Проверка

`report.json` — по каждому знаку и теме: soft IoU к референсу,
компоненты, отверстия, thin_frac, 8 гейтов, `64 == 2×32`.
Все 22 пары (11 знаков × 2 темы) — **8/8**, 64 = ×2.

`contact_sheet.png` — зум (32×4, 64×2) на фонах тем;
`contact_sheet_native.png` — натуральные 32 и 64.

## Пересборка

```bash
python3 tests/build_tgtmux_icons.py
```

Исходники и лицензии — `SOURCES.md`.
