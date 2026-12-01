package webui

// schedule_form_test.go — web-форма автоматизаций (slice 7):
// пресеты, поля из /api/automations/schema, синхронизация с JSON и
// клиентская валидация. Тест статический для ассетов + запрос схемы.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestScheduleFormAssets(t *testing.T) {
	_, ts := newTestWebUI(t)

	resp, page := webReq(t, ts, http.MethodGet, "/", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index: status=%d", resp.StatusCode)
	}
	for _, needle := range []string{
		`id="schedule-presets"`,
		`id="schedule-preset-note"`,
		`id="schedule-schema-fields"`,
		`id="schedule-validation"`,
		`id="schedule-json-status"`,
		`id="schedule-json-apply"`,
		`id="schedule-trigger-reset"`,
		`id="schedule-form" class="schedule-form" novalidate`,
	} {
		if !bytes.Contains(page, []byte(needle)) {
			t.Errorf("index.html: нет %s", needle)
		}
	}

	resp, app := webReq(t, ts, http.MethodGet, "/app.js", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js: status=%d", resp.StatusCode)
	}
	for _, needle := range []string{
		"/api/automations/schema",
		"const SCHEDULE_PRESETS",
		"parent-digest", "child-review", "child-discard", "headless-silent",
		"function renderScheduleActionFields",
		"function applyScheduleJSON",
		"function onScheduleFieldInput",
		"function validateScheduleDraft",
		"required_for", "applies_to", "item_enum",
	} {
		if !bytes.Contains(app, []byte(needle)) {
			t.Errorf("app.js: нет %s", needle)
		}
	}
}

// TestAutomationSchemaSupportsPresets — схема, из которой строится форма,
// содержит все поля пресетов (instance/review/discard/headless silent).
func TestAutomationSchemaSupportsPresets(t *testing.T) {
	srv, ts := newTestWebUI(t)
	resp, body := webReq(t, ts, http.MethodGet, "/api/automations/schema", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("schema: status=%d body=%s", resp.StatusCode, body)
	}
	var schema struct {
		Version int    `json:"schema_version"`
		Name    string `json:"name"`
		Fields  []struct {
			Name        string   `json:"name"`
			Type        string   `json:"type"`
			Required    bool     `json:"required"`
			RequiredFor []string `json:"required_for"`
			AppliesTo   []string `json:"applies_to"`
			Default     any      `json:"default"`
			Enum        []string `json:"enum"`
			ItemEnum    []string `json:"item_enum"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(body, &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Version != 1 || schema.Name != "automation.action" {
		t.Fatalf("schema header=%d/%q", schema.Version, schema.Name)
	}
	byName := map[string]int{}
	for i, f := range schema.Fields {
		byName[f.Name] = i
	}
	check := func(name string, cond bool, msg string) {
		t.Helper()
		if _, ok := byName[name]; !ok {
			t.Fatalf("в схеме нет поля %q", name)
		}
		if !cond {
			t.Errorf("%s: %s", name, msg)
		}
	}
	merge := schema.Fields[byName["merge"]]
	check("merge", len(merge.Enum) == 3 && merge.Default == "review" &&
		len(merge.AppliesTo) == 1 && merge.AppliesTo[0] == "instance",
		"ожидались enum review|auto|discard, default review, applies_to instance")
	imp := schema.Fields[byName["import"]]
	check("import", len(imp.ItemEnum) == 3, "ожидались item_enum vault|tickets|all")
	mt := schema.Fields[byName["max_tokens"]]
	check("max_tokens", mt.Type == "integer" && len(mt.RequiredFor) == 1 && mt.RequiredFor[0] == "instance",
		"max_tokens должен быть integer и required_for instance")
	reuse := schema.Fields[byName["reuse"]]
	check("reuse", reuse.Default == "new" && len(reuse.Enum) == 4, "новый дефолт и 4 enum")
	for _, name := range []string{"topic", "stream", "notify", "permissions", "if_running", "retention_days", "keep_on_failure"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("в схеме нет поля пресета %q", name)
		}
	}
}
