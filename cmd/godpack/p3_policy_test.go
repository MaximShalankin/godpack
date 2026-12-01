package main

// p3_policy_test.go —/P3: gated mother → host-child запускается в
// manual mode (политика наследуется через permissions.Autonomy).

import (
	"encoding/json"
	"testing"
)

func TestLaunchOptionsHostChildInheritsGated(t *testing.T) {
	var cfg Config
	raw := `{
	  "sessions":{
	    "proj":{"path":"/p/mother"},
	    "proj--i001":{"path":"/p/child"}
	  },
	  "permissions":{"projects":{"proj":{"agent":{"autonomy":"gated"}}}}
	}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	opts := launchOptionsForCwd(&cfg, "/p/child")
	if opts.SkipPermissions || opts.PermissionMode != "manual" {
		t.Fatalf("host-child opts = %+v, want manual (gated inherited)", opts)
	}

	// Mother напрямую — тоже manual.
	if opts := launchOptionsForCwd(&cfg, "/p/mother"); opts.PermissionMode != "manual" {
		t.Fatalf("mother opts = %+v", opts)
	}

	// Своя full-политика ребёнка приоритетна → дефолтный bypass.
	raw2 := `{
	  "sessions":{"proj--i002":{"path":"/p/child2"}},
	  "permissions":{"projects":{
	    "proj":{"agent":{"autonomy":"gated"}},
	    "proj--i002":{"agent":{"autonomy":"full"}}
	  }}
	}`
	var cfg2 Config
	if err := json.Unmarshal([]byte(raw2), &cfg2); err != nil {
		t.Fatal(err)
	}
	if opts := launchOptionsForCwd(&cfg2, "/p/child2"); !opts.SkipPermissions {
		t.Fatalf("own full policy overridden: %+v", opts)
	}
}
