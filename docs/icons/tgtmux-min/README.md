# tgtmux icons — minimal lossless runtime

22 иконки 32×32 (11 знаков × light/dark), один WebP-lossless спрайт
**tgtmux-sprite.webp** 352×64, **1888 B**.
Fallback — отдельные `*_32.webp` (3800 B всего).

## Раскладка

Ряд 0 — light, ряд 1 — dark; столбцы — порядок:
codex, claude, deepseek, opencode, qwen, kimi, glm, lmstudio, omlx, gpu, generic.

`manifest.json` → `signs.<sign>.col`, `theme_rows`.

## Интеграция (CSS)

```css
.icon {
  width: 32px; height: 32px;
  background: url("tgtmux-sprite.webp") no-repeat;
  image-rendering: pixelated;
}
/* col задаётся на элементе: style="--col:4" */
[data-theme="light"] .icon { background-position: calc(var(--col) * -32px) 0; }
[data-theme="dark"]  .icon { background-position: calc(var(--col) * -32px) -32px; }
```

```html
<span class="icon" style="--col:4" title="Qwen" aria-label="Qwen"></span>
```

Fallback: `<img src="qwen_dark_32.webp" width="32" height="32" alt="Qwen">`.

## Проверка

`report.json`: pixel-equality 22/22 exact RGBA, alpha 0/255, палитра
точная; fallback 22/22. Исходные PNG и 64px — `assets/icons/tgtmux/`.
Пересборка: `python3 tests/build_tgtmux_min.py`.
