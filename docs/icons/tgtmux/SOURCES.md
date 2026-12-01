# Источники знаков (tgtmux icons)

Дата сбора: 2026-11-13. Знаки — торговые марки правообладателей;
используются для идентификации backend/harness во внутреннем UI.
Не для перепродажи/редистрибуции вне продукта.

| Знак | Источник | Лицензия/примечание |
|---|---|---|
| codex (узел) | референс владельца `user_attachments/img_010_2026-11-13_212540_photo.jpg` | внутренний референс |
| claude (всплеск) | `user_attachments/img_009_2026-11-13_212420_photo.jpg` | внутренний референс |
| deepseek (кит) | `user_attachments/img_012_2026-11-13_221919_photo.jpg` | внутренний референс |
| opencode (плитка) | `user_attachments/img_011_2026-11-13_221903_photo.jpg` | внутренний референс |
| qwen | `https://cdn.jsdelivr.net/npm/@lobehub/icons-static-svg@latest/icons/qwen.svg` | LobeHub icons (MIT-пакет); марка Alibaba Cloud |
| kimi | `https://cdn.jsdelivr.net/npm/simple-icons@latest/icons/kimi.svg` | Simple Icons (CC0); марка Moonshot AI |
| glm | `https://raw.githubusercontent.com/zai-org/GLM-4.5/main/resources/logo.svg` | официальный репозиторий Z.ai; марка Z.ai/Zhipu |
| lmstudio | `https://cdn.jsdelivr.net/npm/simple-icons@latest/icons/lmstudio.svg` | Simple Icons (CC0); марка LM Studio |
| omlx | `https://raw.githubusercontent.com/coder/xum/main/src/browser/assets/icons/omlx.svg` | глиф из jundot/omlx (Apache-2.0) |
| gpu | авторский дизайн | — |
| generic | авторский дизайн | — |

Исходные SVG и их 512-px растры: `tests/icon_refs/`.

Метод: `tests/build_tgtmux_icons.py` — SVG → 512 PNG → маска (расстояние
от белого) → area-average 32 с полем 2 → порог 0.5 → штамп →
`sprite_dsl` native-32 → 64 = ×2 NEAREST; бронзовые палитры light/dark;
гейты `src/pixel_ref_gate.py` (8/8 у каждого знака и темы).
