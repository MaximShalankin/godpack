package main

// pins_actions_test.go — out.session.action: команда из
// реестра идёт через пин, IO собирается в detail.

import (
	"context"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestSessionActionPin(t *testing.T) {
	isolateHome(t)
	project := t.TempDir()
	cfg := &Config{Sessions: map[string]*SessionInfo{
		"alpha": {Path: project, TopicID: 1},
	}}
	old := pinsLiveConfig
	pinsLiveConfig = func() *Config { return cfg }
	t.Cleanup(func() { pinsLiveConfig = old })

	res, err := pinsBus.Call(context.Background(), pins.Call{
		Pin:    "out.session.action",
		Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "test"},
		Payload: map[string]any{
			"name": "pwd", "session": "alpha",
		},
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.OK || len(res.Results) != 1 || !res.Results[0].OK {
		t.Fatalf("result: %+v", res)
	}
	detail := res.Results[0].Detail
	msgs, _ := detail["messages"].([]string)
	if len(msgs) == 0 || !strings.Contains(msgs[0], project) {
		t.Fatalf("messages: %v detail=%v", msgs, detail)
	}

	res, err = pinsBus.Call(context.Background(), pins.Call{
		Pin:    "out.session.action",
		Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "test"},
		Payload: map[string]any{
			"name": "nope", "session": "alpha",
		},
	})
	if err != nil {
		t.Fatalf("unknown call: %v", err)
	}
	if res.OK || len(res.Results) == 0 || !strings.Contains(res.Results[0].Error, "unknown action") {
		t.Fatalf("unknown result: %+v", res)
	}
}
