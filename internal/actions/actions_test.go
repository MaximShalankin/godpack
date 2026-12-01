package actions

import (
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

type recordIO struct {
	info   []string
	topics []string
	errs   []string
}

func (r *recordIO) Info(text string)                   { r.info = append(r.info, text) }
func (r *recordIO) InfoToTopic(_ int64, text string)   { r.topics = append(r.topics, text) }
func (r *recordIO) Error(text string)                  { r.errs = append(r.errs, text) }
func (r *recordIO) StartProgress(text string) string   { return "job" }
func (r *recordIO) UpdateProgress(_, _ string, _ bool) {}
func (r *recordIO) Attachment(_, _, _ string) error    { return nil }

func noop(*Context, string) error { return nil }

// resetRegistry сохраняет и восстанавливает глобальный реестр: тесты
// пакета не должны протекать друг в друга.
func resetRegistry(t *testing.T) {
	t.Helper()
	mu.Lock()
	saved := reg
	reg = map[string]Spec{}
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		reg = saved
		mu.Unlock()
	})
}

func TestRegisterLookupList(t *testing.T) {
	resetRegistry(t)
	Register(" Zeta ", "last", noop)
	Register("alpha", "first", noop)

	if !Known("ALPHA") {
		t.Fatal("lookup must be case-insensitive")
	}
	if Known("missing") {
		t.Fatal("unknown command must not be found")
	}
	spec, ok := Lookup("zeta")
	if !ok || spec.Name != "zeta" || spec.Description != "last" {
		t.Fatalf("lookup zeta = %+v, %v", spec, ok)
	}

	names := make([]string, 0, 2)
	for _, s := range List() {
		names = append(names, s.Name)
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("List must be sorted, got %v", names)
	}
	if len(names) != 2 {
		t.Fatalf("List len = %d, want 2 (%v)", len(names), names)
	}
}

func TestRegisterRejectsBadInput(t *testing.T) {
	resetRegistry(t)
	cases := []struct {
		name string
		fn   func()
	}{
		{"empty name", func() { Register("  ", "x", noop) }},
		{"nil handler", func() { Register("x", "x", nil) }},
		{"duplicate", func() { Register("dup", "x", noop); Register("DUP", "y", noop) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("want panic")
				}
			}()
			tc.fn()
		})
	}
}

func TestRegistryConcurrentRegisterAndList(t *testing.T) {
	resetRegistry(t)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			Register("cmd"+string(rune('a'+i%20)), "concurrent", noop)
		}()
		go func() {
			defer wg.Done()
			_ = List()
			_ = Known("cmd-a")
		}()
	}
	wg.Wait()
}

func TestContextHelpers(t *testing.T) {
	io := &recordIO{}
	ctx := &Context{IO: io}
	ctx.Infof("hello %s", "world")
	ctx.InfoToTopicf(42, "topic %d", 7)
	if err := ctx.Errorf("boom %d", 1); err == nil || !strings.Contains(err.Error(), "boom 1") {
		t.Fatalf("Errorf = %v", err)
	}
	if len(io.info) != 1 || io.info[0] != "hello world" {
		t.Fatalf("info = %v", io.info)
	}
	if len(io.topics) != 1 || io.topics[0] != "topic 7" {
		t.Fatalf("topics = %v", io.topics)
	}
	if len(io.errs) != 1 || io.errs[0] != "boom 1" {
		t.Fatalf("errs = %v", io.errs)
	}

	// nil-контекст не паникует.
	var nilCtx *Context
	nilCtx.Infof("x")
	nilCtx.InfoToTopicf(1, "x")
	if err := nilCtx.Errorf("x"); err == nil {
		t.Fatal("nil ctx Errorf must still return error")
	}
}

// --- ядро слоя действий ---

func TestParseSlashCommand(t *testing.T) {
	cases := []struct {
		in, name, args string
		ok             bool
	}{
		{"/backend ds", "backend", "ds", true},
		{"/backend@godpack_bot ds", "backend", "ds", true},
		{"/new /tmp/foo bar", "new", "/tmp/foo bar", true},
		{"  /compact  ", "compact", "", true},
		{"plain text", "", "", false},
		{"/", "", "", false},
	}
	for _, c := range cases {
		name, args, ok := ParseSlashCommand(c.in)
		if name != c.name || args != c.args || ok != c.ok {
			t.Errorf("parse(%q)=(%q,%q,%v), want (%q,%q,%v)", c.in, name, args, ok, c.name, c.args, c.ok)
		}
	}
}

func TestDispatchUnknown(t *testing.T) {
	ctx := &Context{Config: &config.Config{}, Session: "s", IO: &recordIO{}}
	handled, err := Dispatch(ctx, "/not_a_godpack_command foo")
	if handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
}

func TestActionPwd(t *testing.T) {
	io := &recordIO{}
	cfg := &config.Config{Sessions: map[string]*config.SessionInfo{"s": {Path: "/tmp/project"}}}
	ctx := &Context{Config: cfg, Session: "s", IO: io}
	if err := Pwd(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.info) != 1 || io.info[0] != "`/tmp/project`" {
		t.Fatalf("info=%v", io.info)
	}
}

// Встроенные команды пакета сами попадают в реестр из init().
func TestBuiltinCommandsRegistered(t *testing.T) {
	if !Known("help") {
		t.Error("/help must be registered by the package")
	}
	if !Known("pwd") {
		t.Error("/pwd must be registered by the package")
	}
}
