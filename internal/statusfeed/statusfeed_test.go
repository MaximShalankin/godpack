package statusfeed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return data
}

// F0 T1: эталонный снимок принимается, сломанные фикстуры отвергаются
// с понятной причиной.
func TestValidateSnapshot(t *testing.T) {
	t.Run("valid accepted", func(t *testing.T) {
		s, err := ValidateSnapshot(readFixture(t, "valid.json"))
		if err != nil {
			t.Fatalf("valid fixture rejected: %v", err)
		}
		if len(s.Sessions) != 4 {
			t.Errorf("want 4 sessions, got %d", len(s.Sessions))
		}
		// session_id — ключ реестра как есть, включая path-подобные.
		if s.Sessions[1].SessionID != "home/user/projects/demo" {
			t.Errorf("path-like session_id must pass through: %q", s.Sessions[1].SessionID)
		}
		// last_event_at=null разбирается в nil.
		if s.Sessions[3].LastEventAt != nil {
			t.Error("null last_event_at must decode as nil")
		}
	})

	broken := []struct {
		name    string
		fixture string
		wantErr string
	}{
		{"unsupported version", "bad_version.json", "schema_version"},
		{"state outside enum", "bad_state.json", "недопустимый state"},
		{"missing generated_at", "missing_field.json", "generated_at"},
	}
	for _, b := range broken {
		t.Run("rejects: "+b.name, func(t *testing.T) {
			_, err := ValidateSnapshot(readFixture(t, b.fixture))
			if err == nil {
				t.Fatalf("broken fixture %s accepted", b.fixture)
			}
			if !strings.Contains(err.Error(), b.wantErr) {
				t.Errorf("error %q should mention %q", err, b.wantErr)
			}
		})
	}

	t.Run("rejects: not JSON", func(t *testing.T) {
		if _, err := ValidateSnapshot([]byte("{not json")); err == nil {
			t.Fatal("garbage accepted")
		}
	})

	t.Run("rejects: duplicate session_id", func(t *testing.T) {
		dup := `{"schema_version":1,"generated_at":"2026-10-10T14:00:00Z","writer":{"pid":1,"listener_started_at":"2026-10-10T08:00:00Z"},"sessions":[
		  {"session_id":"a","topic_id":1,"state":"idle","state_since":"2026-10-10T13:00:00Z","last_event_at":null,"backend":"","peak":false,"summary":"","signals":{"tmux_alive":true,"busy_age_s":-1,"pending":false,"draft":false,"api_error":false}},
		  {"session_id":"a","topic_id":2,"state":"done","state_since":"2026-10-10T13:00:00Z","last_event_at":null,"backend":"","peak":false,"summary":"","signals":{"tmux_alive":false,"busy_age_s":-1,"pending":false,"draft":false,"api_error":false}}]}`
		if _, err := ValidateSnapshot([]byte(dup)); err == nil {
			t.Fatal("duplicate session_id accepted")
		}
	})
}

// Ранги внимания — строго по таблице 7.2: question срочнее всех, done —
// ниже всех, unknown НЕ срочный (это «не знаем», а не «вопрос»).
func TestStateRank(t *testing.T) {
	order := []State{StateQuestion, StateError, StateDraft, StateUnknown, StateWorking, StateIdle, StateDone}
	for i := 1; i < len(order); i++ {
		if order[i-1].Rank() > order[i].Rank() {
			t.Errorf("rank(%s)=%d must be < rank(%s)=%d",
				order[i-1], order[i-1].Rank(), order[i], order[i].Rank())
		}
	}
	if StateUnknown.Rank() < StateWorking.Rank() {
		// unknown (2) выше working (3) по замыслу: «не знаем» важнее фона.
	} else {
		t.Errorf("unknown rank %d should outrank working %d", StateUnknown.Rank(), StateWorking.Rank())
	}
}

// Время разбирается в time.Time (RFC3339 с таймзоной), не в строку.
func TestSnapshotTimesParse(t *testing.T) {
	s, err := ValidateSnapshot(readFixture(t, "valid.json"))
	if err != nil {
		t.Fatal(err)
	}
	if s.GeneratedAt.IsZero() || s.Writer.ListenerStartedAt.IsZero() {
		t.Error("timestamps must parse to non-zero time.Time")
	}
	if s.Sessions[0].StateSince.After(s.GeneratedAt) {
		t.Error("state_since after generated_at in valid fixture")
	}
}
