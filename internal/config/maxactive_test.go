package config

import "testing"

// : nil → дефолт 8; 0 → детей нельзя; -1 → без лимита.
func TestInstanceMaxActive(t *testing.T) {
	var nilCfg *Config
	if got := nilCfg.InstanceMaxActive(); got != DefaultInstanceMaxActive {
		t.Fatalf("nil config = %d, want %d", got, DefaultInstanceMaxActive)
	}
	ptr := func(n int) *int { return &n }
	cases := []struct {
		field *int
		want  int
	}{
		{nil, DefaultInstanceMaxActive},
		{ptr(0), 0},
		{ptr(-1), -1},
		{ptr(3), 3},
	}
	for _, c := range cases {
		cfg := &Config{Instance: InstanceConfig{MaxActive: c.field}}
		if got := cfg.InstanceMaxActive(); got != c.want {
			t.Fatalf("MaxActive=%v → %d, want %d", c.field, got, c.want)
		}
	}
}
