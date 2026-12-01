package main

// pins_session_test.go — Ф2 срез 3: deliverUserText идёт через
// out.session.send[harness]; результат и notify-обратная связь
// сохраняются.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// activateSessionTestBus поднимает шину с провайдером out.session.send.
func activateSessionTestBus(t *testing.T, cfg *Config) {
	t.Helper()
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	if err := bus.RegisterProvider("out.session.send", "harness", sessionSendProvider); err != nil {
		t.Fatalf("provider session.send: %v", err)
	}
	if err := bus.RegisterProvider("out.session.stop", "harness", sessionStopProvider); err != nil {
		t.Fatalf("provider session.stop: %v", err)
	}
	if err := bus.RegisterProvider("out.session.spawn", "harness", sessionSpawnProvider); err != nil {
		t.Fatalf("provider session.spawn: %v", err)
	}
	if err := bus.RegisterProvider("out.session.answer", "harness", sessionAnswerProvider); err != nil {
		t.Fatalf("provider session.answer: %v", err)
	}
	if err := bus.RegisterProvider("out.session.attach", "harness", sessionAttachProvider); err != nil {
		t.Fatalf("provider session.attach: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.topic", "telegram", telegramTopicProvider); err != nil {
		t.Fatalf("provider notify.topic: %v", err)
	}
	if err := bus.RegisterProvider("out.notify.text", "telegram", telegramNotifyProvider); err != nil {
		t.Fatalf("provider notify.text: %v", err)
	}

	oldBus, oldActive, oldCfg := pinsBus, pinsBusActive, pinsLiveConfig
	pinsBus = bus
	pinsBusActive = true
	pinsLiveConfig = func() *Config { return cfg }
	t.Cleanup(func() {
		pinsBus, pinsBusActive, pinsLiveConfig = oldBus, oldActive, oldCfg
	})
}

// TestEmitQuestionAnsweredStatuses — in.session.question несёт исход
// вопроса: answered/skipped и multi_select-пометку.
func TestEmitQuestionAnsweredStatuses(t *testing.T) {
	cfg := &Config{Sessions: map[string]*SessionInfo{"sess": {TopicID: 1}}}
	activateSessionTestBus(t, cfg)
	sub, err := pinsBus.Subscribe("in.session.question", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	emitQuestionAnswered("sess", AnswerResult{QuestionIndex: 2, Kind: "option"},
		AnswerRequest{Source: eventlog.SourceUI})
	emitQuestionAnswered("sess", AnswerResult{},
		AnswerRequest{Skip: true, Source: eventlog.SourceTelegram})
	emitQuestionAnsweredMulti("sess", 1, eventlog.SourceTelegram)

	events, _ := sub.Poll()
	if len(events) != 3 {
		t.Fatalf("events=%d", len(events))
	}
	if p := events[0].PayloadMap(); p["status"] != "answered" || pinInt64(p["question_index"]) != 2 {
		t.Fatalf("answered: %v", p)
	}
	if p := events[1].PayloadMap(); p["status"] != "skipped" {
		t.Fatalf("skipped: %v", p)
	}
	if p := events[2].PayloadMap(); p["multi_select"] != true || p["status"] != "answered" {
		t.Fatalf("multi: %v", p)
	}
}

func TestDeliverUserTextRoutesThroughPin(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	type record struct {
		session string
		text    string
		source  eventlog.Source
		notify  bool
	}
	var got record
	old := sessionDeliver
	sessionDeliver = func(_ *Config, sessName, text string, source eventlog.Source, notify func(string)) (DeliveryResult, error) {
		got = record{session: sessName, text: text, source: source, notify: notify != nil}
		return DeliveryResult{Kind: DeliveryStarted, AutoStarted: true}, nil
	}
	t.Cleanup(func() { sessionDeliver = old })

	res, err := deliverUserText(cfg, "proj", "привет", eventlog.SourceTelegram, func(string) {})
	if err != nil {
		t.Fatalf("deliverUserText: %v", err)
	}
	if got.session != "proj" || got.text != "привет" ||
		got.source != eventlog.SourceTelegram || !got.notify {
		t.Fatalf("provider got %+v", got)
	}
	if res.Kind != DeliveryStarted || !res.AutoStarted {
		t.Fatalf("result = %+v", res)
	}
}

func TestDeliverUserTextProviderError(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	old := sessionDeliver
	sessionDeliver = func(*Config, string, string, eventlog.Source, func(string)) (DeliveryResult, error) {
		return DeliveryResult{}, errors.New("boom: tmux down")
	}
	t.Cleanup(func() { sessionDeliver = old })

	if _, err := deliverUserText(cfg, "proj", "текст", eventlog.SourceUI, nil); err == nil {
		t.Fatal("ожидалась ошибка провайдера")
	}
}

func TestStopSessionRoutesThroughPin(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	var gotSession string
	var gotSource eventlog.Source
	old := sessionStop
	sessionStop = func(sessName string, source eventlog.Source) error {
		gotSession, gotSource = sessName, source
		return nil
	}
	t.Cleanup(func() { sessionStop = old })

	if err := stopSession("proj", eventlog.SourceTelegram); err != nil {
		t.Fatalf("stopSession: %v", err)
	}
	if gotSession != "proj" || gotSource != eventlog.SourceTelegram {
		t.Fatalf("provider got session=%q source=%q", gotSession, gotSource)
	}
}

func TestStopSessionProviderError(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	old := sessionStop
	sessionStop = func(string, eventlog.Source) error { return errors.New("stop failed") }
	t.Cleanup(func() { sessionStop = old })

	if err := stopSession("proj", eventlog.SourceUI); err == nil {
		t.Fatal("ожидалась ошибка провайдера")
	}
}

func TestEnsureTopicRoutesThroughPin(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {}}}
	activateSessionTestBus(t, cfg)

	old := topicEnsure
	topicEnsure = func(_ *Config, name string) (int64, error) {
		if name != "proj" {
			t.Fatalf("provider got session %q", name)
		}
		return 99, nil
	}
	t.Cleanup(func() { topicEnsure = old })

	id, err := ensureTopicForSession(cfg, "proj")
	if err != nil {
		t.Fatalf("ensureTopicForSession: %v", err)
	}
	if id != 99 {
		t.Fatalf("topic id = %d, want 99", id)
	}
	if cfg.Sessions["proj"].TopicID != 99 {
		t.Fatalf("cfg snapshot not updated: %+v", cfg.Sessions["proj"])
	}
}

