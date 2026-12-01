package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestLogPromptMirror(t *testing.T) {
	home := isolateHome(t)

	logPromptMirror(eventlog.SourceUI, "demo", -1001, 42, 17, nil)
	logPromptMirror(eventlog.SourceTelegram, "design", -1001, 43, 5, errors.New("telegram unavailable"))

	data, err := os.ReadFile(filepath.Join(home, ".godpack.log"))
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	got := string(data)
	for _, want := range []string{
		`[prompt-mirror] source=ui session="demo" chat=-1001 topic=42 text_len=17 status=ok`,
		`[prompt-mirror] source=telegram session="design" chat=-1001 topic=43 text_len=5 status=error error="telegram unavailable"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("audit log missing %q; got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "demo unavailable") {
		t.Fatalf("audit log must not include prompt text: %s", got)
	}
}
