package main

// pins_session.go — выходы домена session: send/stop/spawn.
//
// Единственный путь в listener'е:
// deliverUserText → out.session.send[harness] → deliverUserTextImpl
// stopSession → out.session.stop[harness] → stopSessionImpl
// spawnSession → out.session.spawn[harness] → spawnSessionImpl
// Вне listener'а (CLI, тесты) адаптеры зовут реализацию напрямую.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// sessionCallTimeout — автостарт сессии + 3 с ожидания CLI укладываются
// с запасом; лимит дескриптора совпадает.
const sessionCallTimeout = 3 * time.Minute

// sessionDeliver / sessionStop / sessionSpawn / topicEnsure — швы
// реализаций (тесты подменяют).
var (
	sessionDeliver = deliverUserTextImpl
	sessionStop    = stopSessionImpl
	sessionSpawn   = spawnSessionImpl
	sessionInject  = injectSessionImpl
	sessionAnswer  = answerSessionImpl
	sessionAttach  = attachSessionImpl
	topicEnsure    = ensureTopicForSessionImpl
)

// ensureTopicForSession — адаптер прежнего API поверх out.notify.topic.
func ensureTopicForSession(cfg *Config, name string) (int64, error) {
	if cfg == nil || pinsBus == nil {
		return ensureTopicForSessionImpl(cfg, name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.notify.topic",
		Target:  "telegram",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{"session": name},
	})
	if err != nil {
		return 0, err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return 0, fmt.Errorf("%s", msg)
	}
	var topicID int64
	if len(res.Results) > 0 {
		topicID = pinInt64(res.Results[0].Detail["topic_id"])
	}
	if topicID == 0 {
		return 0, fmt.Errorf("out.notify.topic: пустой topic_id")
	}
	// Сохраняем прежний побочный эффект для снапшота вызывающего.
	if info := cfg.Sessions[name]; info != nil && info.TopicID == 0 {
		info.TopicID = topicID
	}
	return topicID, nil
}

// telegramTopicProvider — провайдер out.notify.topic[telegram].
func telegramTopicProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	session, _ := c.PayloadMap()["session"].(string)
	if session == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен session", pins.ErrBadRequest)
	}
	topicID, err := topicEnsure(cfg, session)
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{"topic_id": topicID}}, nil
}

// deliverUserText — адаптер прежнего API поверх пина out.session.send.
func deliverUserText(config *Config, sessName, text string, source eventlog.Source, notify func(string)) (DeliveryResult, error) {
	if !pinsBusActive || pinsBus == nil {
		return deliverUserTextImpl(config, sessName, text, source, notify)
	}
	payload := map[string]any{
		"text":    text,
		"session": sessName,
		"source":  string(source),
	}
	if notify != nil {
		payload["notify"] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.session.send",
		Target:  "harness",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: payload,
	})
	if err != nil {
		return DeliveryResult{}, err
	}
	if !res.OK {
		// Текст причины — в результате провайдера, не в агрегате шины.
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return DeliveryResult{}, fmt.Errorf("%s", msg)
	}
	var out DeliveryResult
	if len(res.Results) > 0 {
		detail := res.Results[0].Detail
		out.Kind, _ = detail["kind"].(string)
		out.AutoStarted, _ = detail["auto_started"].(bool)
		out.QuestionIndex = int(pinInt64(detail["question_index"]))
	}
	return out, nil
}

// sessionSendProvider — провайдер out.session.send[harness].
func sessionSendProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	text, _ := payload["text"].(string)
	session, _ := payload["session"].(string)
	if strings.TrimSpace(text) == "" || session == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужны session и text", pins.ErrBadRequest)
	}
	// mode=inject — «сырой» ввод в живую сессию (automation): без
	// автостарта/answering/pending-source.
	if pinString(payload["mode"]) == "inject" {
		if err := sessionInject(session, text); err != nil {
			return pins.ProviderResult{OK: false, Error: err.Error()}, err
		}
		return pins.ProviderResult{OK: true, Detail: map[string]any{"mode": "inject"}}, nil
	}
	source := eventlog.Source(pinString(payload["source"]))
	if source == "" {
		source = eventlog.SourceUI
	}
	var notify func(string)
	if on, _ := payload["notify"].(bool); on {
		// Тот же адресат, что у Telegram-ветки: топик сессии.
		notify = func(msg string) {
			if info := cfg.Sessions[session]; info != nil {
				sendNotify(cfg, cfg.GroupID, info.TopicID, msg)
			}
		}
	}
	res, err := sessionDeliver(cfg, session, text, source, notify)
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"kind":           res.Kind,
		"auto_started":   res.AutoStarted,
		"question_index": res.QuestionIndex,
	}}, nil
}

