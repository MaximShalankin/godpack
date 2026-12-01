package main

// pins_instances.go — выход домена instances:
//
//	web API / аддон / внешний клиент → out.instance.request[instances]
// → instances.Service.Request
//
// Пин только ставит заявку в реестр (instance.requested) — создание
// worktree/topic/сессии остаётся за воркером заявок listener'а, как и
// раньше. Вне listener'а адаптер зовёт сервис напрямую.

import (
	"context"
	"fmt"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// instanceRequestTimeout — запись заявки под локом реестра: секунды.
const instanceRequestTimeout = 30 * time.Second

// instanceRequest — шов записи заявки (тесты подменяют).
var instanceRequest = func(req instances.Request) (string, error) {
	return instances.NewService(paths.Home()).Request(req)
}

// requestInstance — адаптер заявки на инстанс поверх out.instance.request.
func requestInstance(req instances.Request) (string, error) {
	//: лимит активных детей (instance.max_active).
	if cfg, err := loadConfig(); err == nil && cfg != nil {
		if err := checkInstanceCapacity(cfg, instances.NewService(paths.Home()), req.Project); err != nil {
			return "", err
		}
	}
	if !pinsBusActive || pinsBus == nil {
		return instanceRequest(req)
	}
	payload := map[string]any{"project": req.Project}
	set := func(key, val string) {
		if val != "" {
			payload[key] = val
		}
	}
	set("actor", req.Actor)
	set("reason", req.Reason)
	set("ref", req.Ref)
	set("request_id", req.RequestID)
	set("parent_session", req.ParentSession)
	set("parent_path", req.ParentPath)
	set("cross_session", req.CrossSession)
	zones := map[string]any{}
	if len(req.Zones.Write) > 0 {
		zones["write"] = req.Zones.Write
	}
	if len(req.Zones.Read) > 0 {
		zones["read"] = req.Zones.Read
	}
	if req.Zones.Full {
		zones["full"] = true
	}
	if req.Zones.CrossSession != "" {
		zones["cross_session"] = req.Zones.CrossSession
	}
	if len(zones) > 0 {
		payload["zones"] = zones
	}

	ctx, cancel := context.WithTimeout(context.Background(), instanceRequestTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.instance.request",
		Target:  "instances",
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
		if id := pinString(res.Results[0].Detail["id"]); id != "" {
			return id, nil
		}
	}
	return "", fmt.Errorf("out.instance.request: пустой id")
}

// instanceRequestProvider — провайдер out.instance.request[instances].
func instanceRequestProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	payload := c.PayloadMap()
	project := pinString(payload["project"])
	if project == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен project", pins.ErrBadRequest)
	}
	req := instances.Request{
		Project:       project,
		Actor:         pinString(payload["actor"]),
		Reason:        pinString(payload["reason"]),
		Ref:           pinString(payload["ref"]),
		RequestID:     pinString(payload["request_id"]),
		ParentSession: pinString(payload["parent_session"]),
		ParentPath:    pinString(payload["parent_path"]),
		CrossSession:  pinString(payload["cross_session"]),
		//: ручки ребёнка (пусто = наследование parent).
		Backend:   pinString(payload["backend"]),
		Harness:   pinString(payload["harness"]),
		MaxTokens: pinPositiveInt64(payload["max_tokens"]),
	}
	if zones, ok := payload["zones"].(map[string]any); ok {
		req.Zones = instances.Zones{
			Write:        pinStrings(zones["write"]),
			Read:         pinStrings(zones["read"]),
			Full:         pinBool(zones["full"]),
			CrossSession: pinString(zones["cross_session"]),
		}
	}
	id, err := instanceRequest(req)
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"id":      id,
		"project": project,
		"status":  instances.StatusRequested,
	}}, nil
}

// pinStrings приводит JSON-массив строк к []string.
func pinStrings(v any) []string {
	switch vals := v.(type) {
	case []string:
		return vals
	case []any:
		out := make([]string, 0, len(vals))
		for _, item := range vals {
			if s := pinString(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// pinBool приводит значение payload к bool.
func pinBool(v any) bool {
	b, _ := v.(bool)
	return b
}

// pinPositiveInt64 — целое > 0 из JSON, иначе nil.
func pinPositiveInt64(v any) *int64 {
	var n int64
	switch x := v.(type) {
	case float64:
		n = int64(x)
	case int64:
		n = x
	case int:
		n = int64(x)
	}
	if n <= 0 {
		return nil
	}
	return &n
}
