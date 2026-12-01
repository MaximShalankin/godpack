package main

// Tests for the Telegram management surface of automations (Phase 3).
// Only pure/pending logic — handlers that talk to Telegram are exercised live.

import (
	"os"
	"testing"
	"time"
)

func TestImportAutomationsJSON(t *testing.T) {
	home := isolateHome(t)
	workdir := home + "/proj"
	if err := os.MkdirAll(workdir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{BotToken: "t", ChatID: 1, Enabled: true, Backends: map[string]map[string]string{"gpu": {"X": "1"}}}
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	validObj := `{"name":"morning","trigger":{"type":"time","at":"09:00"},"action":{"type":"spawn","session":"s","workdir":"` + workdir + `","prompt":"p"}}`

	t.Run("valid single object", func(t *testing.T) {
		added, problems, fatal := importAutomationsJSON(cfg, []byte(validObj))
		if fatal != nil || len(problems) > 0 {
			t.Fatalf("fatal=%v problems=%v", fatal, problems)
		}
		if len(added) != 1 || added[0] != "morning" {
			t.Errorf("added=%v", added)
		}
		// persisted?
		c, _ := loadConfig()
		if findAutomation(c, "morning") == nil {
			t.Error("not persisted")
		}
		if !findAutomation(c, "morning").Enabled {
			t.Error("import must enable the automation")
		}
	})

	t.Run("unknown field is fatal", func(t *testing.T) {
		bad := `{"name":"x","trigger":{"type":"time","at":"09:00"},"action":{"type":"spawn","session":"s","work_dir":"/tmp","prompt":"p"}}`
		_, _, fatal := importAutomationsJSON(cfg, []byte(bad))
		if fatal == nil {
			t.Error("typo 'work_dir' must be rejected by strict decoding")
		}
	})

	t.Run("validation problems reported, not added", func(t *testing.T) {
		bad := `{"name":"bad","trigger":{"type":"time","at":"09:00","days":["monday"]},"action":{"type":"spawn","session":"s","workdir":"` + workdir + `","prompt":"p"}}`
		added, problems, _ := importAutomationsJSON(cfg, []byte(bad))
		if len(added) != 0 || len(problems) == 0 {
			t.Errorf("added=%v problems=%v", added, problems)
		}
	})

	t.Run("nonexistent workdir rejected", func(t *testing.T) {
		bad := `{"name":"nowd","trigger":{"type":"time","at":"09:00"},"action":{"type":"spawn","session":"s","workdir":"/no/such/dir-zz","prompt":"p"}}`
		_, problems, _ := importAutomationsJSON(cfg, []byte(bad))
		if len(problems) == 0 {
			t.Error("nonexistent workdir must be a problem")
		}
	})

	t.Run("upsert replaces by name", func(t *testing.T) {
		v2 := `{"name":"morning","trigger":{"type":"time","at":"10:30"},"action":{"type":"inject","session":"s2","prompt":"new"}}`
		added, problems, fatal := importAutomationsJSON(cfg, []byte(v2))
		if fatal != nil || len(problems) > 0 || len(added) != 1 {
			t.Fatalf("fatal=%v problems=%v added=%v", fatal, problems, added)
		}
		c, _ := loadConfig()
		if len(c.Automations) != 1 {
			t.Fatalf("upsert must not duplicate: %d entries", len(c.Automations))
		}
		if c.Automations[0].Trigger.At != "10:30" {
			t.Errorf("upsert did not replace: at=%q", c.Automations[0].Trigger.At)
		}
	})

	t.Run("array with mixed validity", func(t *testing.T) {
		arr := `[` + validObj + `,{"name":"broken","trigger":{"type":"cron"},"action":{"type":"spawn","session":"s","workdir":"` + workdir + `","prompt":"p"}}]`
		added, problems, _ := importAutomationsJSON(cfg, []byte(arr))
		if len(added) != 1 || len(problems) != 1 {
			t.Errorf("added=%v problems=%v", added, problems)
		}
	})

	t.Run("garbage is fatal", func(t *testing.T) {
		if _, _, fatal := importAutomationsJSON(cfg, []byte("not json")); fatal == nil {
			t.Error("expected fatal")
		}
	})

	t.Run("tilde workdir expands", func(t *testing.T) {
		obj := `{"name":"tilde","trigger":{"type":"time","at":"09:00"},"action":{"type":"spawn","session":"s","workdir":"~/proj","prompt":"p"}}`
		_, problems, fatal := importAutomationsJSON(cfg, []byte(obj))
		if fatal != nil || len(problems) > 0 {
			t.Fatalf("fatal=%v problems=%v", fatal, problems)
		}
		c, _ := loadConfig()
		if got := findAutomation(c, "tilde").Action.Workdir; got != workdir {
			t.Errorf("workdir=%q, want %q", got, workdir)
		}
	})
}

func TestSchedulePendingFlow(t *testing.T) {
	chatID := int64(999999)

	if _, ok := getSchedulePending(chatID); ok {
		t.Fatal("no pending expected initially")
	}
	setSchedulePending(chatID, &schedulePending{kind: pendingAddJSON})
	if _, ok := getSchedulePending(chatID); !ok {
		t.Fatal("pending expected after set")
	}
	if !cancelSchedulePending(chatID) {
		t.Fatal("cancel must report existing pending")
	}
	if cancelSchedulePending(chatID) {
		t.Fatal("second cancel must report nothing")
	}

	// Expired pending is invisible and cleaned up.
	schedulePendings[chatID] = &schedulePending{kind: pendingAddJSON, expires: time.Now().Add(-time.Minute)}
	if _, ok := getSchedulePending(chatID); ok {
		t.Fatal("expired pending must not be returned")
	}
	if _, exists := schedulePendings[chatID]; exists {
		t.Fatal("expired pending must be deleted")
	}
}