// stopSession — адаптер прежнего API поверх пина out.session.stop.
func stopSession(sessName string, source eventlog.Source) error {
	if !pinsBusActive || pinsBus == nil {
		return stopSessionImpl(sessName, source)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.session.stop",
		Target:  "harness",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{"session": sessName, "source": string(source)},
	})
	if err != nil {
		return err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// sessionStopProvider — провайдер out.session.stop[harness].
func sessionStopProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	payload := c.PayloadMap()
	session, _ := payload["session"].(string)
	if session == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен session", pins.ErrBadRequest)
	}
	source := eventlog.Source(pinString(payload["source"]))
	if source == "" {
		source = eventlog.SourceUI
	}
	if err := sessionStop(session, source); err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true}, nil
}

// attachSession — адаптер вложения поверх out.session.attach.
func attachSession(cfg *Config, req AttachRequest) (string, error) {
	if !pinsBusActive || pinsBus == nil {
		return attachSessionImpl(cfg, req)
	}
	payload := map[string]any{"session": req.Session, "path": req.Path}
	if req.Name != "" {
		payload["name"] = req.Name
	}
	if req.Kind != "" {
		payload["kind"] = req.Kind
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.session.attach",
		Target:  "harness",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: payload,
	})
	if err != nil {
		return "", err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return "", fmt.Errorf("%s", msg)
	}
	if len(res.Results) > 0 {
		if path := pinString(res.Results[0].Detail["path"]); path != "" {
			return path, nil
		}
	}
	return "", fmt.Errorf("out.session.attach: пустой path")
}

// sessionAttachProvider — провайдер out.session.attach[harness].
func sessionAttachProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	session := pinString(payload["session"])
	path := pinString(payload["path"])
	if session == "" || path == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужны session и path", pins.ErrBadRequest)
	}
	dest, err := sessionAttach(cfg, AttachRequest{
		Session: session,
		Path:    path,
		Name:    pinString(payload["name"]),
		Kind:    pinString(payload["kind"]),
	})
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{"path": dest}}, nil
}

// answerSession — адаптер записи ответа поверх out.session.answer.
func answerSession(cfg *Config, req AnswerRequest) (AnswerResult, error) {
	if !pinsBusActive || pinsBus == nil {
		return answerSessionImpl(cfg, req)
	}
	payload := map[string]any{"session": req.Session, "source": string(req.Source)}
	if req.Skip {
		payload["skip"] = true
	}
	if req.QuestionIndex >= 0 {
		payload["question_index"] = req.QuestionIndex
	}
	if req.OptionIndex >= 0 {
		payload["option_index"] = req.OptionIndex
	}
	if req.Text != "" {
		payload["text"] = req.Text
	}
	if req.MultiSelect {
		payload["multi_select"] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.session.answer",
		Target:  "harness",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: payload,
	})
	if err != nil {
		return AnswerResult{}, err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return AnswerResult{}, fmt.Errorf("%s", msg)
	}
	var out AnswerResult
	if len(res.Results) > 0 {
		detail := res.Results[0].Detail
		out.QuestionIndex = int(pinInt64(detail["question_index"]))
		out.Kind = pinString(detail["kind"])
		out.Path = pinString(detail["path"])
	}
	return out, nil
}

