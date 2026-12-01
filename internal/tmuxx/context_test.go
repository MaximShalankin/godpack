package tmuxx

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestStripAnsi checks that ANSI CSI sequences are removed while Unicode
// box-drawing and block characters survive.
func TestStripAnsi(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"no ansi passes through", "Context Usage\n⛶ ⛶ 19.7k/1m tokens (2%)", "Context Usage\n⛶ ⛶ 19.7k/1m tokens (2%)"},
		{"bold and colors stripped", "\x1b[1mContext Usage\x1b[22m\n\x1b[38;5;246m⛶\x1b[39m", "Context Usage\n⛶"},
		{"italic stripped", "\x1b[3mEstimated usage\x1b[23m by category", "Estimated usage by category"},
		{"box drawing kept", "\x1b[38;5;246m├\x1b[39m claude-api: ~360 tokens", "├ claude-api: ~360 tokens"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stripAnsi(tt.in); got != tt.want {
				t.Errorf("stripAnsi(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// transcriptLine builds a JSONL line like the CLI writes for local commands.
func transcriptLine(subtype, content, ts string) string {
	e := map[string]interface{}{
		"type":      "system",
		"subtype":   subtype,
		"content":   content,
		"timestamp": ts,
	}
	b, _ := json.Marshal(e)
	return string(b)
}

// TestExtractContextOutput checks parsing of the /context stdout entry from
// transcript lines, with timestamp cutoff.
func TestExtractContextOutput(t *testing.T) {
	now := time.Now()
	fresh := now.Add(1 * time.Minute).Format(time.RFC3339)
	old := now.Add(-1 * time.Hour).Format(time.RFC3339)

	stdout := "<local-command-stdout> \x1b[1mContext Usage\x1b[22m\n\x1b[38;5;246m⛶ ⛶ 19.7k/1m tokens (2%)\x1b[39m\nSystem prompt: 1.4k tokens (0.1%)\n</local-command-stdout>"
	want := "Context Usage\n⛶ ⛶ 19.7k/1m tokens (2%)\nSystem prompt: 1.4k tokens (0.1%)"

	t.Run("fresh stdout found", func(t *testing.T) {
		lines := []string{
			transcriptLine("local_command", "<command-name>/context</command-name>", fresh),
			transcriptLine("local_command", stdout, fresh),
		}
		got, ok := extractContextOutput(lines, now)
		if !ok {
			t.Fatal("expected output, got ok=false")
		}
		if got != want {
			t.Errorf("extractContextOutput = %q, want %q", got, want)
		}
	})

	t.Run("old stdout ignored", func(t *testing.T) {
		lines := []string{
			transcriptLine("local_command", stdout, old),
		}
		if _, ok := extractContextOutput(lines, now); ok {
			t.Error("old /context output must be ignored by the timestamp cutoff")
		}
	})

	t.Run("no stdout yet", func(t *testing.T) {
		lines := []string{
			transcriptLine("local_command", "<command-name>/context</command-name>", fresh),
			transcriptLine("user", "hello", fresh),
		}
		if _, ok := extractContextOutput(lines, now); ok {
			t.Error("command without stdout must not match yet")
		}
	})

	t.Run("malformed and partial lines skipped", func(t *testing.T) {
		lines := []string{
			"{not json",
			"",
			transcriptLine("local_command", stdout, fresh),
		}
		if _, ok := extractContextOutput(lines, now); !ok {
			t.Error("malformed lines must be skipped, stdout after them found")
		}
	})

	t.Run("other local_command stdout without context tags", func(t *testing.T) {
		lines := []string{
			transcriptLine("local_command", "<command-name>/compact</command-name>", fresh),
			transcriptLine("local_command", "some other stdout", fresh),
		}
		if _, ok := extractContextOutput(lines, now); ok {
			t.Error("unrelated local_command stdout must not match")
		}
	})
}

// TestFormatContextSummary feeds the real /context output captured from a
// live session (2026-08-23, deepseek-v4-pro[1m]) and checks the compact
// Telegram summary.
func TestFormatContextSummary(t *testing.T) {
	raw := "\x1b[1mContext Usage\x1b[22m\n" +
		"\x1b[38;5;244m⛀ \x1b[38;5;246m⛁ ⛁ ⛁ \x1b[38;5;174m⛀ \x1b[38;5;220m⛀ \x1b[38;5;140m⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ \x1b[39m  \x1b[38;5;246mdeepseek-v4-pro[1m]\x1b[39m\n" +
		"\x1b[38;5;140m⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ \x1b[39m  \x1b[38;5;246m300.5k/1m tokens (30%)\x1b[39m\n" +
		"\x1b[38;5;140m⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ ⛁ \x1b[39m\n" +
		"\x1b[38;5;140m⛁ ⛀ \x1b[38;5;246m⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;246m\x1b[3mEstimated usage by category\x1b[23m\x1b[39m\n" +
		"\x1b[38;5;246m⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;244m⛁\x1b[39m System prompt: \x1b[38;5;246m2.3k tokens (0.2%)\x1b[39m\n" +
		"\x1b[38;5;246m⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;246m⛁\x1b[39m System tools: \x1b[38;5;246m17.5k tokens (1.7%)\x1b[39m\n" +
		"\x1b[38;5;246m⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;174m⛁\x1b[39m Memory files: \x1b[38;5;246m2.1k tokens (0.2%)\x1b[39m\n" +
		"\x1b[38;5;246m⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;220m⛁\x1b[39m Skills: \x1b[38;5;246m1.5k tokens (0.1%)\x1b[39m\n" +
		"\x1b[38;5;246m⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;140m⛁\x1b[39m Messages: \x1b[38;5;246m277.6k tokens (27.8%)\x1b[39m\n" +
		"\x1b[38;5;246m⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;246m⛶\x1b[39m Free space: \x1b[38;5;246m699.1k (69.9%)\x1b[39m\n" +
		"\n" +
		"\x1b[1mMemory files\x1b[22m\x1b[38;5;246m · /memory\x1b[39m\n" +
		"\x1b[38;5;246m├\x1b[39m CLAUDE.md: \x1b[38;5;246m1.1k tokens\x1b[39m\n" +
		"\x1b[38;5;246m└\x1b[39m ~/.claude/projects/-home-user-projects-demo/memory/MEMORY.md: \x1b[38;5;246m1k tokens\x1b[39m\n" +
		"\n" +
		"\x1b[1mSkills\x1b[22m\x1b[38;5;246m · /skills\x1b[39m\n" +
		"\x1b[38;5;246m├\x1b[39m claude-api: \x1b[38;5;246m~360 tokens\x1b[39m\n" +
		"\x1b[38;5;246m├\x1b[39m loop: \x1b[38;5;246m~100 tokens\x1b[39m\n"

	want := "📊 deepseek-v4-pro[1m] — 300.5k/1m tokens (30%)\n" +
		"• System prompt: 2.3k (0.2%)\n" +
		"• System tools: 17.5k (1.7%)\n" +
		"• Memory files: 2.1k (0.2%) [CLAUDE.md 1.1k, MEMORY.md 1k]\n" +
		"• Skills: 1.5k (0.1%)\n" +
		"• Messages: 277.6k (27.8%)\n" +
		"• Free space: 699.1k (69.9%)"

	stripped := stripAnsi(raw)
	got, ok := FormatContextSummary(stripped)
	if !ok {
		t.Fatal("expected parse success")
	}
	if got != want {
		t.Errorf("FormatContextSummary =\n%q\nwant\n%q", got, want)
	}
}

// TestFormatContextSummaryFallback: unrecognized text is returned as-is with
// ok=false so the caller falls back to the raw block.
func TestFormatContextSummaryFallback(t *testing.T) {
	garbage := "Some unrecognized output\nwithout the expected structure"
	got, ok := FormatContextSummary(garbage)
	if ok {
		t.Error("garbage must not parse as a summary")
	}
	if got != garbage {
		t.Errorf("fallback must return the original text, got %q", got)
	}
}

// TestExtractContextOutputRealistic feeds a trimmed copy of a real transcript
// fragment (shape captured 2026-08-23, Claude Code v2.1.185) and checks the
// trailing newline/space handling of the stdout block. `since` lags `now` like
// monitorContext does (Format drops nanoseconds, so a parsed timestamp is a
// hair earlier than the unformatted time.Now it came from).
func TestExtractContextOutputRealistic(t *testing.T) {
	now := time.Now()
	since := now.Add(-5 * time.Second)
	fresh := now.Format(time.RFC3339)
	stdout := "<local-command-stdout> \x1b[1mContext Usage\x1b[22m\n\x1b[38;5;244m⛀ \x1b[38;5;246m⛁ ⛁ ⛁ \x1b[38;5;220m⛀ \x1b[38;5;140m⛀ \x1b[38;5;246m⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;246mglm-5.1[1m]\x1b[39m\n\x1b[38;5;246m⛶ ⛶ ⛶ \x1b[39m  \x1b[38;5;246m19.7k/1m tokens (2%)\x1b[39m\n</local-command-stdout>"
	lines := []string{transcriptLine("local_command", stdout, fresh)}
	got, ok := extractContextOutput(lines, since)
	if !ok {
		t.Fatal("expected output")
	}
	if strings.Contains(got, "\x1b[") {
		t.Errorf("ANSI must be stripped, got %q", got)
	}
	if !strings.Contains(got, "glm-5.1[1m]") || !strings.Contains(got, "19.7k/1m tokens (2%)") {
		t.Errorf("block content lost, got %q", got)
	}
	if strings.HasPrefix(got, " ") || strings.HasSuffix(got, "\n") {
		t.Errorf("output must be trimmed, got %q", got)
	}
}

// TestFindContextInBufRaceRepro reproduces: an idle session executes
// /context faster than the Telegram round-trip, so the stdout is already in
// the transcript when the monitor starts. The fix anchors offset/since BEFORE
// the injection — the buffer handed to the first poll tick contains the
// output, and it must be found despite the file offset being anchored after
// the write.
func TestFindContextInBufRaceRepro(t *testing.T) {
	now := time.Now()
	since := now.Add(-2 * time.Second) // anchored before injection
	fresh := now.Add(500 * time.Millisecond).Format(time.RFC3339)

	stdout := "<local-command-stdout> \x1b[1mContext Usage\x1b[22m\n\x1b[38;5;246m⛶ ⛶ 19.7k/1m tokens (2%)\x1b[39m\n</local-command-stdout>"
	// CLI wrote the command + stdout while the bot was still in its Telegram
	// round-trip; the monitor's first read returns these bytes as the tail.
	buf := []byte(
		transcriptLine("local_command", "<command-name>/context</command-name>", fresh) + "\n" +
			transcriptLine("local_command", stdout, fresh) + "\n",
	)

	got, ok := FindContextInBuf(buf, since)
	if !ok {
		t.Fatal("stdout written before the monitor start must still be found")
	}
	if !strings.Contains(got, "19.7k/1m tokens (2%)") {
		t.Errorf("context block content lost, got %q", got)
	}

	// Same buffer, but output from a previous /context (before the anchor):
	// must be ignored so an old block is not re-reported.
	stale := now.Add(-1 * time.Hour).Format(time.RFC3339)
	staleBuf := []byte(transcriptLine("local_command", stdout, stale) + "\n")
	if _, ok := FindContextInBuf(staleBuf, since); ok {
		t.Error("stale stdout from before the anchor must not be found")
	}
}
