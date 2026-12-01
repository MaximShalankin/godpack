package webui

import (
	"testing"
)

func TestWebJobStorePersistsInterrupted(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	st := newPersistentWebJobStore(dir)
	j := st.create("s", "audio_short")
	st.addMessage(j.ID, "started")
	st.markRunning(j.ID)

	// Новый store имитирует рестарт listener'а.
	restored := newPersistentWebJobStore(dir)
	snap, ok := restored.snapshot(j.ID)
	if !ok {
		t.Fatal("job not restored")
	}
	if snap.Status != "interrupted" || !snap.Done || snap.Running {
		t.Fatalf("snapshot=%+v", snap)
	}
	if snap.Error == "" {
		t.Fatal("interrupted job must explain itself")
	}
	if len(snap.Messages) != 1 || snap.Messages[0] != "started" {
		t.Fatalf("messages=%v", snap.Messages)
	}
}

func TestWebJobStorePersistsFinished(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	st := newPersistentWebJobStore(dir)
	j := st.create("s", "pwd")
	st.addMessage(j.ID, "ok")
	st.finish(j.ID, "")

	restored := newPersistentWebJobStore(dir)
	snap, ok := restored.snapshot(j.ID)
	if !ok {
		t.Fatal("job not restored")
	}
	if snap.Status != "done" || !snap.Done || snap.Running {
		t.Fatalf("snapshot=%+v", snap)
	}
}

func TestWebJobStoreInMemoryDoesNotTouchHome(t *testing.T) {
	isolateHome(t)
	st := newWebJobStore()
	j := st.create("s", "pwd")
	st.finish(j.ID, "")
	snap, ok := st.snapshot(j.ID)
	if !ok || snap.Status != "done" {
		t.Fatalf("snapshot=%+v ok=%v", snap, ok)
	}
}
