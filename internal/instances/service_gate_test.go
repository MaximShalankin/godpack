package instances

import (
	"strings"
	"testing"
)

// TestRequestGateBlocks —: установленный гейт отклоняет заявку
// до записи: id не выделяется, журнал не меняется.
func TestRequestGateBlocks(t *testing.T) {
	root := t.TempDir()
	svc := NewService(root)
	defer func() { RequestGate = nil }()
	RequestGate = func(req Request) error {
		return errTestGate
	}
	if _, err := svc.Request(Request{Project: "p1", Actor: "test"}); err != errTestGate {
		t.Fatalf("Request error = %v, want gate error", err)
	}
	st, err := svc.List("p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Instances) != 0 {
		t.Fatalf("gate rejection записала состояние: %+v", st.Instances)
	}
}

// TestRequestGateNilAllows — без гейта (nil) поведение прежнее.
func TestRequestGateNilAllows(t *testing.T) {
	root := t.TempDir()
	svc := NewService(root)
	defer func() { RequestGate = nil }()
	RequestGate = nil
	id, err := svc.Request(Request{Project: "p2", Actor: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "i") {
		t.Fatalf("id = %q", id)
	}
}

// TestRequestPersistsProjectPath —: путь проекта сохраняется в
// заявке, чтобы воркер повторил фиче-гейт по каталогу, а не по имени.
func TestRequestPersistsProjectPath(t *testing.T) {
	svc := NewService(t.TempDir())
	defer func() { RequestGate = nil }()
	RequestGate = nil
	id, err := svc.Request(Request{Project: "p3", ProjectPath: "/tmp/proj-p3", Actor: "test"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := svc.List("p3")
	if err != nil {
		t.Fatal(err)
	}
	in := st.Instances[id]
	if in == nil || in.ProjectPath != "/tmp/proj-p3" {
		t.Fatalf("ProjectPath = %+v, want /tmp/proj-p3", in)
	}
}

type gateError string

func (e gateError) Error() string { return string(e) }

var errTestGate = gateError("gate: disabled")