func TestEnsureTopicProviderError(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {}}}
	activateSessionTestBus(t, cfg)

	old := topicEnsure
	topicEnsure = func(*Config, string) (int64, error) { return 0, errors.New("create failed") }
	t.Cleanup(func() { topicEnsure = old })

	if _, err := ensureTopicForSession(cfg, "proj"); err == nil {
		t.Fatal("ожидалась ошибка провайдера")
	}
}

func TestInjectSessionRoutesThroughPin(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	var gotSession, gotText string
	old := sessionInject
	sessionInject = func(session, text string) error {
		gotSession, gotText = session, text
		return nil
	}
	t.Cleanup(func() { sessionInject = old })
	oldDeliver := sessionDeliver
	sessionDeliver = func(*Config, string, string, eventlog.Source, func(string)) (DeliveryResult, error) {
		t.Fatal("mode=inject не должен идти через deliver-путь")
		return DeliveryResult{}, nil
	}
	t.Cleanup(func() { sessionDeliver = oldDeliver })

	if err := injectSession("proj", "промпт автоматизации"); err != nil {
		t.Fatalf("injectSession: %v", err)
	}
	if gotSession != "proj" || gotText != "промпт автоматизации" {
		t.Fatalf("provider got session=%q text=%q", gotSession, gotText)
	}
}

func TestInjectSessionProviderError(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	old := sessionInject
	sessionInject = func(string, string) error { return errors.New("session became busy") }
	t.Cleanup(func() { sessionInject = old })

	if err := injectSession("proj", "текст"); err == nil {
		t.Fatal("ожидалась ошибка провайдера")
	}
}

func TestAttachSessionRoutesThroughPin(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	var got AttachRequest
	old := sessionAttach
	sessionAttach = func(_ *Config, req AttachRequest) (string, error) {
		got = req
		return "/proj/user_attachments/2026-11-09_120000_note.txt", nil
	}
	t.Cleanup(func() { sessionAttach = old })

	dest, err := attachSession(cfg, AttachRequest{
		Session: "proj", Path: "/tmp/upload", Name: "note.txt", Kind: "document",
	})
	if err != nil {
		t.Fatalf("attachSession: %v", err)
	}
	if got.Session != "proj" || got.Path != "/tmp/upload" ||
		got.Name != "note.txt" || got.Kind != "document" {
		t.Fatalf("provider got %+v", got)
	}
	if dest != "/proj/user_attachments/2026-11-09_120000_note.txt" {
		t.Fatalf("dest = %q", dest)
	}
}

