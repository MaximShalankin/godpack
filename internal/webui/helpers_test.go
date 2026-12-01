package webui

// helpers_test.go — изоляция HOME и тестовые реализации швов (
// Р1.1, волна webui). AppendEvent/ReadLastAssistant повторяют eventlog_glue
// main: append + sidecar последнего assistant-ответа (backfill-события и
// старые TS sidecar не трогают) — этим пользуется
// TestWebUIPreviewNotOverwrittenByBackfill.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	// Встроенные аддоны для тестов (порция 4.1): регистрация
	// из init() — продакшен-бинарь подключает их blank-import'ом в
	// cmd/godpack, тесты пакета — здесь.: mascot/city/
	// fleetclock/runs вынесены в дисковые аддоны; для тестов используем
	// instances (встроенный page-аддон).
	"github.com/MaximShalankin/godpack/internal/actions"
	_ "github.com/MaximShalankin/godpack/internal/addons/instances"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessionview"
)

// isolateHome подменяет И HOME, И TGTMUX_HOME на tmp-каталог (копия
// main-хелпера).
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	// V1 (контейнерная приёмка фиксов): paths.Home() читает GODPACK_HOME
	// первым — без изоляции тесты писали в реальный конфиг окружения.
	t.Setenv("GODPACK_HOME", home)
	return home
}

