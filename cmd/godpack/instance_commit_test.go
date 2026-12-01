package main

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func TestValidateInstanceCommit(t *testing.T) {
	claim := instances.Claim{
		Instance:  "p--i001",
		Status:    instances.ClaimActive,
		Exclusive: true,
		Zones:     instances.Zones{Write: []string{"projects/073"}, Local: []string{"inbox", "tickets", "memory"}},
	}
	active := map[string]instances.Claim{"p--i001": claim}
	if err := validateInstanceCommit(claim, []string{"projects/073/x.md"}, active); err != nil {
		t.Fatalf("own zone: %v", err)
	}
	if err := validateInstanceCommit(claim, []string{"inbox/x.md", "tickets/t.md"}, active); err != nil {
		t.Fatalf("instance-local state: %v", err)
	}
	if err := validateInstanceCommit(claim, []string{"src/x"}, active); err == nil {
		t.Fatal("outside zone must fail")
	}

	other := instances.Claim{
		Instance: "p--i002", Status: instances.ClaimActive, Exclusive: true,
		Zones: instances.Zones{Write: []string{"projects/074"}},
	}
	active["p--i002"] = other
	if err := validateInstanceCommit(claim, []string{"projects/074/y.md"}, active); err == nil {
		t.Fatal("other claim zone must fail")
	}

	retired := claim
	retired.Status = instances.ClaimDeleted
	if err := validateInstanceCommit(retired, []string{"projects/073/x.md"}, active); err == nil {
		t.Fatal("retired instance must fail")
	}
}
