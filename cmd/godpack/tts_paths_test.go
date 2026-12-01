package main

import (
	"path/filepath"
	"testing"
)

func TestResolveTTSPathsDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")
	p := resolveTTSPaths(&Config{})
	dir := filepath.Join(home, ".godpack-tts")
	if p.python != filepath.Join(dir, ".venv", "bin", "python3") {
		t.Fatalf("python = %q", p.python)
	}
	if p.script != filepath.Join(dir, "tts_generate.py") {
		t.Fatalf("script = %q", p.script)
	}
	if p.ref != filepath.Join(dir, "ref_voice.m4a") {
		t.Fatalf("ref = %q", p.ref)
	}
}

func TestResolveTTSPathsDirOverride(t *testing.T) {
	cfg := &Config{}
	cfg.TTS.Dir = "/custom/tts"
	p := resolveTTSPaths(cfg)
	if p.python != "/custom/tts/.venv/bin/python3" {
		t.Fatalf("python = %q", p.python)
	}
	if p.script != "/custom/tts/tts_generate.py" {
		t.Fatalf("script = %q", p.script)
	}
}

func TestResolveTTSPathsFieldOverrides(t *testing.T) {
	cfg := &Config{}
	cfg.TTS.Dir = "/custom/tts"
	cfg.TTS.Python = "/usr/bin/python3"
	cfg.TTS.Script = "/opt/tts/gen.py"
	cfg.TTS.Ref = "/opt/tts/voice.wav"
	p := resolveTTSPaths(cfg)
	if p.python != "/usr/bin/python3" || p.script != "/opt/tts/gen.py" || p.ref != "/opt/tts/voice.wav" {
		t.Fatalf("overrides not applied: %+v", p)
	}
}