func TestAttachSessionImplImagesAndDocuments(t *testing.T) {
	isolateHome(t)
	project := t.TempDir()
	cfg := &Config{Sessions: map[string]*SessionInfo{
		"proj": {TopicID: 1, Path: project},
	}}
	src := func(name string) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	img, err := attachSessionImpl(cfg, AttachRequest{
		Session: "proj", Path: src("photo.bin"), Kind: "image",
	})
	if err != nil {
		t.Fatalf("image: %v", err)
	}
	if !strings.Contains(filepath.Base(img), "img_001_") || !strings.HasSuffix(img, "_photo.jpg") {
		t.Fatalf("image path = %q", img)
	}
	if data, err := os.ReadFile(img); err != nil || string(data) != "data" {
		t.Fatalf("image content = %q err=%v", data, err)
	}

	// Второе изображение — следующий номер счётчика.
	img2, err := attachSessionImpl(cfg, AttachRequest{
		Session: "proj", Path: src("photo2.bin"), Kind: "image",
	})
	if err != nil {
		t.Fatalf("image2: %v", err)
	}
	if !strings.Contains(filepath.Base(img2), "img_002_") {
		t.Fatalf("image2 path = %q", img2)
	}

	doc, err := attachSessionImpl(cfg, AttachRequest{
		Session: "proj", Path: src("upload"), Name: "мой файл.txt", Kind: "document",
	})
	if err != nil {
		t.Fatalf("document: %v", err)
	}
	if !strings.HasSuffix(doc, "_мой_файл.txt") && !strings.HasSuffix(doc, "_мой файл.txt") {
		t.Fatalf("document path = %q", doc)
	}
	if data, err := os.ReadFile(doc); err != nil || string(data) != "data" {
		t.Fatalf("document content = %q err=%v", data, err)
	}
}

func TestAnswerSessionRoutesThroughPin(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	var got AnswerRequest
	old := sessionAnswer
	sessionAnswer = func(_ *Config, req AnswerRequest) (AnswerResult, error) {
		got = req
		return AnswerResult{QuestionIndex: 2, Kind: "option", Path: "/tmp/x/q2"}, nil
	}
	t.Cleanup(func() { sessionAnswer = old })

	res, err := answerSession(cfg, AnswerRequest{
		Session: "proj", QuestionIndex: 2, OptionIndex: 1,
		Text: "Yes", Source: eventlog.SourceTelegram,
	})
	if err != nil {
		t.Fatalf("answerSession: %v", err)
	}
	if got.Session != "proj" || got.QuestionIndex != 2 || got.OptionIndex != 1 ||
		got.Text != "Yes" || got.Source != eventlog.SourceTelegram || got.Skip || got.MultiSelect {
		t.Fatalf("provider got %+v", got)
	}
	if res.QuestionIndex != 2 || res.Kind != "option" || res.Path != "/tmp/x/q2" {
		t.Fatalf("result = %+v", res)
	}
}

// defaultQuestionIndex: если question_index не передан, провайдер ставит
// -1 («следующий свободный»), а не 0.
func TestAnswerSessionProviderDefaults(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	var got AnswerRequest
	old := sessionAnswer
	sessionAnswer = func(_ *Config, req AnswerRequest) (AnswerResult, error) {
		got = req
		return AnswerResult{QuestionIndex: 3, Kind: "text"}, nil
	}
	t.Cleanup(func() { sessionAnswer = old })

	res, err := pinsBus.Call(t.Context(), pins.Call{
		Pin: "out.session.answer", Target: "harness",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{"session": "proj", "text": "свободный ответ"},
	})
	if err != nil || !res.OK {
		t.Fatalf("call: ok=%v err=%v", res.OK, err)
	}
	if got.QuestionIndex != -1 || got.OptionIndex != -1 {
		t.Fatalf("defaults = %+v, want question/option index -1", got)
	}
	if got.Text != "свободный ответ" || got.Skip || got.MultiSelect {
		t.Fatalf("provider got %+v", got)
	}
}

func TestAnswerSessionProviderError(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	old := sessionAnswer
	sessionAnswer = func(*Config, AnswerRequest) (AnswerResult, error) {
		return AnswerResult{}, errors.New("empty answer")
	}
	t.Cleanup(func() { sessionAnswer = old })

	if _, err := answerSession(cfg, AnswerRequest{Session: "proj", QuestionIndex: -1, OptionIndex: -1}); err == nil {
		t.Fatal("ожидалась ошибка провайдера")
	}
}

