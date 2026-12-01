package instances

import "testing"

// slice 3: automation policy fields survive append-only replay.
func TestReplayFinishState(t *testing.T) {
	keep := true
	maxTokens := int64(200000)
	events := []Event{
		{Type: EventRequested, ID: "i001", Instance: &Instance{
			ID: "i001", Automation: "nightly", FinishPolicy: "review",
			Import: []string{"vault"}, KeepOnFailure: &keep, MaxTokens: &maxTokens,
		}},
		{Type: EventCreated, ID: "i001", Instance: &Instance{
			ID: "i001", Child: "proj--i001", Status: StatusActive,
			FinishState: FinishAwaiting,
		}},
		{Type: EventFinishState, ID: "i001", Instance: &Instance{
			ID: "i001", FinishState: FinishReviewRequested,
		}},
	}
	st := Replay("proj", events)
	in := st.Instances["i001"]
	if in == nil {
		t.Fatal("instance missing")
	}
	if in.Automation != "nightly" || in.FinishPolicy != "review" {
		t.Errorf("automation fields lost: %+v", in)
	}
	if len(in.Import) != 1 || in.Import[0] != "vault" {
		t.Errorf("import lost: %+v", in.Import)
	}
	if in.KeepOnFailure == nil || !*in.KeepOnFailure {
		t.Errorf("keep_on_failure lost: %+v", in.KeepOnFailure)
	}
	if in.MaxTokens == nil || *in.MaxTokens != 200000 {
		t.Errorf("max_tokens lost: %+v", in.MaxTokens)
	}
	if in.FinishState != FinishReviewRequested {
		t.Errorf("finish state = %q, want %q", in.FinishState, FinishReviewRequested)
	}
	if in.Status != StatusActive {
		t.Errorf("finish event must not change lifecycle status, got %q", in.Status)
	}
}

func TestRecordFinishState(t *testing.T) {
	home := t.TempDir()
	svc := NewService(home)
	if err := svc.RecordCreated("proj", Instance{
		ID: "i001", Child: "proj--i001", Status: StatusActive,
		Automation: "nightly", FinishPolicy: "discard", FinishState: FinishAwaiting,
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordFinishState("proj", "i001", FinishDone, ""); err != nil {
		t.Fatal(err)
	}
	in, ok, err := svc.Get("proj", "i001")
	if err != nil || !ok || in == nil {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if in.FinishState != FinishDone {
		t.Errorf("finish state = %q, want %q", in.FinishState, FinishDone)
	}
}
