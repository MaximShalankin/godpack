package instances

import "testing"

func TestSetCrossSessionUpdatesRegistry(t *testing.T) {
	svc := NewService(t.TempDir())
	id, err := svc.Request(Request{Project: "p", Actor: "test", Ref: "HEAD", CrossSession: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordCreated("p", Instance{ID: id, Child: "p--" + id, Status: StatusActive}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetCrossSession("p", id, "inbound"); err != nil {
		t.Fatal(err)
	}
	in, ok, err := svc.Get("p", id)
	if err != nil || !ok {
		t.Fatalf("get: %v %v", ok, err)
	}
	if in.CrossSession != CrossSessionInbound {
		t.Fatalf("cross_session = %q, want inbound", in.CrossSession)
	}
	// replay-стойкость: состояние пересобирается из журнала
	st, err := svc.List("p")
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Instances[id].CrossSession; got != CrossSessionInbound {
		t.Fatalf("replayed cross_session = %q, want inbound", got)
	}
	if err := svc.SetCrossSession("p", "i999", "on"); err == nil {
		t.Fatal("unknown id: want error")
	}
}