// sessionAnswerProvider — провайдер out.session.answer[harness].
func sessionAnswerProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	session := pinString(payload["session"])
	if session == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен session", pins.ErrBadRequest)
	}
	req := AnswerRequest{
		Session:       session,
		QuestionIndex: -1,
		OptionIndex:   -1,
		Source:        eventlog.Source(pinString(payload["source"])),
		Text:          pinString(payload["text"]),
	}
	req.Skip, _ = payload["skip"].(bool)
	req.MultiSelect, _ = payload["multi_select"].(bool)
	if v, ok := payload["question_index"]; ok {
		req.QuestionIndex = int(pinInt64(v))
	}
	if v, ok := payload["option_index"]; ok {
		req.OptionIndex = int(pinInt64(v))
	}
	res, err := sessionAnswer(cfg, req)
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	emitQuestionAnswered(session, res, req)
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"question_index": res.QuestionIndex,
		"kind":           res.Kind,
		"path":           res.Path,
	}}, nil
}

// emitQuestionAnswered — in.session.question: исход вопроса (
// Ф1). Ответ пришёл из web/Telegram/harness-адаптера; kind=answer —
// вид карточки (permission/ask_user) в ответе уже неразличим.
func emitQuestionAnswered(session string, res AnswerResult, req AnswerRequest) {
	status := "answered"
	if req.Skip {
		status = "skipped"
	}
	payload := map[string]any{"kind": "answer", "status": status, "source": string(req.Source)}
	if res.QuestionIndex >= 0 {
		payload["question_index"] = res.QuestionIndex
	}
	emitPin(pins.Event{Pin: "in.session.question", Session: session, Source: "answer", Payload: payload})
}

// emitQuestionAnsweredMulti — multiselect-submit пишет файл ответа
// напрямую (commands.go), минуя out.session.answer, поэтому исход
// эмитится отдельно.
func emitQuestionAnsweredMulti(session string, questionIndex int, source eventlog.Source) {
	emitPin(pins.Event{Pin: "in.session.question", Session: session, Source: "answer", Payload: map[string]any{
		"kind": "answer", "status": "answered", "question_index": questionIndex,
		"source": string(source), "multi_select": true,
	}})
}

// injectSession — адаптер «сырого» ввода поверх out.session.send[mode=inject].
func injectSession(sessName, text string) error {
	if !pinsBusActive || pinsBus == nil {
		return sessionInject(sessName, text)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:    "out.session.send",
		Target: "harness",
		Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{
			"session": sessName, "text": text,
			"mode": "inject", "source": string(eventlog.SourceSystem),
		},
	})
	if err != nil {
		return err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// spawnSession — адаптер прежнего API поверх пина out.session.spawn.
func spawnSession(cfg *Config, req SpawnRequest) (SpawnResult, error) {
	if !pinsBusActive || pinsBus == nil {
		return spawnSessionImpl(cfg, req)
	}
	payload := map[string]any{"session": req.Session}
	if req.Prompt != "" {
		payload["prompt"] = req.Prompt
	}
	if req.Workdir != "" {
		payload["workdir"] = req.Workdir
	}
	if req.Backend != "" {
		payload["backend"] = req.Backend
	}
	if req.Harness != "" {
		payload["harness"] = req.Harness
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionCallTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.session.spawn",
		Target:  "harness",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: payload,
	})
	if err != nil {
		return SpawnResult{}, err
	}
	if !res.OK {
		msg := res.Error
		if len(res.Results) > 0 && res.Results[0].Error != "" {
			msg = res.Results[0].Error
		}
		return SpawnResult{}, fmt.Errorf("%s", msg)
	}
	var out SpawnResult
	if len(res.Results) > 0 {
		detail := res.Results[0].Detail
		out.TopicID = pinInt64(detail["topic_id"])
		out.Restarted, _ = detail["restarted"].(bool)
		out.Harness = pinString(detail["harness"])
	}
	return out, nil
}

// sessionSpawnProvider — провайдер out.session.spawn[harness].
func sessionSpawnProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	session := pinString(payload["session"])
	if session == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен session", pins.ErrBadRequest)
	}
	res, err := sessionSpawn(cfg, SpawnRequest{
		Session: session,
		Prompt:  pinString(payload["prompt"]),
		Workdir: pinString(payload["workdir"]),
		Backend: pinString(payload["backend"]),
		Harness: pinString(payload["harness"]),
	})
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"topic_id":  res.TopicID,
		"harness":   res.Harness,
		"restarted": res.Restarted,
	}}, nil
}

// pinString приводит значение payload к строке.
func pinString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case fmt.Stringer:
		return s.String()
	}
	return ""
}