func writeTranscript(t *testing.T, entries ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(entries, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// backfillStub имитирует transcript_backfill main: дописывает события из
// транскрипта с meta.backfill=true (такие события sidecar не обновляют).
func backfillStub(t *testing.T, session, transcriptPath string) {
	t.Helper()
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var raw map[string]any
		if json.Unmarshal([]byte(line), &raw) != nil {
			continue
		}
		if raw["type"] != "assistant" {
			continue
		}
		msg, _ := raw["message"].(map[string]any)
		content, _ := msg["content"].([]any)
		var text string
		for _, b := range content {
			blk, _ := b.(map[string]any)
			if blk["type"] == "text" {
				text, _ = blk["text"].(string)
			}
		}
		if text == "" {
			continue
		}
		var ts time.Time
		if s, _ := raw["timestamp"].(string); s != "" {
			ts, _ = time.Parse(time.RFC3339, s)
		}
		appendSessionEvent(session, eventlog.Event{
			Source: eventlog.SourceHook,
			Type:   eventlog.TypeAssistantMessage,
			Role:   eventlog.RoleAssistant,
			Text:   text,
			TS:     ts,
			Meta:   map[string]any{"backfill": true},
		})
	}
}

// testLastAssistantPath — зеркало lastAssistantPath main (eventlog_glue).
func testLastAssistantPath(session string) string {
	return filepath.Join(paths.LogsJoin("last"), eventlog.SID(session)+".json")
}

func testAppendEvent(session string, ev eventlog.Event) {
	l, err := eventlog.Default()
	if err != nil {
		return
	}
	saved, err := l.Append(session, ev)
	if err != nil {
		return
	}
	if saved.Type != eventlog.TypeAssistantMessage && saved.Type != eventlog.TypeAssistantNote {
		return
	}
	if bf, _ := saved.Meta["backfill"].(bool); bf {
		return
	}
	if saved.Text == "" {
		return
	}
	if _, oldTS, ok := testReadLastAssistant(session); ok && saved.TS.Before(oldTS) {
		return
	}
	if err := os.MkdirAll(filepath.Dir(testLastAssistantPath(session)), 0700); err != nil {
		return
	}
	data, err := json.Marshal(map[string]any{"ts": saved.TS, "text": saved.Text, "seq": saved.Seq})
	if err != nil {
		return
	}
	os.WriteFile(testLastAssistantPath(session), data, 0600)
}

func testReadLastAssistant(session string) (string, time.Time, bool) {
	data, err := os.ReadFile(testLastAssistantPath(session))
	if err != nil {
		return "", time.Time{}, false
	}
	var c struct {
		TS   time.Time `json:"ts"`
		Text string    `json:"text"`
	}
	if json.Unmarshal(data, &c) != nil || c.Text == "" {
		return "", time.Time{}, false
	}
	return c.Text, c.TS, true
}

// defaultCurrentConfig — шов по умолчанию: конфиг с диска изолированного
// HOME. Тесты, подменяющие CurrentConfig своим cfg, обязаны вернуть
// дефолт через t.Cleanup (иначе протекают в следующие тесты).
func defaultCurrentConfig() *tconfig.Config {
	c, err := tconfig.Load()
	if err != nil {
		return nil
	}
	return c
}

// TestMain настраивает швы пакета на тестовые реализации (без listener'а).
func TestMain(m *testing.M) {
	AppendEvent = testAppendEvent
	sessionview.LastAssistant = testReadLastAssistant
	CurrentConfig = defaultCurrentConfig
	ConfigPath = tconfig.Path
	// Сериализованная правка конфига (main: withConfigUpdate).
	UpdateConfig = func(fn func(*tconfig.Config) error) error {
		cfg, err := tconfig.Load()
		if err != nil {
			return err
		}
		if err := fn(cfg); err != nil {
			return err
		}
		return tconfig.Save(cfg)
	}
	// Доставка текста: answering-mode (маркер AskUser) → запись ответа в
	// /tmp/godpack-answers-* (реплика ветки deliverUserText из actions.go);
	// иначе — классификация "sent" (tmux в тестах не поднят).
	DeliverUserText = func(config *tconfig.Config, sessName, text string, source eventlog.Source, notify func(string)) (actions.DeliveryResult, error) {
		marker := paths.RunFileFor(sessName, "godpack-answering-"+sessName)
		if _, err := os.Stat(marker); err == nil && !hooks.IsAnsweringMarkerStale(marker) {
			dir := paths.RunFileFor(sessName, "godpack-answers-"+sessName)
			if err := os.MkdirAll(dir, 0700); err != nil {
				return actions.DeliveryResult{}, err
			}
			if err := os.WriteFile(filepath.Join(dir, "q0"), []byte(text), 0600); err != nil {
				return actions.DeliveryResult{}, err
			}
			return actions.DeliveryResult{Kind: actions.DeliveryAnswerSaved}, nil
		}
		return actions.DeliveryResult{Kind: actions.DeliverySent}, nil
	}
	// Ответ на AskUserQuestion: реплика out.session.answer из main (qN-файл
	// или skip-маркер + событие) — пакет тестируется без listener'а.
	AnswerQuestion = func(req AnswerRequest) (AnswerResult, error) {
		res := AnswerResult{QuestionIndex: req.QuestionIndex}
		if req.Skip {
			if err := paths.EnsureRunDir(req.Session); err != nil {
				return res, err
			}
			if err := os.WriteFile(paths.RunFileFor(req.Session, "godpack-skip-"+req.Session), []byte("1"), 0600); err != nil {
				return res, err
			}
			appendSessionEvent(req.Session, eventlog.Event{
				Source: req.Source, Type: eventlog.TypeAnswer, Role: eventlog.RoleUser,
				Text: "skip", Meta: map[string]any{"skip": true},
			})
			res.Kind = "skip"
			return res, nil
		}
		answer := ""
		meta := map[string]any{}
		switch {
		case req.MultiSelect:
			answer = req.Text
			if strings.TrimSpace(answer) == "" {
				return res, fmt.Errorf("пустой multiselect-ответ")
			}
			meta["multi_select"] = true
			res.Kind = "text"
		case req.OptionIndex >= 0:
			answer = fmt.Sprintf("%d", req.OptionIndex)
			meta["option_index"] = req.OptionIndex
			res.Kind = "option"
		case strings.TrimSpace(req.Text) != "":
			answer = req.Text
			meta["text"] = true
			res.Kind = "text"
		default:
			return res, fmt.Errorf("пустой ответ")
		}
		dir := paths.RunFileFor(req.Session, "godpack-answers-"+req.Session)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return res, err
		}
		qIdx := req.QuestionIndex
		if qIdx < 0 {
			for qIdx = 0; ; qIdx++ {
				if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("q%d", qIdx))); err != nil {
					break
				}
			}
		}
		meta["question_index"] = qIdx
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("q%d", qIdx)), []byte(answer), 0600); err != nil {
			return res, err
		}
		text := req.Text
		if strings.TrimSpace(text) == "" {
			text = answer
		}
		appendSessionEvent(req.Session, eventlog.Event{
			Source: req.Source, Type: eventlog.TypeAnswer, Role: eventlog.RoleUser,
			Text: text, Meta: meta,
		})
		res.QuestionIndex = qIdx
		return res, nil
	}
	// Вложение: реплика out.session.attach — перенос временного файла в
	// user_attachments/ проекта сессии (пакет тестируется без listener'а).
	AttachFile = func(req AttachRequest) (string, error) {
		cfg := defaultCurrentConfig()
		info := cfg.Sessions[req.Session]
		if info == nil || info.Path == "" {
			return "", fmt.Errorf("session %q has no path", req.Session)
		}
		dir := filepath.Join(info.Path, "user_attachments")
		if err := os.MkdirAll(dir, 0755); err != nil {
			return "", err
		}
		name := filepath.Base(req.Name)
		if name == "" || name == "." {
			name = "file"
		}
		dest := filepath.Join(dir, fmt.Sprintf("%s_%s", time.Now().Format("2006-01-02_150405"), name))
		if err := os.Rename(req.Path, dest); err != nil {
			return "", err
		}
		return dest, nil
	}
	// Заявка на инстанс: реплика out.instance.request — реестр изолированного
	// HOME (пакет тестируется без listener'а).
	InstanceRequest = func(req instances.Request) (string, error) {
		return instances.NewService(paths.Home()).Request(req)
	}
	// Путь проекта — из конфига сессии (упрощённый getProjectPathForSession).
	ProjectPathForSession = func(cfg *tconfig.Config, sessionName string) (string, error) {
		if info := cfg.Sessions[sessionName]; info != nil && info.Path != "" {
			return info.Path, nil
		}
		return "", fmt.Errorf("session %q has no path", sessionName)
	}
	os.Exit(m.Run())
}
