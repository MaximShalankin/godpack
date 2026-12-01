package config

// update_test.go — сериализованный писатель конфига (T4):
// параллельные Update не теряют изменения разных полей.

import (
	"sync"
	"testing"
)

func TestUpdateSerializedNoLostWrites(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)

	if err := SaveAtomic(&Config{BotToken: "t", Enabled: false, Away: false, ConfigVersion: 1}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := Update(func(c *Config) error { c.Enabled = true; return nil }); err != nil {
				t.Errorf("enabled: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := Update(func(c *Config) error { c.Away = true; return nil }); err != nil {
				t.Errorf("away: %v", err)
			}
		}()
	}
	wg.Wait()

	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || !got.Away {
		t.Fatalf("потеря записи: enabled=%v away=%v", got.Enabled, got.Away)
	}
}
