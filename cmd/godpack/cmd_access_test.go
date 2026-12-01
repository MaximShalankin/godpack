package main

// cmd_access_test.go — `godpack access show`: политика
// проект → сессия → дефолты, JSON-режим и предупреждение о невалидном
// конфиге (runtime при этом fail-closed).

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

func TestAccessReport(t *testing.T) {
	cfg := &Config{Permissions: config.PermissionsConfig{
		Owner: "maxim",
		Projects: map[string]config.ProjectPermissions{
			"demo": {
				Agent: config.AgentPermissions{Autonomy: "gated", TimeoutS: 300},
				Pins: config.PinPermissions{
					Deny:      []string{"out.session.send"},
					Dangerous: []string{"out.shell.exec"},
				},
				Sessions: map[string]config.SessionPermissions{
					"demo--i001": {Agent: config.AgentPermissions{Autonomy: "full"}},
				},
			},
		},
	}}
	out, err := accessReport(cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"owner: maxim", "demo", "agent: gated (project)", "timeout 300s",
		"pins deny: out.session.send", "pins dangerous: out.shell.exec",
		"demo--i001", "agent=full (session)", "defaults:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("нет %q:\n%s", want, out)
		}
	}

	raw, err := accessReport(cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Permissions     config.PermissionsConfig `json:"permissions"`
		Defaults        map[string]any           `json:"defaults"`
		ValidationError string                   `json:"validation_error"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if got.Permissions.Owner != "maxim" ||
		got.Permissions.Projects["demo"].Agent.Autonomy != "gated" ||
		len(got.Permissions.Projects["demo"].Pins.Dangerous) != 1 {
		t.Fatalf("json: %+v", got)
	}
	if got.ValidationError != "" {
		t.Fatalf("неожиданная ошибка валидации: %s", got.ValidationError)
	}
}

func TestAccessReportValidationWarning(t *testing.T) {
	cfg := &Config{Permissions: config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
		"demo": {Agent: config.AgentPermissions{Autonomy: "gate"}},
	}}}
	out, err := accessReport(cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "warning:") || !strings.Contains(out, "autonomy") {
		t.Errorf("нет предупреждения:\n%s", out)
	}
	// Неизвестный режим не должен включать full.
	if !strings.Contains(out, "agent: gated (project)") {
		t.Errorf("ожидался fail-closed gated:\n%s", out)
	}
}

func TestTokenSlug(t *testing.T) {
	cases := map[string]string{
		"Slack bridge":   "slack-bridge",
		"  CI  runner  ": "ci-runner",
		"demo_bot":       "demo-bot",
		"УТИЛИТА":        "",
		"":               "",
	}
	for in, want := range cases {
		if got := tokenSlug(in); got != want {
			t.Errorf("tokenSlug(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestUniqueTokenID(t *testing.T) {
	store := permissions.NewTokenStore(t.TempDir())
	if got := uniqueTokenID(store, "slack"); got != "slack" {
		t.Fatalf("got %q", got)
	}
	if _, _, err := store.Create("slack", "", permissions.Scopes{Pins: []string{"out.notify.text"}}, ""); err != nil {
		t.Fatal(err)
	}
	if got := uniqueTokenID(store, "slack"); got != "slack-2" {
		t.Fatalf("got %q", got)
	}
	if got := uniqueTokenID(store, ""); got != "" {
		t.Fatalf("пустой slug: %q", got)
	}
}
