package pins

import (
	"strings"
	"testing"
)

func testRegistry(t *testing.T) *Registry {
	t.Helper()
	r := NewRegistry()
	r.Register(Descriptor{
		ID: "in.agent.event", Kind: KindIn, Mode: ModeEvent,
		Title: "Agent event",
		Schemas: Schemas{Payload: &Schema{
			Type: "object", Required: []string{"event"},
			Properties: map[string]*Schema{
				"event": {Type: "string"},
				"tool":  {Type: "string"},
			},
		}},
	})
	r.Register(Descriptor{
		ID: "in.session.state", Kind: KindIn, Mode: ModeState,
		Title:  "Session state",
		Limits: Limits{MaxSubscriptions: 1},
	})
	r.Register(Descriptor{
		ID: "out.notify.text", Kind: KindOut, Mode: ModeCall,
		Title: "Notify text",
		Schemas: Schemas{Input: &Schema{
			Type: "object", Required: []string{"text"},
			Properties: map[string]*Schema{
				"text":   {Type: "string"},
				"target": {Type: "string"},
			},
		}},
	})
	r.Register(Descriptor{
		ID: "out.shell.exec", Kind: KindOut, Mode: ModeCall,
		Title: "Shell exec",
	})
	return r
}

func TestRegisterDefaults(t *testing.T) {
	r := testRegistry(t)
	d, ok := r.Lookup("in.agent.event")
	if !ok {
		t.Fatal("пин не найден")
	}
	if d.V != 1 {
		t.Fatalf("v=%d, want 1", d.V)
	}
	if d.Stability != StabilityBeta {
		t.Fatalf("stability=%q", d.Stability)
	}
	if d.Capability != "pin.in.agent.event:subscribe" {
		t.Fatalf("capability=%q", d.Capability)
	}
	if d.Delivery != DeliveryLive {
		t.Fatalf("delivery=%q", d.Delivery)
	}
	if d.Limits.MaxPayloadBytes != defaultLimits.MaxPayloadBytes {
		t.Fatalf("limits не заполнены: %+v", d.Limits)
	}

	state, _ := r.Lookup("in.session.state")
	if state.Delivery != DeliveryState {
		t.Fatalf("state delivery=%q", state.Delivery)
	}
	out, _ := r.Lookup("out.notify.text")
	if out.Capability != "pin.out.notify.text:call" {
		t.Fatalf("out capability=%q", out.Capability)
	}
}

func TestRegisterRejectsBadDescriptors(t *testing.T) {
	cases := []Descriptor{
		{ID: "agent.event", Kind: KindIn, Mode: ModeEvent, Title: "x"},
		{ID: "in.agent", Kind: KindIn, Mode: ModeEvent, Title: "x"},
		{ID: "in.Agent.event", Kind: KindIn, Mode: ModeEvent, Title: "x"},
		{ID: "out.agent.event", Kind: KindOut, Mode: ModeEvent, Title: "x"},
		{ID: "in.agent.event", Kind: KindOut, Mode: ModeCall, Title: "x"},
		{ID: "in.agent.event", Kind: KindIn, Mode: ModeCall, Title: "x"},
		{ID: "out.agent.event", Kind: KindOut, Mode: ModeCall, Title: ""},
	}
	for _, d := range cases {
		if err := NewRegistry().RegisterE(d); err == nil {
			t.Fatalf("ожидалась ошибка для %+v", d)
		}
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	r := NewRegistry()
	r.Register(Descriptor{ID: "in.agent.event", Kind: KindIn, Mode: ModeEvent, Title: "x"})
	defer func() {
		if recover() == nil {
			t.Fatal("ожидалась panic на дубликате")
		}
	}()
	r.Register(Descriptor{ID: "in.agent.event", Kind: KindIn, Mode: ModeEvent, Title: "y"})
}

func TestListSorted(t *testing.T) {
	r := testRegistry(t)
	list := r.List()
	if len(list) != 4 {
		t.Fatalf("len=%d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].ID >= list[i].ID {
			t.Fatalf("не отсортировано: %s >= %s", list[i-1].ID, list[i].ID)
		}
	}
}

func TestReservedDomains(t *testing.T) {
	if !IsReservedDomain("in.agent.event") {
		t.Fatal("agent должен быть зарезервирован")
	}
	if IsReservedDomain("out.slack.message") {
		t.Fatal("slack не должен быть зарезервирован")
	}
	if Domain("out.slack.message") != "slack" {
		t.Fatalf("domain=%q", Domain("out.slack.message"))
	}
}

func TestSchemaValidation(t *testing.T) {
	s := &Schema{
		Type: "object", Required: []string{"text"},
		Properties: map[string]*Schema{
			"text":  {Type: "string"},
			"mode":  {Type: "string", Enum: []any{"plain", "html"}},
			"count": {Type: "integer"},
			"tags":  {Type: "array", Items: &Schema{Type: "string"}},
		},
	}
	ok := map[string]any{"text": "hi", "mode": "plain", "count": 2, "tags": []any{"a"}}
	if err := s.Validate(ok); err != nil {
		t.Fatalf("валидный payload: %v", err)
	}
	// неизвестные поля разрешены (аддитивность)
	if err := s.Validate(map[string]any{"text": "hi", "extra": true}); err != nil {
		t.Fatalf("unknown field: %v", err)
	}
	bad := []map[string]any{
		{"mode": "plain"},                     // нет text
		{"text": 1},                           // не строка
		{"text": "hi", "mode": "rtf"},         // enum
		{"text": "hi", "count": 1.5},          // не integer
		{"text": "hi", "tags": []any{"a", 1}}, // items
	}
	for _, b := range bad {
		if err := s.Validate(b); err == nil {
			t.Fatalf("ожидалась ошибка для %v", b)
		}
	}
}

func TestPrincipalScopes(t *testing.T) {
	owner := Principal{Kind: PrincipalOwner}
	if !owner.AllowsPin("out.shell.exec") || !owner.AllowsProject("demo") {
		t.Fatal("owner должен проходить всё")
	}
	ext := Principal{Kind: PrincipalExternal, ID: "bridge", Projects: []string{"demo"}, Pins: []string{"out.notify.text"}}
	if !ext.AllowsPin("out.notify.text") {
		t.Fatal("пин должен быть разрешён")
	}
	if ext.AllowsPin("out.shell.exec") {
		t.Fatal("чужой пин не должен быть разрешён")
	}
	if !ext.AllowsProject("demo") || ext.AllowsProject("other") {
		t.Fatal("проект проверяется неверно")
	}
	if got := ext.String(); !strings.HasPrefix(got, "external:bridge") {
		t.Fatalf("String=%q", got)
	}
	wild := Principal{Kind: PrincipalAddon, ID: "a", Pins: []string{"out.notify.*"}}
	if !wild.AllowsPin("out.notify.text") {
		t.Fatal("wildcard не сработал")
	}
}
