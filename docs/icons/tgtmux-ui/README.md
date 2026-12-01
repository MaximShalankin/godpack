# tgtmux UI icons — navigation/actions, light + dark

25 знаков, 32px cell, bronze; один lossless спрайт
`tgtmux-ui-sprite.webp` 800×64 (**3202 B**) +
fallback WebP (7498 B). 16px preview — `contact_sheet_16.png`.

Порядок столбцов — `manifest.order`; ряд 0 — light, 1 — dark;
`manifest.signs.<sign>.col`.

```css
.icon { width:16px; height:16px; background:url("tgtmux-ui-sprite.webp") no-repeat;
        image-rendering:pixelated; }
[data-theme=light] .icon { background-position:calc(var(--col)*-32px) 0; }
[data-theme=dark]  .icon { background-position:calc(var(--col)*-32px) -32px; }
```

Проверка: 25×2 = 50/50 гейтов 8/8; pixel-equal 50/50; 64 = ×2.
Пересборка: `python3 tests/build_tgtmux_ui.py`.