// answerSessionImpl пишет вариант в qN и событие с метаданными; свободный
// индекс выбирается по каталогу.
func TestAnswerSessionImplWritesOptionAndAutoIndex(t *testing.T) {
	isolateHome(t)
	session := "answer-pin-test"
	dir := paths.RunFileFor(session, "godpack-answers-"+session)
	os.RemoveAll(dir)
	os.Remove(paths.RunFileFor(session, "godpack-skip-"+session))
	defer os.RemoveAll(dir)

	cfg := &Config{Sessions: map[string]*SessionInfo{session: {TopicID: 1}}}
	res, err := answerSessionImpl(cfg, AnswerRequest{
		Session: session, QuestionIndex: -1, OptionIndex: 1,
		Text: "Yes", Source: eventlog.SourceTelegram,
	})
	if err != nil {
		t.Fatalf("impl: %v", err)
	}
	if res.QuestionIndex != 0 || res.Kind != "option" {
		t.Fatalf("result = %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(dir, "q0"))
	if err != nil || string(data) != "1" {
		t.Fatalf("q0 = %q, err=%v", data, err)
	}

	// Второй ответ без question_index — следующий свободный слот.
	res, err = answerSessionImpl(cfg, AnswerRequest{
		Session: session, QuestionIndex: -1, OptionIndex: -1,
		Text: "текст", Source: eventlog.SourceUI,
	})
	if err != nil {
		t.Fatalf("impl text: %v", err)
	}
	if res.QuestionIndex != 1 || res.Kind != "text" {
		t.Fatalf("second result = %+v", res)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "q1")); err != nil || string(data) != "текст" {
		t.Fatalf("q1 = %q, err=%v", data, err)
	}
}

func TestSpawnSessionRoutesThroughPin(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	var got SpawnRequest
	old := sessionSpawn
	sessionSpawn = func(_ *Config, req SpawnRequest) (SpawnResult, error) {
		got = req
		return SpawnResult{TopicID: 99, Harness: "claudecode", Restarted: true}, nil
	}
	t.Cleanup(func() { sessionSpawn = old })

	res, err := spawnSession(cfg, SpawnRequest{
		Session: "proj", Prompt: "сделай", Workdir: "/tmp/proj", Backend: "gpu",
	})
	if err != nil {
		t.Fatalf("spawnSession: %v", err)
	}
	if got.Session != "proj" || got.Prompt != "сделай" || got.Workdir != "/tmp/proj" ||
		got.Backend != "gpu" || got.Harness != "" {
		t.Fatalf("provider got %+v", got)
	}
	if res.TopicID != 99 || res.Harness != "claudecode" || !res.Restarted {
		t.Fatalf("result = %+v", res)
	}
}

func TestSpawnSessionProviderError(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)

	old := sessionSpawn
	sessionSpawn = func(*Config, SpawnRequest) (SpawnResult, error) {
		return SpawnResult{}, errors.New("session became busy")
	}
	t.Cleanup(func() { sessionSpawn = old })

	if _, err := spawnSession(cfg, SpawnRequest{Session: "proj"}); err == nil {
		t.Fatal("ожидалась ошибка провайдера")
	}
}

// Descriptor должно требовать session: вызов без него отсекается схемой
// до провайдера.
func TestSpawnSessionRequiresSession(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100}
	activateSessionTestBus(t, cfg)

	called := false
	old := sessionSpawn
	sessionSpawn = func(*Config, SpawnRequest) (SpawnResult, error) {
		called = true
		return SpawnResult{}, nil
	}
	t.Cleanup(func() { sessionSpawn = old })

	_, err := pinsBus.Call(t.Context(), pins.Call{
		Pin: "out.session.spawn", Target: "harness",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{"prompt": "без сессии"},
	})
	if err == nil {
		t.Fatal("ожидалась ошибка схемы")
	}
	if called {
		t.Fatal("провайдер не должен вызываться")
	}
}

func TestSessionSendNotifyUsesTopic(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	activateSessionTestBus(t, cfg)
	got := recordNotifySend(t)

	old := sessionDeliver
	sessionDeliver = func(_ *Config, _, _ string, _ eventlog.Source, notify func(string)) (DeliveryResult, error) {
		if notify != nil {
			notify("🚀 Session auto-started")
		}
		return DeliveryResult{Kind: DeliveryStarted}, nil
	}
	t.Cleanup(func() { sessionDeliver = old })

	if _, err := deliverUserText(cfg, "proj", "текст", eventlog.SourceTelegram, func(string) {}); err != nil {
		t.Fatalf("deliverUserText: %v", err)
	}
	if got.calls != 1 || got.chat != -100 || got.thread != 42 ||
		got.text != "🚀 Session auto-started" {
		t.Fatalf("notify record = %+v", got)
	}
}
