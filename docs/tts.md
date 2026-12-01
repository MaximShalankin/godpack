# TTS для /audio_short и /audio_medium

Действия `/audio_short` и `/audio_medium` озвучивают последний ответ
агента: сводка через локальную Ollama → синтез речи скриптом
`tts_generate.py` (Qwen3-TTS 1.7B через MLX, Apple Silicon) → конвертация
в ogg/opus через ffmpeg → голосовое в Telegram.

## Установка

По умолчанию godpack ищет инструментарий в `~/.godpack-tts/`
(точнее `<godpack-home>/.godpack-tts`):

```bash
mkdir -p ~/.godpack-tts
cp tools/tts/tts_generate.py ~/.godpack-tts/
cp tools/tts/ref_voice.m4a ~/.godpack-tts/     # или свой референс-голос (m4a/wav)
python3 -m venv ~/.godpack-tts/.venv
~/.godpack-tts/.venv/bin/pip install mlx-audio
```

Первый запуск скачает модель `mlx-community/Qwen3-TTS-12Hz-1.7B-Base-bf16`
(несколько ГБ). Также нужны: `ffmpeg` (`brew install ffmpeg`) и локальная
Ollama (`/usr/local/bin/ollama`) для сводки.

`ref_voice.m4a` и `.venv/` не публикуются (gitignored): референс-голос —
личный.

## Конфигурация

Пути переопределяются в `~/.godpack.json`:

```json
{
  "tts": {
    "dir": "~/.godpack-tts",
    "python": "<dir>/.venv/bin/python3",
    "script": "<dir>/tts_generate.py",
    "ref": "<dir>/ref_voice.m4a"
  }
}
```

Все поля опциональны: пустые вычисляются от `dir`, пустой `dir` —
`<godpack-home>/.godpack-tts`. Ошибки `/audio*` называют ожидаемый путь.

Ограничения: текст ответа ≤ 20000 символов; таймаут синтеза — 40 минут.
