package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsErrorTranscriptText(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"API Error: 500 This model's maximum context length is 188160 tokens...", true},
		{"API Error: 429 {\"type\":\"error\",...}", true},
		{"API Error: Unable to connect to API (ECONNRESET)", true},
		{"api error: lowercase variant", true}, // case-insensitive
		{"There's an issue with the selected model", true},
		{"Not logged in · Please run /login", true},
		{"Request timed out", true},
		// False positives that must NOT be flagged (glm/z.ai tags normal replies <synthetic>).
		{"Понял. CLI-инструмент, Ollama локально", false},
		{"Конечно, разбираю каждый из четырёх вариан", false},
		{"**🌐 Z.ai Built-in Tool: analyze_image**", false},
		{"", false},
		{"Just a normal assistant answer", false},
	}
	for _, c := range cases {
		if got := isErrorTranscriptText(c.text); got != c.want {
			t.Errorf("isErrorTranscriptText(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestErrorFingerprintStable(t *testing.T) {
	a := errorFingerprint("API Error: 500 boom")
	b := errorFingerprint("API Error: 500 boom")
	c := errorFingerprint("API Error: 500 boom2")
	if a != b {
		t.Errorf("fingerprint not stable: %s != %s", a, b)
	}
	if a == c {
		t.Errorf("different texts produced same fingerprint")
	}
}

// Маркер ошибки API (F2): write → read round-trip, битый файл
// не читается, повторная запись обновляет timestamp.
func TestAPIErrorMarkerRoundTrip(t *testing.T) {
	name := "__test_apierr_marker__"
	defer os.Remove(filepath.Join(os.TempDir(), "godpack-apierror-"+name))

	if _, ok := readAPIErrorMarker(name); ok {
		t.Fatal("marker should be absent before first write")
	}

	writeAPIErrorMarker(name)
	t1, ok := readAPIErrorMarker(name)
	if !ok {
		t.Fatal("marker should be readable after write")
	}
	if time.Since(t1) > 5*time.Second {
		t.Errorf("marker timestamp too old: %v", t1)
	}

	// Битый файл — не читается, а не паника/мусор.
	os.WriteFile(filepath.Join(os.TempDir(), "godpack-apierror-"+name), []byte("junk"), 0600)
	if _, ok := readAPIErrorMarker(name); ok {
		t.Error("corrupt marker must read as ok=false")
	}

	// Повторная запись (дедуплицированная ошибка в retry-цикле) обновляет метку.
	writeAPIErrorMarker(name)
	t2, ok := readAPIErrorMarker(name)
	if !ok || t2.Before(t1) {
		t.Errorf("re-write must refresh timestamp: t1=%v t2=%v ok=%v", t1, t2, ok)
	}
}

// loadErrorOffset must reset (ok=false) when the transcript path changes
// (rotation / new session), so the watcher re-anchors at EOF instead of reading a
// stale mid-file offset of a different file.
func TestErrorOffsetRotationReset(t *testing.T) {
	name := "__test_offset_rotation__"
	defer os.Remove(filepath.Join(os.TempDir(), "godpack-err-offset-"+name))

	path1 := "/tmp/transcripts/a.jsonl"
	path2 := "/tmp/transcripts/b.jsonl"

	saveErrorOffset(name, path1, 1234)

	if off, ok := loadErrorOffset(name, path1); !ok || off != 1234 {
		t.Errorf("same path: ok=%v off=%d, want ok=true off=1234", ok, off)
	}
	if _, ok := loadErrorOffset(name, path2); ok {
		t.Errorf("different path should signal rotation reset (ok=false), got ok=true")
	}
}

func TestSentErrorsRoundTrip(t *testing.T) {
	name := "__test_sent_roundtrip__"
	defer os.Remove(filepath.Join(os.TempDir(), "godpack-err-sent-"+name))

	sent := map[string]bool{"deadbeef": true, "cafef00d": true}
	saveSentErrors(name, sent)
	got := loadSentErrors(name)
	for fp := range sent {
		if !got[fp] {
			t.Errorf("sent fingerprint %q missing after round-trip", fp)
		}
	}
}
