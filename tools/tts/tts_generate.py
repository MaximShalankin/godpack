#!/usr/bin/env python3
"""
tts_generate.py — Generate audio from text using Qwen3-TTS 1.7B via MLX.
Usage: python3 tts_generate.py --input text.txt --output audio.wav [--ref REF_AUDIO]
"""
import argparse
import os
import re
import sys
import shutil

from mlx_audio.tts.generate import generate_audio

MODEL = "mlx-community/Qwen3-TTS-12Hz-1.7B-Base-bf16"
DEFAULT_REF = os.path.join(os.path.dirname(os.path.abspath(__file__)), "ref_voice.m4a")
MAX_TEXT_LEN = 10000
DEFAULT_MAX_TOKENS = 7200  # 10 min @ 12 Hz


def strip_stress_marks(text):
    """Remove + stress markers (e.g. 'озв+учивает' -> 'озвучивает')."""
    return re.sub(r'\+', '', text)


def sanitize_for_tts(text):
    """Keep only Russian/English letters, digits, spaces, and basic punctuation."""
    return re.sub(r'[^\w\s.,!?\-:;]', '', text, flags=re.UNICODE)


def main():
    parser = argparse.ArgumentParser(description="Qwen3-TTS text-to-speech")
    parser.add_argument("--input", required=True, help="Path to text file")
    parser.add_argument("--output", required=True, help="Path to output WAV file")
    parser.add_argument("--ref", default=DEFAULT_REF, help="Reference audio for voice cloning")
    parser.add_argument("--max_tokens", type=int, default=DEFAULT_MAX_TOKENS,
                        help=f"Max tokens to generate (default: {DEFAULT_MAX_TOKENS}, ~{DEFAULT_MAX_TOKENS//12}s @ 12Hz)")
    args = parser.parse_args()

    with open(args.input, "r", encoding="utf-8") as f:
        text = f.read().strip()

    if not text:
        print("ERROR: empty text", file=sys.stderr)
        sys.exit(1)

    text = strip_stress_marks(text)
    text = sanitize_for_tts(text)

    if len(text) > MAX_TEXT_LEN:
        print(f"ERROR: text too long ({len(text)} chars, max {MAX_TEXT_LEN})", file=sys.stderr)
        sys.exit(1)

    if not os.path.isfile(args.ref):
        print(f"ERROR: reference audio not found: {args.ref}", file=sys.stderr)
        sys.exit(1)

    # generate_audio saves to output_path with _000 suffix
    output_dir = os.path.dirname(os.path.abspath(args.output))
    output_prefix = os.path.splitext(os.path.basename(args.output))[0]

    generate_audio(text=text,
        model=MODEL,
        max_tokens=args.max_tokens,
        ref_audio=args.ref,
        ref_text=None,
        output_path=output_dir,
        file_prefix=output_prefix,
        save=True,
        verbose=True,
    )

    # mlx-audio saves as {prefix}_000.wav — move to requested output path
    actual_output = os.path.join(output_dir, f"{output_prefix}_000.wav")
    if os.path.isfile(actual_output) and actual_output != args.output:
        shutil.move(actual_output, args.output)

    if not os.path.isfile(args.output):
        print(f"ERROR: output file not created: {args.output}", file=sys.stderr)
        sys.exit(1)

    import soundfile as sf
    wav, sr = sf.read(args.output)
    print(f"OK: saved {args.output} ({len(wav)/sr:.1f}s, {sr}Hz)")


if __name__ == "__main__":
    main()
